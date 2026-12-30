// Package gateway is the HTTP entry point:
//   - reverse proxies to grafana (unmatched requests are forwarded verbatim, including WebSocket/SSE/Cookie)
//   - injects the team-invites script into team pages (/org/teams/** only);
//     it is the invite dialog enhancement, not a general-purpose hook
//   - serves the invitation API and the accept-invitation pages (/__bfe/invite/**)
//
// This package only does HTTP orchestration: parsing parameters, mapping error codes
// and rendering; business rules live in the invites package.
package gateway

import (
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"bfe/grafana-gateway/internal/buildinfo"
	"bfe/grafana-gateway/internal/config"
	"bfe/grafana-gateway/internal/grafana"
	"bfe/grafana-gateway/internal/invites"
	"bfe/grafana-gateway/internal/setup"
	"bfe/grafana-gateway/internal/supervisor"
)

//go:embed assets/team-invites.js
var teamInvitesScript []byte

// Options holds the dependencies used to construct the gateway.
type Options struct {
	Config     *config.Config
	Grafana    *grafana.Client
	Invites    *invites.Service
	Setup      *setup.Service
	Ready      *Readiness             // may be nil: readiness gating is disabled
	Supervisor *supervisor.Supervisor // may be nil (when grafana is not managed)
}

// Server is the gateway HTTP service.
type Server struct {
	cfg   *config.Config
	gf    *grafana.Client
	svc   *invites.Service
	setup *setup.Service
	ready *Readiness
	sup   *supervisor.Supervisor
	base  string // owned route prefix (including subPath), e.g. /grafana/__bfe/invite
}

func New(opts Options) *Server {
	return &Server{
		cfg:   opts.Config,
		gf:    opts.Grafana,
		svc:   opts.Invites,
		setup: opts.Setup,
		ready: opts.Ready,
		sup:   opts.Supervisor,
		base:  opts.Config.SubPath + "/__bfe/invite",
	}
}

// Handler returns the full route set: owned routes take precedence, everything
// else is handed to the reverse proxy.
func (s *Server) Handler() http.Handler {
	p := s.base
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+p+"/static/team-invites.js", s.handleTeamInvitesJS)
	mux.HandleFunc("GET "+p+"/api/status", s.handleStatus)
	mux.HandleFunc("GET "+p+"/api/me", s.handleMe)
	mux.HandleFunc("GET "+p+"/api/teams/{uid}/invites", s.handleListInvites)
	mux.HandleFunc("POST "+p+"/api/teams/{uid}/invites", s.handleCreateInvite)
	mux.HandleFunc("POST "+p+"/api/invites/{code}/revoke", s.handleRevokeInvite)
	mux.HandleFunc("POST "+p+"/api/invites/{code}/accept", s.handleAcceptInvite)
	mux.HandleFunc("GET "+p+"/{code}", s.handleAcceptPage)
	mux.HandleFunc("POST "+p+"/{code}/signup", s.handleSignup)
	if s.setup != nil {
		mux.HandleFunc("GET "+p+"/setup", s.handleSetupPage)
		mux.HandleFunc("POST "+p+"/setup/admin-password", s.handleSetupSubmit)
		mux.HandleFunc("POST "+p+"/setup/dismiss", s.handleSetupDismiss)
	}
	mux.Handle("/", s.reverseProxy())

	// Order: readiness gating first (not ready serves only the startup page), then
	// the first-run setup redirect, and the business routes last.
	var h http.Handler = mux
	if s.setup != nil {
		h = s.withSetupRedirect(h)
	}
	return s.withReadiness(h)
}

// ---------- Team-invites script and status ----------

func (s *Server) handleTeamInvitesJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	_, _ = w.Write(teamInvitesScript)
}

// handleStatus reports the gateway's own status (independent of grafana) for
// container and ops liveness checks.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{"gateway": "ok", "upstream": s.cfg.Upstream, "managesGrafana": s.cfg.StartGrafana}
	body["build"] = map[string]any{
		"version": buildinfo.Version,
		"commit":  buildinfo.Commit,
		"date":    buildinfo.Date,
	}
	if st := s.sup; st != nil {
		body["grafana"] = st.State()
	}
	if s.ready != nil {
		body["readiness"] = s.ready.Snapshot()
	}
	if s.setup != nil {
		body["setup"] = map[string]any{
			"initialized": s.setup.Initialized(),
			"needed":      s.setup.Needed(),
			"adminUser":   s.setup.AdminUser(),
		}
	}
	writeJSON(w, http.StatusOK, body)
}

// ---------- Invitation API ----------

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	id, list, err := s.svc.Me(r.Context(), r.Header.Get("Cookie"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":    map[string]any{"login": id.Login, "name": id.Name, "email": id.Email},
		"invites": list,
	})
}

func (s *Server) handleListInvites(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.List(r.Context(), r.Header.Get("Cookie"), r.PathValue("uid"), s.origin(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErr(w, &invites.Error{Kind: invites.KindForbidden, Code: "cross_origin", Message: "不接受跨站请求"})
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, &invites.Error{Kind: invites.KindBadRequest, Code: "bad_request", Message: "请求体不是合法 JSON"})
		return
	}
	inv, reused, err := s.svc.Create(r.Context(), r.Header.Get("Cookie"), r.PathValue("uid"), body.Email, s.origin(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invite": inv, "reused": reused})
}

func (s *Server) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErr(w, &invites.Error{Kind: invites.KindForbidden, Code: "cross_origin", Message: "不接受跨站请求"})
		return
	}
	if err := s.svc.Revoke(r.Context(), r.Header.Get("Cookie"), r.PathValue("code")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErr(w, &invites.Error{Kind: invites.KindForbidden, Code: "cross_origin", Message: "不接受跨站请求"})
		return
	}
	res, err := s.svc.Accept(r.Context(), r.Header.Get("Cookie"), r.PathValue("code"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"teamName": res.TeamName,
		"teamUid":  res.TeamUID,
		"redirect": res.Redirect,
	})
}

func (s *Server) handleAcceptPage(w http.ResponseWriter, r *http.Request) {
	data, err := s.svc.Page(r.Context(), r.Header.Get("Cookie"), r.PathValue("code"))
	if err != nil {
		writeErr(w, err)
		return
	}
	data.Error = r.URL.Query().Get("error")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if data.Title == "邀请不存在" {
		status = http.StatusNotFound
	}
	w.WriteHeader(status)
	if err := acceptPage.Execute(w, data); err != nil {
		slog.Error("渲染邀请页失败", "err", err)
	}
}

// ---------- Utilities ----------

func (s *Server) origin(r *http.Request) string {
	scheme := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(scheme, ','); i > 0 {
		scheme = scheme[:i]
	}
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme != "https" && scheme != "http" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	return s.cfg.PublicBase(scheme, r.Host)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, e *invites.Error) {
	body := map[string]any{"error": e.Code, "message": e.Message}
	for k, v := range e.Extra {
		body[k] = v
	}
	writeJSON(w, statusFor(e.Kind), body)
}

func statusFor(kind invites.ErrorKind) int {
	switch kind {
	case invites.KindBadRequest:
		return http.StatusBadRequest
	case invites.KindUnauthorized:
		return http.StatusUnauthorized
	case invites.KindForbidden:
		return http.StatusForbidden
	case invites.KindNotFound:
		return http.StatusNotFound
	case invites.KindConflict:
		return http.StatusConflict
	case invites.KindGone:
		return http.StatusGone
	case invites.KindUpstream:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// sameOrigin is a simple same-origin check for write operations that blocks forged
// submissions from third-party pages (CSRF).
// Browsers send Origin (or at least Referer) on POST; if both are absent the request
// is allowed so command-line debugging keeps working.
func sameOrigin(r *http.Request) bool {
	host := r.Host
	for _, h := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
		if h == "" {
			continue
		}
		u, err := urlParse(h)
		if err != nil {
			return false
		}
		return u == host
	}
	return true
}

func urlParse(raw string) (string, error) {
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return "", errors.New("非法 URL")
	}
	rest := raw[idx+3:]
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return rest, nil
}

// withSetupRedirect sends page navigations to the password setup page on first
// start when setup has not been skipped.
// API calls, static assets and the gateway's own paths are let through so that
// script loading and API calls are unaffected.
func (s *Server) withSetupRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.setup.Needed() || r.Method != http.MethodGet || !wantsHTML(r) ||
			isOwnPath(r.URL.Path, s.base) || strings.HasPrefix(r.URL.Path, "/api/") ||
			strings.HasPrefix(r.URL.Path, "/public/") || strings.HasPrefix(r.URL.Path, "/avatar/") ||
			strings.HasPrefix(r.URL.Path, "/login") {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, s.base+"/setup", http.StatusFound)
	})
}

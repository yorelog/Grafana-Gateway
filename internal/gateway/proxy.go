package gateway

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"bfe/grafana-gateway/internal/config"
)

// teamInvitesMarker guards against injecting the script tag twice and lets the
// page script identify its own tag.
const teamInvitesMarker = "data-bfe-team-invites"

// reverseProxy is a transparent reverse proxy: only the teams page HTML is
// rewritten, while every other request (API, static assets, WebSocket, SSE,
// cookies, uploads and downloads) is passed through untouched.
func (s *Server) reverseProxy() http.Handler {
	target, err := url.Parse(s.cfg.Upstream)
	if err != nil {
		// config already validated the URL; fail closed here to avoid a panic
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "上游地址非法", http.StatusBadGateway)
		})
	}

	rp := httputil.NewSingleHostReverseProxy(target)
	baseDirector := rp.Director
	rp.Director = func(req *http.Request) {
		incomingHost := req.Host
		baseDirector(req)
		// keep the external Host (Grafana uses it to build absolute URLs) and pass
		// the original one via X-Forwarded-Host
		req.Host = incomingHost
		if req.Header.Get("X-Forwarded-Host") == "" {
			req.Header.Set("X-Forwarded-Host", incomingHost)
		}
		if req.Header.Get("X-Forwarded-Proto") == "" {
			scheme := "http"
			if req.TLS != nil {
				scheme = "https"
			}
			req.Header.Set("X-Forwarded-Proto", scheme)
		}
		// disable compression so the HTML can be rewritten in ModifyResponse
		req.Header.Del("Accept-Encoding")
	}

	rp.ModifyResponse = func(resp *http.Response) error {
		if !shouldInjectTeamInvites(resp.Request, s.cfg) {
			return nil
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(strings.ToLower(ct), "text/html") {
			return nil
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		patched := injectTeamInvitesTag(body,
			s.cfg.SubPath+"/__bfe/invite/static/team-invites.js",
			s.cfg.SubPath+"/__bfe/invite")
		resp.Body = io.NopCloser(bytes.NewReader(patched))
		resp.ContentLength = int64(len(patched))
		resp.Header.Set("Content-Length", strconv.Itoa(len(patched)))
		for _, h := range []string{"ETag", "Content-Encoding", "Content-Md5", "Last-Modified"} {
			resp.Header.Del(h)
		}
		return nil
	}

	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		slog.Error("转发 grafana 失败", "path", r.URL.Path, "err", err)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, "网关无法访问 Grafana（%s）：%v\n", s.cfg.Upstream, err)
	}

	return rp
}

func shouldInjectTeamInvites(req *http.Request, cfg *config.Config) bool {
	if req == nil || req.Method != http.MethodGet {
		return false
	}
	path := req.URL.Path
	if cfg.SubPath != "" {
		if !strings.HasPrefix(path, cfg.SubPath) {
			return false
		}
		path = strings.TrimPrefix(path, cfg.SubPath)
	}
	return strings.HasPrefix(path, "/org/teams")
}

func injectTeamInvitesTag(body []byte, src, apiBase string) []byte {
	if bytes.Contains(body, []byte(teamInvitesMarker)) {
		return body
	}
	tag := []byte(fmt.Sprintf(`<script defer src="%s" %s data-bfe-api-base="%s"></script>`, src, teamInvitesMarker, apiBase))
	idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>"))
	if idx < 0 {
		return append(body, tag...)
	}
	out := make([]byte, 0, len(body)+len(tag)+1)
	out = append(out, body[:idx]...)
	out = append(out, tag...)
	out = append(out, body[idx:]...)
	return out
}

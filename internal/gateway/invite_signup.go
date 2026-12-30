package gateway

import (
	"log/slog"
	"net/http"
	"net/url"
)

// handleSignup handles the "set a password and join the team" submission of the
// acceptance page (mirroring the signup experience of Grafana invites).
// It is a plain form POST issued by the browser; on success it redirects to the
// Grafana login page, which then leads back to the original teams page.
func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "不接受跨站请求", http.StatusForbidden)
		return
	}
	code := r.PathValue("code")
	if err := r.ParseForm(); err != nil {
		s.redirectAcceptError(w, r, code, "请求格式不正确")
		return
	}

	res, e := s.svc.Signup(r.Context(), code,
		r.PostFormValue("name"), r.PostFormValue("password"), r.PostFormValue("confirm"))
	if e != nil {
		slog.Warn("邀请自助注册失败", "code", code, "err", e)
		s.redirectAcceptError(w, r, code, e.Message)
		return
	}
	slog.Info("邀请自助注册成功", "login", res.Login, "code", code)
	http.Redirect(w, r, res.LoginURL, http.StatusSeeOther)
}

func (s *Server) redirectAcceptError(w http.ResponseWriter, r *http.Request, code, msg string) {
	http.Redirect(w, r, s.base+"/"+code+"?error="+url.QueryEscape(msg), http.StatusSeeOther)
}

package gateway

import (
	"log/slog"
	"net/http"
	"net/url"

	"bfe/grafana-gateway/internal/setup"
)

// First-run setup: change the initial admin password.
// The state is persisted in the bfe_gateway_config table of grafana.db; the
// password itself is changed through Grafana's official API (see the setup package).

func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{
		"AdminUser":     s.setup.AdminUser(),
		"Action":        s.base + "/setup/admin-password",
		"DismissAction": s.base + "/setup/dismiss",
		"Home":          "/",
		"MinLen":        setup.MinPasswordLength,
		"Done":          s.setup.Initialized(),
		"Error":         r.URL.Query().Get("error"),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := setupPage.Execute(w, data); err != nil {
		slog.Error("渲染首启引导页失败", "err", err)
	}
}

func (s *Server) handleSetupSubmit(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "不接受跨站请求", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		redirectSetupError(w, r, s.base, "请求格式不正确")
		return
	}
	if err := s.setup.SetPassword(r.Context(), r.PostFormValue("password"), r.PostFormValue("confirm")); err != nil {
		slog.Warn("修改管理员初始密码失败", "err", err)
		redirectSetupError(w, r, s.base, err.Error())
		return
	}
	slog.Info("已更新 Grafana 管理员初始密码", "admin", s.setup.AdminUser())
	http.Redirect(w, r, s.base+"/setup", http.StatusSeeOther)
}

func (s *Server) handleSetupDismiss(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "不接受跨站请求", http.StatusForbidden)
		return
	}
	if err := s.setup.Dismiss(); err != nil {
		slog.Error("记录“稍后设置”失败", "err", err)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func redirectSetupError(w http.ResponseWriter, r *http.Request, base, msg string) {
	http.Redirect(w, r, base+"/setup?error="+url.QueryEscape(msg), http.StatusSeeOther)
}

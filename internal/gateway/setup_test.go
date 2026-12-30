package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"bfe/grafana-gateway/internal/grafana"
	"bfe/grafana-gateway/internal/setup"
)

// Before readiness, page navigations get the startup page (auto-refreshing) instead of a
// "connection refused" error.
func TestReadinessGate(t *testing.T) {
	env := newTestEnv(t)
	env.srv.ready = NewReadiness(env.cfg.Upstream)

	req := httptest.NewRequest(http.MethodGet, "/org/teams/edit/team-abc/members", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未就绪应 503，得到 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Grafana 正在启动") {
		t.Fatalf("应返回启动页: %s", rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "3" {
		t.Fatalf("启动页应带 Retry-After: %v", rec.Header())
	}

	// API requests get a JSON 503 so frontend scripts can detect the state.
	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Accept", "application/json")
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "grafana_starting") {
		t.Fatalf("接口未就绪应 503 grafana_starting，得到 %d: %s", rec.Code, rec.Body.String())
	}

	// Gateway-owned paths bypass the readiness gate (status endpoints, injected script).
	rec = env.do(t, http.MethodGet, "/__bfe/invite/static/team-invites.js", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("注入脚本应放行，得到 %d", rec.Code)
	}

	// Once ready, requests are proxied as usual.
	env.srv.ready.MarkReady()
	rec = env.do(t, http.MethodGet, "/api/health", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("就绪后应透传，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

func (e *testEnv) postForm(t *testing.T, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	return rec
}

// TestSetupFlow covers the first-run bootstrap: an uninitialized instance redirects page
// navigations to setup, and a successful password change is persisted and takes effect.
func TestSetupFlow(t *testing.T) {
	env := newTestEnv(t)
	gf := grafana.New(env.cfg.Upstream, "", env.gf.adminLogin, env.gf.adminPass, "auto")
	env.srv.setup = setup.New(env.st, gf, env.gf.adminLogin)

	// Page navigation is redirected.
	req := httptest.NewRequest(http.MethodGet, "/org/teams/edit/team-abc/members", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/__bfe/invite/setup" {
		t.Fatalf("未初始化应引导到 setup，得到 %d %v", rec.Code, rec.Header())
	}

	// API requests are not redirected.
	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Accept", "application/json")
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatal("API 请求不应被引导")
	}

	// The setup page is reachable.
	rec = env.do(t, http.MethodGet, "/__bfe/invite/setup", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "首次启动：请修改管理员密码") {
		t.Fatalf("setup 页不正确: %d", rec.Code)
	}

	// Too short password: redirect back with an error and keep the state unchanged.
	rec = env.postForm(t, "/__bfe/invite/setup/admin-password", url.Values{"password": {"short"}, "confirm": {"short"}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("过短密码应报错重定向，得到 %d %v", rec.Code, rec.Header())
	}
	if env.srv.setup.Initialized() {
		t.Fatal("失败时不应标记已初始化")
	}

	// Successful password change.
	rec = env.postForm(t, "/__bfe/invite/setup/admin-password", url.Values{
		"password": {"NewPass#2026"}, "confirm": {"NewPass#2026"},
	})
	if rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("改密应成功，得到 %d %v", rec.Code, rec.Header())
	}

	env.gf.mu.Lock()
	gotPass := env.gf.adminPass
	env.gf.mu.Unlock()
	if gotPass != "NewPass#2026" {
		t.Fatalf("Grafana 侧密码未更新: %q", gotPass)
	}
	if !env.srv.setup.Initialized() {
		t.Fatal("应标记已初始化")
	}
	if gf := grafana.New(env.cfg.Upstream, "", "admin", "NewPass#2026", "auto"); gf.VerifyLogin(t.Context(), "admin", "NewPass#2026") != nil {
		t.Fatal("新密码应可登录")
	}

	// After setup, page navigations are no longer redirected.
	req = httptest.NewRequest(http.MethodGet, "/org/teams/edit/team-abc/members", nil)
	req.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusFound {
		t.Fatal("已初始化后不应再引导")
	}

	// The setup page shows the completed state.
	rec = env.do(t, http.MethodGet, "/__bfe/invite/setup", "", "")
	if !strings.Contains(rec.Body.String(), "管理员密码已更新") {
		t.Fatalf("应展示完成态: %d", rec.Code)
	}
}

// TestSetupDismiss covers choosing "set up later", which disables the forced redirect.
func TestSetupDismiss(t *testing.T) {
	env := newTestEnv(t)
	env.srv.setup = setup.New(env.st, grafana.New(env.cfg.Upstream, "", "admin", "admin", "auto"), "admin")

	rec := env.postForm(t, "/__bfe/invite/setup/dismiss", url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("跳过应重定向，得到 %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/org/teams/edit/team-abc/members", nil)
	req.Header.Set("Accept", "text/html")
	rec2 := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec2, req)
	if rec2.Code == http.StatusFound {
		t.Fatal("跳过之后不应再引导")
	}
}

// When Basic auth is unavailable (either disabled or the stored password differs from the
// configured one), the gateway must still perform admin operations through a POST /login session.
// Reproduces the production failure "grafana api 401 Invalid username or password" when creating an account.
func TestAdminSessionLoginWhenBasicDisabled(t *testing.T) {
	env := newTestEnv(t)
	env.gf.mu.Lock()
	env.gf.basicEnabled = false
	env.gf.mu.Unlock()

	gf := grafana.New(env.cfg.Upstream, "", "admin", "admin", "auto")
	env.srv.setup = setup.New(env.st, gf, "admin")

	rec := env.postForm(t, "/__bfe/invite/setup/admin-password", url.Values{
		"password": {"NewPass#2026"}, "confirm": {"NewPass#2026"},
	})
	if rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("仅会话登录也应能改密，得到 %d %v", rec.Code, rec.Header())
	}

	id, err := gf.CreateUser(t.Context(), "新人", "newbie2@example.com", "newbie2", "Passw0rd!")
	if err != nil || id == 0 {
		t.Fatalf("仅会话登录后创建账号应成功: id=%d err=%v", id, err)
	}

	// A failed session login must return 401 rather than silently succeeding when the Basic
	// fallback is disabled.
	basicOnly := grafana.New(env.cfg.Upstream, "", "admin", "wrong-pass", "auto")
	if _, err := basicOnly.CreateUser(t.Context(), "x", "x@example.com", "x", "Passw0rd!"); err == nil {
		t.Fatal("错误密码应报错")
	}
}

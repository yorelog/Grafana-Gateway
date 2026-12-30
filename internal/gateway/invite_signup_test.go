package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"bfe/grafana-gateway/internal/store"
)

// TestInviteSignupFlow covers an invite sent to an unregistered email: the accept page shows
// "set a password and join the team", and submitting it creates the account and adds it directly to the team.
func TestInviteSignupFlow(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()

	// Create an invite for an email that has no account yet, via the admin API.
	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"Newbie@Example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("创建邀请失败: %d %s", rec.Code, rec.Body.String())
	}
	code := decode(t, rec)["invite"].(map[string]any)["code"].(string)

	// Open the accept page while signed out: the signup form should be rendered.
	req := httptest.NewRequest(http.MethodGet, "/__bfe/invite/"+code, nil)
	req.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	page := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, "设置密码并加入团队") {
		t.Fatalf("未注册邮箱应展示设置密码表单: %d %s", rec.Code, page)
	}
	if !strings.Contains(page, "/__bfe/invite/"+code+"/signup") {
		t.Fatalf("表单 action 不正确: %s", page)
	}

	// Password mismatch: redirect back with an error and do not create the account.
	rec = env.postForm(t, "/__bfe/invite/"+code+"/signup", url.Values{
		"name": {"新人"}, "password": {"Passw0rd!"}, "confirm": {"Passw0rd?"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("密码不一致应报错: %d %v", rec.Code, rec.Header())
	}
	env.gf.mu.Lock()
	created := len(env.gf.createdUsers)
	env.gf.mu.Unlock()
	if created != 0 {
		t.Fatal("校验失败时不应创建账号")
	}

	// Happy path: create account -> join org -> join team -> invite accepted -> redirect to login.
	rec = env.postForm(t, "/__bfe/invite/"+code+"/signup", url.Values{
		"name": {"新人"}, "password": {"Passw0rd!"}, "confirm": {"Passw0rd!"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("注册应重定向，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/login?redirectTo=") {
		t.Fatalf("应跳登录页并回跳团队页: %q", loc)
	}

	env.gf.mu.Lock()
	uid, ok := env.gf.createdUsers["newbie@example.com"]
	orgAdds := append([]string{}, env.gf.orgAdds...)
	memberAdds := append([]int64{}, env.gf.memberAdds...)
	env.gf.mu.Unlock()
	if !ok || uid == 0 {
		t.Fatalf("未创建账号: %v", env.gf.createdUsers)
	}
	if len(orgAdds) != 1 || orgAdds[0] != "newbie" {
		t.Fatalf("未加入组织: %v", orgAdds)
	}
	if len(memberAdds) != 1 || memberAdds[0] != uid {
		t.Fatalf("未加入团队: %v", memberAdds)
	}

	saved, err := env.st.InviteByCode(code)
	if err != nil || saved.Status != store.StatusAccepted {
		t.Fatalf("邀请应标记为已接受: %+v %v", saved, err)
	}

	// Submitting again: the invite is already accepted, so the request must be rejected.
	rec = env.postForm(t, "/__bfe/invite/"+code+"/signup", url.Values{
		"name": {"新人"}, "password": {"Passw0rd!"}, "confirm": {"Passw0rd!"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("已接受邀请不应再注册: %d %v", rec.Code, rec.Header())
	}
}

// TestInviteSignupWhenAccountExists covers an invite whose email already has an account: no
// signup form is rendered, signup POSTs are rejected, and the user is told to log in.
func TestInviteSignupWhenAccountExists(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()

	// lisi@example.com already has an account (id=7) in the test database.
	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"lisi@example.com"}`)
	code := decode(t, rec)["invite"].(map[string]any)["code"].(string)

	req := httptest.NewRequest(http.MethodGet, "/__bfe/invite/"+code, nil)
	req.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	page := rec.Body.String()
	if strings.Contains(page, "设置密码并加入团队") {
		t.Fatalf("已有账号不应展示注册表单: %s", page)
	}
	if !strings.Contains(page, "登录后接受邀请") {
		t.Fatalf("应提示登录: %s", page)
	}

	rec = env.postForm(t, "/__bfe/invite/"+code+"/signup", url.Values{
		"name": {"张三"}, "password": {"Passw0rd!"}, "confirm": {"Passw0rd!"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("已有账号不应允许注册: %d %v", rec.Code, rec.Header())
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, url.QueryEscape("已有 Grafana 账号")) {
		t.Fatalf("错误提示应说明账号已存在: %q", loc)
	}
}

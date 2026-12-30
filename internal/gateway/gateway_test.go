package gateway

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"bfe/grafana-gateway/internal/config"
	"bfe/grafana-gateway/internal/grafana"
	"bfe/grafana-gateway/internal/invites"
	"bfe/grafana-gateway/internal/store"
)

// ---------- fake grafana ----------

type fakeGrafana struct {
	mu           sync.Mutex
	identities   map[string]grafana.Identity
	permissions  map[string]map[string][]string
	memberAdds   []int64
	orgAdds      []string
	adminLogin   string
	adminPass    string
	adminTokens  map[string]bool
	basicEnabled bool
	createdUsers map[string]int64
	nextUserID   int64
	srv          *httptest.Server
}

func newFakeGrafana(t *testing.T) *fakeGrafana {
	t.Helper()
	f := &fakeGrafana{
		identities:   map[string]grafana.Identity{},
		permissions:  map[string]map[string][]string{},
		adminLogin:   "admin",
		adminPass:    "admin",
		adminTokens:  map[string]bool{},
		basicEnabled: true,
		createdUsers: map[string]int64{},
		nextUserID:   100,
	}
	mux := http.NewServeMux()
	// POST /login behaves like Grafana 13.x: it only accepts a JSON body and sets a
	// grafana_session cookie on success.
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"statusCode":400,"messageId":"form-auth.invalid","message":"bad login data"}`))
			return
		}
		var body struct {
			User     string `json:"user"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		valid := body.User == f.adminLogin && body.Password == f.adminPass
		token := ""
		if valid {
			token = "sess-" + itoaTest(int64(len(f.adminTokens)+1))
			f.adminTokens[token] = true
		}
		f.mu.Unlock()
		if !valid {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"statusCode":401,"messageId":"password-auth.failed","message":"Invalid username or password"}`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "grafana_session", Value: token, Path: "/"})
		writeJSON(w, http.StatusOK, map[string]string{"message": "Logged in"})
	})
	mux.HandleFunc("/api/user", func(w http.ResponseWriter, r *http.Request) {
		// Regular users authenticate with their session cookie (proxied through).
		if id, ok := f.identities[r.Header.Get("Cookie")]; ok {
			writeJSON(w, http.StatusOK, id)
			return
		}
		// Admin: session cookie or Basic auth (used by the first-run password change flow).
		if f.adminAuthorized(r) {
			writeJSON(w, http.StatusOK, grafana.Identity{ID: 1, Login: "admin", Email: "admin@example.com", OrgID: 1, IsGrafanaAdmin: true})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Unauthorized"}`))
	})
	mux.HandleFunc("/api/access-control/user/permissions", func(w http.ResponseWriter, r *http.Request) {
		perms := f.permissions[r.Header.Get("Cookie")]
		if perms == nil {
			perms = map[string][]string{}
		}
		writeJSON(w, http.StatusOK, perms)
	})
	mux.HandleFunc("/api/teams/{uid}/members", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			UserID int64 `json:"userId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.memberAdds = append(f.memberAdds, body.UserID)
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"message": "Member added to Team"})
	})
	mux.HandleFunc("/api/orgs/{orgID}/users", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			LoginOrEmail string `json:"loginOrEmail"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.orgAdds = append(f.orgAdds, body.LoginOrEmail)
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"message": "User added to organization"})
	})
	index := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><body><div id="reactRoot"></div></body></html>`))
	}
	mux.HandleFunc("/org/teams/edit/{uid}/{page}", index)
	mux.HandleFunc("/api/admin/users", func(w http.ResponseWriter, r *http.Request) {
		if !f.adminAuthorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Name     string `json:"name"`
			Email    string `json:"email"`
			Login    string `json:"login"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		if _, exists := f.createdUsers[body.Email]; exists {
			f.mu.Unlock()
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = w.Write([]byte(`{"message":"User with email already exists"}`))
			return
		}
		f.nextUserID++
		id := f.nextUserID
		f.createdUsers[body.Email] = id
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "uid": "u" + itoaTest(id), "message": "User created"})
	})
	mux.HandleFunc("/api/admin/users/{id}/password", func(w http.ResponseWriter, r *http.Request) {
		if !f.adminAuthorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.adminPass = body.Password
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"message": "User password updated"})
	})
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"database": "ok"})
	})
	// Simulates Grafana being configured with serve_from_sub_path.
	outer := http.NewServeMux()
	outer.Handle("/grafana/", http.StripPrefix("/grafana", mux))
	outer.Handle("/", mux)
	f.srv = httptest.NewServer(outer)
	t.Cleanup(f.srv.Close)
	return f
}

// adminAuthorized checks auth for admin endpoints: session cookie first, then Basic auth
// (which can be disabled to reproduce the 401).
func (f *fakeGrafana) adminAuthorized(r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ck, err := r.Cookie("grafana_session"); err == nil && f.adminTokens[ck.Value] {
		return true
	}
	if !f.basicEnabled {
		return false
	}
	login, pass, ok := r.BasicAuth()
	return ok && login == f.adminLogin && pass == f.adminPass
}

// ---------- test env ----------

type testEnv struct {
	cfg *config.Config
	st  *store.Store
	gf  *fakeGrafana
	srv *Server
}

func newTestEnv(t *testing.T, opts ...func(*config.Config)) *testEnv {
	t.Helper()
	fake := newFakeGrafana(t)
	dbPath := filepath.Join(t.TempDir(), "grafana.db")

	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE team (id INTEGER PRIMARY KEY, org_id INTEGER NOT NULL, name TEXT, uid TEXT)`,
		`CREATE TABLE team_member (id INTEGER PRIMARY KEY, uid TEXT, org_id INTEGER, team_id INTEGER, user_id INTEGER,
			external INTEGER, permission INTEGER, created DATETIME, updated DATETIME)`,
		`CREATE TABLE org_user (id INTEGER PRIMARY KEY, org_id INTEGER, user_id INTEGER, role TEXT, created DATETIME, updated DATETIME)`,
		`CREATE TABLE user (id INTEGER PRIMARY KEY, uid TEXT, login TEXT, email TEXT, org_id INTEGER)`,
		`INSERT INTO team (id, org_id, name, uid) VALUES (10, 1, '智能负载', 'team-abc')`,
		`INSERT INTO user (id, uid, login, email, org_id) VALUES (7, 'u7', 'lisi', 'lisi@example.com', 1)`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("建表失败: %v (%s)", err, stmt)
		}
	}
	_ = raw.Close()

	cfg := &config.Config{
		Listen:         ":0",
		Upstream:       fake.srv.URL,
		DBPath:         dbPath,
		OrgID:          1,
		AdminUser:      "admin",
		AdminPassword:  "admin",
		InviteTTL:      168 * time.Hour,
		StartGrafana:   false,
		GrafanaCommand: []string{"/run.sh"},
		PublicBaseURL:  "",
		SubPath:        "",
	}
	for _, opt := range opts {
		opt(cfg)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("打开邀请库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	gf := grafana.New(cfg.Upstream, cfg.SubPath, cfg.AdminUser, cfg.AdminPassword, "auto")
	svc := invites.New(st, gf, cfg.OrgID, cfg.InviteTTL, cfg.SubPath)
	srv := New(Options{Config: cfg, Grafana: gf, Invites: svc})
	return &testEnv{cfg: cfg, st: st, gf: fake, srv: srv}
}

func (e *testEnv) do(t *testing.T, method, path, cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	return rec
}

func itoaTest(v int64) string { return strconv.FormatInt(v, 10) }

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v (%s)", err, rec.Body.String())
	}
	return out
}

func (e *testEnv) loginAdmin() {
	e.gf.identities["admin-session"] = grafana.Identity{ID: 1, Login: "admin", Email: "admin@example.com", OrgID: 1, IsGrafanaAdmin: true}
}

func (e *testEnv) createInvite(t *testing.T) string {
	t.Helper()
	rec := e.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"lisi@example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("创建邀请期望 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	return decode(t, rec)["invite"].(map[string]any)["code"].(string)
}

// ---------- tests ----------

func TestTeamInvitesScriptInjectedIntoTeamPagesOnly(t *testing.T) {
	env := newTestEnv(t)

	rec := env.do(t, http.MethodGet, "/org/teams/edit/team-abc/members", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `/__bfe/invite/static/team-invites.js`) {
		t.Fatalf("团队页应注入脚本: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Index(rec.Body.String(), "team-invites.js") > strings.Index(rec.Body.String(), "</body>") {
		t.Fatal("脚本应插在 </body> 之前")
	}

	rec = env.do(t, http.MethodGet, "/api/health", "", "")
	if strings.Contains(rec.Body.String(), "team-invites.js") {
		t.Fatalf("非团队页不应注入: %s", rec.Body.String())
	}
	if rec.Header().Get("Content-Length") == "" {
		t.Fatal("透传响应应保留 Content-Length")
	}
}

func TestCreateListAndReuse(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()

	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"Lisi@Example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("创建期望 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	out := decode(t, rec)
	inv := out["invite"].(map[string]any)
	code := inv["code"].(string)
	if !strings.HasSuffix(inv["url"].(string), "/__bfe/invite/"+code) {
		t.Fatalf("链接不正确: %v", inv["url"])
	}

	saved, err := env.st.InviteByCode(code)
	if err != nil {
		t.Fatalf("读邀请失败: %v", err)
	}
	if saved.Email != "lisi@example.com" || saved.TeamID != 10 {
		t.Fatalf("落库不正确: %+v", saved)
	}

	rec = env.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"lisi@example.com"}`)
	if reused, _ := decode(t, rec)["reused"].(bool); !reused {
		t.Fatal("同邮箱应复用已有邀请")
	}

	rec = env.do(t, http.MethodGet, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", "")
	list, _ := decode(t, rec)["invites"].([]any)
	if len(list) != 1 {
		t.Fatalf("期望 1 条待接受邀请，得到 %d", len(list))
	}
}

func TestCreateDeniedWithoutPermission(t *testing.T) {
	env := newTestEnv(t)
	env.gf.identities["viewer"] = grafana.Identity{ID: 8, Login: "viewer", Email: "viewer@example.com", OrgID: 1}
	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "viewer", `{"email":"a@b.com"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无权限应 403，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAcceptJoinsTeam(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()
	code := env.createInvite(t)

	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/invites/"+code+"/accept", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401，得到 %d", rec.Code)
	}
	if decode(t, rec)["loginUrl"] == "" {
		t.Fatal("未登录应给出 loginUrl")
	}

	env.gf.identities["lisi-session"] = grafana.Identity{ID: 7, Login: "lisi", Email: "lisi@example.com", OrgID: 1}
	rec = env.do(t, http.MethodPost, "/__bfe/invite/api/invites/"+code+"/accept", "lisi-session", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("接受期望 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	out := decode(t, rec)
	if out["redirect"] != "/org/teams/edit/team-abc/members" {
		t.Fatalf("跳转不正确: %v", out["redirect"])
	}

	env.gf.mu.Lock()
	if len(env.gf.memberAdds) != 1 || env.gf.memberAdds[0] != 7 || len(env.gf.orgAdds) != 1 {
		t.Fatalf("成员/组织写入不符合预期: %+v %+v", env.gf.memberAdds, env.gf.orgAdds)
	}
	env.gf.mu.Unlock()

	saved, _ := env.st.InviteByCode(code)
	if saved.Status != store.StatusAccepted || saved.AcceptedByUserID != 7 {
		t.Fatalf("状态未更新: %+v", saved)
	}

	rec = env.do(t, http.MethodPost, "/__bfe/invite/api/invites/"+code+"/accept", "lisi-session", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("重复接受应 409，得到 %d", rec.Code)
	}
}

func TestAcceptEmailMismatch(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()
	code := env.createInvite(t)

	env.gf.identities["other"] = grafana.Identity{ID: 9, Login: "other", Email: "other@example.com", OrgID: 1}
	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/invites/"+code+"/accept", "other", "")
	if rec.Code != http.StatusForbidden || decode(t, rec)["error"] != "email_mismatch" {
		t.Fatalf("邮箱不一致应 403 email_mismatch，得到 %d: %s", rec.Code, rec.Body.String())
	}
	env.gf.mu.Lock()
	defer env.gf.mu.Unlock()
	if len(env.gf.memberAdds) != 0 {
		t.Fatalf("不应写成员: %+v", env.gf.memberAdds)
	}
}

func TestRevokeThenAcceptGone(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()
	code := env.createInvite(t)

	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/invites/"+code+"/revoke", "admin-session", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("撤销期望 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	env.gf.identities["lisi-session"] = grafana.Identity{ID: 7, Login: "lisi", Email: "lisi@example.com", OrgID: 1}
	rec = env.do(t, http.MethodPost, "/__bfe/invite/api/invites/"+code+"/accept", "lisi-session", "")
	if rec.Code != http.StatusGone {
		t.Fatalf("已撤销应 410，得到 %d", rec.Code)
	}
}

func TestAcceptPageStates(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()
	code := env.createInvite(t)

	rec := env.do(t, http.MethodGet, "/__bfe/invite/"+code, "", "")
	page := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, "/login?redirectTo=") || strings.Contains(page, "接受邀请，加入团队") {
		t.Fatalf("未登录页面内容不正确: %d %s", rec.Code, page)
	}
	if !strings.Contains(page, "智能负载") || !strings.Contains(page, "lisi@example.com") {
		t.Fatalf("页面应展示团队与邮箱: %s", page)
	}

	env.gf.identities["lisi-session"] = grafana.Identity{ID: 7, Login: "lisi", Email: "lisi@example.com", OrgID: 1}
	rec = env.do(t, http.MethodGet, "/__bfe/invite/"+code, "lisi-session", "")
	if !strings.Contains(rec.Body.String(), "接受邀请，加入团队") {
		t.Fatalf("登录后应展示接受按钮: %s", rec.Body.String())
	}

	rec = env.do(t, http.MethodGet, "/__bfe/invite/does-not-exist", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在邀请应 404，得到 %d", rec.Code)
	}
}

func TestAlreadyMemberRejected(t *testing.T) {
	env := newTestEnv(t)
	env.loginAdmin()
	// Insert a membership row directly into the Grafana tables to verify early rejection.
	raw, err := sql.Open("sqlite", "file:"+env.cfg.DBPath)
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO team_member (org_id, team_id, user_id) VALUES (1, 10, 7)`); err != nil {
		t.Fatalf("插入成员失败: %v", err)
	}
	_ = raw.Close()

	rec := env.do(t, http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"lisi@example.com"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("已是成员应 409，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSubPathMode(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.SubPath = "/grafana" })

	rec := env.do(t, http.MethodGet, "/grafana/org/teams/edit/team-abc/members", "", "")
	if !strings.Contains(rec.Body.String(), `src="/grafana/__bfe/invite/static/team-invites.js"`) {
		t.Fatalf("注入地址未带子路径: %s", rec.Body.String())
	}
	rec = env.do(t, http.MethodGet, "/grafana/__bfe/invite/static/team-invites.js", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "邀请用户") {
		t.Fatalf("子路径下脚本不可用: %d", rec.Code)
	}

	env.loginAdmin()
	rec = env.do(t, http.MethodPost, "/grafana/__bfe/invite/api/teams/team-abc/invites", "admin-session", `{"email":"lisi@example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("子路径创建期望 200，得到 %d: %s", rec.Code, rec.Body.String())
	}
	inv := decode(t, rec)["invite"].(map[string]any)
	if !strings.Contains(inv["url"].(string), "/grafana/__bfe/invite/") {
		t.Fatalf("链接未带子路径: %v", inv["url"])
	}

	env.gf.identities["lisi-session"] = grafana.Identity{ID: 7, Login: "lisi", Email: "lisi@example.com", OrgID: 1}
	rec = env.do(t, http.MethodPost, "/grafana/__bfe/invite/api/invites/"+inv["code"].(string)+"/accept", "lisi-session", "")
	if rec.Code != http.StatusOK || decode(t, rec)["redirect"] != "/grafana/org/teams/edit/team-abc/members" {
		t.Fatalf("子路径接受不正确: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	env := newTestEnv(t)
	req := httptest.NewRequest(http.MethodPost, "/__bfe/invite/api/teams/team-abc/invites", strings.NewReader(`{"email":"a@b.com"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example.com")
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("跨站请求应 403，得到 %d", rec.Code)
	}
}

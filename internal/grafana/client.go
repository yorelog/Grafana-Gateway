// Package grafana wraps calls to Grafana's public HTTP API: identity, permissions, adding a user to
// an org, adding a member to a team, team info, and creating accounts / changing passwords.
//
// Administrative operations obtain a session cookie through Grafana's own login endpoint POST /login
// (the same way a browser does) instead of relying on Basic Auth, which returns 401 when the instance
// has auth.basic disabled or when the password no longer matches the one stored in the database.
// The authentication order can be selected with BFE_GATEWAY_ADMIN_AUTH=auto|session|basic; auto means
// session first, Basic as the fallback.
package grafana

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrNotLoggedIn is returned when the request carries no valid Grafana session.
var ErrNotLoggedIn = errors.New("未登录")

// ErrUserExists is returned when the email/login already exists while creating an account
// (Grafana replies 412).
var ErrUserExists = errors.New("用户已存在")

// APIError is an unexpected status returned by the Grafana API.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("grafana api %d: %s", e.Status, e.Message) }

// Identity mirrors GET /api/user.
type Identity struct {
	ID             int64  `json:"id"`
	UID            string `json:"uid,omitempty"`
	Login          string `json:"login"`
	Email          string `json:"email"`
	Name           string `json:"name,omitempty"`
	OrgID          int64  `json:"orgId"`
	IsGrafanaAdmin bool   `json:"isGrafanaAdmin"`
}

// Team holds basic team information.
type Team struct {
	ID   int64  `json:"id"`
	UID  string `json:"uid"`
	Name string `json:"name"`
}

// Client is a Grafana API client.
type Client struct {
	base      string
	subPath   string
	adminUser string
	adminPass string
	authMode  string // auto | session | basic
	timeout   time.Duration

	httpClient *http.Client

	mu      sync.RWMutex
	session []*http.Cookie
}

func New(base, subPath, adminUser, adminPass, authMode string) *Client {
	mode := strings.ToLower(strings.TrimSpace(authMode))
	switch mode {
	case "basic", "session":
	default:
		mode = "auto"
	}
	return &Client{
		base:       strings.TrimRight(base, "/"),
		subPath:    subPath,
		adminUser:  adminUser,
		adminPass:  adminPass,
		authMode:   mode,
		timeout:    20 * time.Second,
		httpClient: &http.Client{Timeout: 20 * time.Second},
	}
}

// HasAdminCredentials reports whether an admin account is configured; with the password missing,
// only an existing session (which usually does not exist) can be used.
func (c *Client) HasAdminCredentials() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.adminUser != ""
}

func (c *Client) adminCreds() (string, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.adminUser, c.adminPass
}

// SetAdminPassword switches the admin password at runtime (it takes effect immediately after the
// first-run password change) and drops the old session.
func (c *Client) SetAdminPassword(password string) {
	c.mu.Lock()
	c.adminPass = password
	c.session = nil
	c.mu.Unlock()
}

// ---------- basic request sending ----------

func (c *Client) send(req *http.Request, hasBody bool) (int, []byte, error) {
	req.Header.Set("Accept", "application/json")
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) jsonRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+c.subPath+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return req, nil
}

// ---------- caller session (browser cookie pass-through) ----------

func (c *Client) doWithCookie(ctx context.Context, method, path, cookie string, body []byte) (int, []byte, error) {
	req, err := c.jsonRequest(ctx, method, path, body)
	if err != nil {
		return 0, nil, err
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return c.send(req, body != nil)
}

// ---------- admin: session first, Basic as fallback ----------

func (c *Client) doAdmin(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	switch c.authMode {
	case "basic":
		return c.doWithBasic(ctx, method, path, body)
	case "session":
		return c.doWithSession(ctx, method, path, body)
	default: // auto
		status, raw, err := c.doWithSession(ctx, method, path, body)
		if err == nil && status != http.StatusUnauthorized {
			return status, raw, nil
		}
		// Session login/authentication failed -> fall back to Basic (for deployments that disabled form login
		// or where the credentials are only effective with Basic).
		return c.doWithBasic(ctx, method, path, body)
	}
}

func (c *Client) doWithBasic(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	user, pass := c.adminCreds()
	if user == "" || pass == "" {
		return 0, nil, errors.New("未配置 Grafana 管理员账号（BFE_INVITE_ADMIN_USER/BFE_INVITE_ADMIN_PASSWORD）")
	}
	req, err := c.jsonRequest(ctx, method, path, body)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(user, pass)
	return c.send(req, body != nil)
}

func (c *Client) doWithSession(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	if err := c.ensureSession(ctx); err != nil {
		return 0, nil, err
	}
	status, raw, err := c.doWithCookies(ctx, method, path, c.sessionCookies(), body)
	if err != nil {
		return 0, nil, err
	}
	if status != http.StatusUnauthorized {
		return status, raw, nil
	}
	// Session expired: clear it and log in once more; if that still fails, return 401 and leave it to the
	// caller / the fallback logic.
	c.clearSession()
	if lerr := c.ensureSession(ctx); lerr != nil {
		return status, raw, nil
	}
	return c.doWithCookies(ctx, method, path, c.sessionCookies(), body)
}

func (c *Client) doWithCookies(ctx context.Context, method, path string, cookies []*http.Cookie, body []byte) (int, []byte, error) {
	req, err := c.jsonRequest(ctx, method, path, body)
	if err != nil {
		return 0, nil, err
	}
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	return c.send(req, body != nil)
}

func (c *Client) sessionCookies() []*http.Cookie {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]*http.Cookie(nil), c.session...)
}

func (c *Client) clearSession() {
	c.mu.Lock()
	c.session = nil
	c.mu.Unlock()
}

func (c *Client) hasSession() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.session) > 0
}

func (c *Client) ensureSession(ctx context.Context) error {
	if c.hasSession() {
		return nil
	}
	user, pass := c.adminCreds()
	if user == "" {
		return errors.New("未配置 Grafana 管理员账号（BFE_INVITE_ADMIN_USER）")
	}
	status, cookies, err := c.loginOnce(ctx, user, pass)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return &APIError{Status: status, Message: "登录失败：用户名或密码不正确（如已改过管理员密码，请更新 BFE_INVITE_ADMIN_PASSWORD，或清除库内 bfe_gateway_config 的 admin_password 后重启）"}
	}
	if len(cookies) == 0 {
		return errors.New("登录成功但未收到会话 cookie")
	}
	c.mu.Lock()
	c.session = cookies
	c.mu.Unlock()
	return nil
}

// loginOnce calls Grafana's POST /login.
// Note: the login endpoint of Grafana 13.x only accepts a JSON request body
// (form encoding returns 400 form-auth.invalid).
func (c *Client) loginOnce(ctx context.Context, user, password string) (int, []*http.Cookie, error) {
	payload, err := json.Marshal(map[string]string{"user": user, "password": password})
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+c.subPath+"/login", bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// Note: Origin/Referer are deliberately left unset -- Grafana's CSRF check only runs when those
	// headers are present.

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, resp.Cookies(), nil
}

// VerifyLogin performs one real login with the given credentials (to confirm the new password works
// after a change).
func (c *Client) VerifyLogin(ctx context.Context, login, password string) error {
	status, cookies, err := c.loginOnce(ctx, login, password)
	if err != nil {
		return err
	}
	if status != http.StatusOK || len(cookies) == 0 {
		return &APIError{Status: status, Message: "登录校验失败：用户名或密码不正确"}
	}
	return nil
}

// ---------- public endpoints ----------

// Identity identifies the caller through the caller's own session (no privilege escalation).
func (c *Client) Identity(ctx context.Context, cookie string) (*Identity, error) {
	status, raw, err := c.doWithCookie(ctx, http.MethodGet, "/api/user", cookie, nil)
	if err != nil {
		return nil, err
	}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return nil, ErrNotLoggedIn
	case status != http.StatusOK:
		return nil, &APIError{Status: status, Message: trimBody(raw)}
	}
	id := &Identity{}
	if err := json.Unmarshal(raw, id); err != nil {
		return nil, fmt.Errorf("解析 /api/user 失败: %w", err)
	}
	return id, nil
}

// Permissions reads the effective RBAC permissions of the current user (action -> scopes);
// this is the same endpoint the Grafana frontend uses.
func (c *Client) Permissions(ctx context.Context, cookie string) (map[string][]string, error) {
	status, raw, err := c.doWithCookie(ctx, http.MethodGet, "/api/access-control/user/permissions", cookie, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &APIError{Status: status, Message: trimBody(raw)}
	}
	perms := map[string][]string{}
	if err := json.Unmarshal(raw, &perms); err != nil {
		return nil, fmt.Errorf("解析权限失败: %w", err)
	}
	return perms, nil
}

// CheckAdmin confirms that admin access works (session or Basic) and returns the identity behind it.
func (c *Client) CheckAdmin(ctx context.Context) (*Identity, error) {
	status, raw, err := c.doAdmin(ctx, http.MethodGet, "/api/user", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &APIError{Status: status, Message: trimBody(raw)}
	}
	id := &Identity{}
	if err := json.Unmarshal(raw, id); err != nil {
		return nil, fmt.Errorf("解析 /api/user 失败: %w", err)
	}
	return id, nil
}

// TeamInfo reads a team through the admin API (a fallback for when the team lives in k8s/unified storage
// and cannot be found in sqlite).
func (c *Client) TeamInfo(ctx context.Context, teamUID string) (*Team, error) {
	status, raw, err := c.doAdmin(ctx, http.MethodGet, "/api/teams/"+url.PathEscape(teamUID), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &APIError{Status: status, Message: trimBody(raw)}
	}
	var payload struct {
		ID   int64  `json:"id"`
		UID  string `json:"uid"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("解析团队信息失败: %w", err)
	}
	return &Team{ID: payload.ID, UID: payload.UID, Name: payload.Name}, nil
}

// AddOrgUser ensures that the user is a member of the org; being a member already counts as success.
func (c *Client) AddOrgUser(ctx context.Context, orgID int64, loginOrEmail string) error {
	payload, _ := json.Marshal(map[string]any{"loginOrEmail": loginOrEmail, "role": "Viewer"})
	status, raw, err := c.doAdmin(ctx, http.MethodPost, fmt.Sprintf("/api/orgs/%d/users", orgID), payload)
	if err != nil {
		return err
	}
	if status == http.StatusOK || isAlreadyExists(status, raw) {
		return nil
	}
	return &APIError{Status: status, Message: trimBody(raw)}
}

// AddTeamMember adds the user to the team through the official API and reports whether it was newly added.
func (c *Client) AddTeamMember(ctx context.Context, teamUID string, userID int64) (bool, error) {
	payload, _ := json.Marshal(map[string]any{"userId": userID})
	status, raw, err := c.doAdmin(ctx, http.MethodPost, "/api/teams/"+url.PathEscape(teamUID)+"/members", payload)
	if err != nil {
		return false, err
	}
	if status == http.StatusOK {
		return true, nil
	}
	if isAlreadyExists(status, raw) {
		return false, nil
	}
	return false, &APIError{Status: status, Message: trimBody(raw)}
}

// CreateUser creates a local account through the admin API (equivalent to Grafana invite's
// "sign up with a password") and returns the user ID.
func (c *Client) CreateUser(ctx context.Context, name, email, login, password string) (int64, error) {
	payload, _ := json.Marshal(map[string]string{
		"name": name, "email": email, "login": login, "password": password,
	})
	status, raw, err := c.doAdmin(ctx, http.MethodPost, "/api/admin/users", payload)
	if err != nil {
		return 0, err
	}
	switch status {
	case http.StatusOK:
		var res struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return 0, fmt.Errorf("解析创建用户结果失败: %w", err)
		}
		return res.ID, nil
	case http.StatusPreconditionFailed:
		return 0, ErrUserExists
	default:
		return 0, &APIError{Status: status, Message: trimBody(raw)}
	}
}

// SetUserPassword changes a local user's password through Grafana's official API (requires Server Admin).
func (c *Client) SetUserPassword(ctx context.Context, userID int64, password string) error {
	payload, _ := json.Marshal(map[string]string{"password": password})
	status, raw, err := c.doAdmin(ctx, http.MethodPut, fmt.Sprintf("/api/admin/users/%d/password", userID), payload)
	if err != nil {
		return err
	}
	if status == http.StatusOK {
		return nil
	}
	return &APIError{Status: status, Message: trimBody(raw)}
}

func isAlreadyExists(status int, raw []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusConflict {
		return false
	}
	msg := strings.ToLower(string(raw))
	return strings.Contains(msg, "already") || strings.Contains(msg, "duplicate") || strings.Contains(msg, "exists")
}

func trimBody(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

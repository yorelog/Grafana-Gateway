// Package invites holds the business logic for team invitations: create, list,
// revoke and accept, permission checks, and view assembly.
// The HTTP layer only parses parameters and renders responses; the rules live here.
package invites

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"bfe/grafana-gateway/internal/grafana"
	"bfe/grafana-gateway/internal/store"
)

// ErrorKind maps a business outcome to an HTTP status code.
type ErrorKind int

const (
	KindBadRequest ErrorKind = iota
	KindUnauthorized
	KindForbidden
	KindNotFound
	KindConflict
	KindGone
	KindUpstream
	KindInternal
)

// Error is a business error carrying a code and message that can be returned to the frontend as-is.
type Error struct {
	Kind    ErrorKind
	Code    string
	Message string
	Extra   map[string]any
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

func errf(kind ErrorKind, code, msg string, extra map[string]any) *Error {
	return &Error{Kind: kind, Code: code, Message: msg, Extra: extra}
}

// Service implements the invitation service.
type Service struct {
	store   *store.Store
	gf      *grafana.Client
	orgID   int64
	ttl     time.Duration
	subPath string
	now     func() time.Time
}

func New(st *store.Store, gf *grafana.Client, orgID int64, ttl time.Duration, subPath string) *Service {
	return &Service{store: st, gf: gf, orgID: orgID, ttl: ttl, subPath: subPath, now: time.Now}
}

// ---------- View models ----------

// TeamView is a team summary.
type TeamView struct {
	ID   int64  `json:"id"`
	UID  string `json:"uid"`
	Name string `json:"name"`
}

// InviteView is an invitation as exposed to clients.
type InviteView struct {
	Code           string `json:"code"`
	Email          string `json:"email"`
	TeamName       string `json:"teamName,omitempty"`
	TeamUID        string `json:"teamUid,omitempty"`
	InvitedByLogin string `json:"invitedByLogin,omitempty"`
	ExpiresAt      int64  `json:"expiresAt"`
	Created        int64  `json:"created,omitempty"`
	URL            string `json:"url"`
}

// TeamInvites is the result of listing a team's invitations.
type TeamInvites struct {
	Team      TeamView     `json:"team"`
	Invites   []InviteView `json:"invites"`
	CanInvite bool         `json:"canInvite"`
}

// AcceptResult is the outcome of accepting an invitation.
type AcceptResult struct {
	TeamName string `json:"teamName"`
	TeamUID  string `json:"teamUid"`
	Redirect string `json:"redirect"`
}

// SignupResult is the outcome of the "set a password to join" flow for unregistered emails.
type SignupResult struct {
	Login    string `json:"login"`
	LoginURL string `json:"loginUrl"`
}

// PageData is the render model for the accept-invitation page.
type PageData struct {
	Code         string
	Title        string
	Message      string
	TeamName     string
	Email        string
	Expires      string
	CurrentLogin string
	ShowAccept   bool
	ShowSignup   bool
	LoginURL     string
	TeamURL      string
	AcceptURL    string
	SignupAction string
	Error        string
}

// ---------- Public API ----------

// Me returns the current user plus their pending invitations (used by the banner at the top of the page).
func (s *Service) Me(ctx context.Context, cookie string) (*grafana.Identity, []InviteView, *Error) {
	id, err := s.identity(ctx, cookie)
	if err != nil {
		return nil, nil, err
	}
	list, qerr := s.store.PendingInvitesForEmail(id.Email)
	if qerr != nil {
		return nil, nil, errf(KindInternal, "internal", "查询邀请失败", nil)
	}
	views := make([]InviteView, 0, len(list))
	now := s.now()
	for _, inv := range list {
		if inv.Expired(now) {
			continue
		}
		views = append(views, s.view(inv))
	}
	return id, views, nil
}

// List returns a team's pending invitations.
func (s *Service) List(ctx context.Context, cookie, teamKey, origin string) (*TeamInvites, *Error) {
	id, err := s.identity(ctx, cookie)
	if err != nil {
		return nil, err
	}
	team, terr := s.resolveTeam(ctx, teamKey)
	if terr != nil {
		return nil, terr
	}
	canRead, canWrite, perr := s.permission(ctx, cookie, id, team)
	if perr != nil {
		return nil, perr
	}
	if !canRead && !canWrite {
		return nil, errf(KindForbidden, "forbidden", "没有该团队的成员查看权限", nil)
	}

	list, qerr := s.store.InvitesForTeam(s.orgID, team.ID, store.StatusPending)
	if qerr != nil {
		return nil, errf(KindInternal, "internal", "查询邀请失败", nil)
	}
	now := s.now()
	views := make([]InviteView, 0, len(list))
	for _, inv := range list {
		if inv.Expired(now) {
			continue
		}
		v := s.view(inv)
		v.URL = inviteURL(origin, s.subPath, inv.Code)
		views = append(views, v)
	}
	return &TeamInvites{
		Team:      TeamView{ID: team.ID, UID: team.UID, Name: team.Name},
		Invites:   views,
		CanInvite: canWrite,
	}, nil
}

// Create creates an invitation (idempotent for the same team and email);
// reused reports whether an existing pending invitation was returned instead.
func (s *Service) Create(ctx context.Context, cookie, teamKey, email, origin string) (InviteView, bool, *Error) {
	id, err := s.identity(ctx, cookie)
	if err != nil {
		return InviteView{}, false, err
	}
	team, terr := s.resolveTeam(ctx, teamKey)
	if terr != nil {
		return InviteView{}, false, terr
	}
	_, canWrite, perr := s.permission(ctx, cookie, id, team)
	if perr != nil {
		return InviteView{}, false, perr
	}
	if !canWrite {
		return InviteView{}, false, errf(KindForbidden, "forbidden", "没有邀请成员到该团队的权限", nil)
	}

	email = normalizeEmail(email)
	if !strings.Contains(email, "@") || len(email) > 190 {
		return InviteView{}, false, errf(KindBadRequest, "bad_email", "请填写合法的邮箱地址", nil)
	}

	// Already a team member: no invitation is needed.
	if u, uerr := s.store.UserByEmailOrLogin(email); uerr == nil && u != nil {
		if member, merr := s.store.IsTeamMember(s.orgID, team.ID, u.ID); merr == nil && member {
			return InviteView{}, false, errf(KindConflict, "already_member", "该用户已是团队成员，无需邀请", nil)
		}
	}

	if existing, eerr := s.store.FindPendingInvite(s.orgID, team.ID, email); eerr == nil && existing != nil {
		v := s.view(*existing)
		v.URL = inviteURL(origin, s.subPath, existing.Code)
		return v, true, nil
	}

	code, cerr := newCode()
	if cerr != nil {
		return InviteView{}, false, errf(KindInternal, "internal", "生成邀请码失败", nil)
	}
	inv := &store.Invite{
		OrgID:           s.orgID,
		TeamID:          team.ID,
		TeamUID:         team.UID,
		Email:           email,
		Code:            code,
		InvitedByUserID: id.ID,
		InvitedByLogin:  id.Login,
		ExpiresAt:       s.now().Add(s.ttl).Unix(),
	}
	if err := s.store.CreateInvite(inv); err != nil {
		return InviteView{}, false, errf(KindInternal, "internal", "创建邀请失败", nil)
	}
	v := s.view(*inv)
	v.URL = inviteURL(origin, s.subPath, inv.Code)
	return v, false, nil
}

// Revoke revokes a pending invitation.
func (s *Service) Revoke(ctx context.Context, cookie, code string) *Error {
	id, err := s.identity(ctx, cookie)
	if err != nil {
		return err
	}
	inv, ierr := s.store.InviteByCode(code)
	if ierr != nil {
		return errf(KindNotFound, "invite_not_found", "邀请不存在", nil)
	}
	team, terr := s.resolveTeam(ctx, inv.TeamUID)
	if terr != nil {
		return terr
	}
	_, canWrite, perr := s.permission(ctx, cookie, id, team)
	if perr != nil {
		return perr
	}
	if !canWrite {
		return errf(KindForbidden, "forbidden", "没有撤销该邀请的权限", nil)
	}
	ok, rerr := s.store.RevokeInvite(code)
	if rerr != nil {
		return errf(KindInternal, "internal", "撤销邀请失败", nil)
	}
	if !ok {
		return errf(KindConflict, "invite_not_pending", "邀请已被接受或已撤销", nil)
	}
	return nil
}

// Accept accepts an invitation: validate -> add org membership if missing ->
// write the team member through the official API -> mark the invite accepted.
func (s *Service) Accept(ctx context.Context, cookie, code string) (*AcceptResult, *Error) {
	id, err := s.identity(ctx, cookie)
	if err != nil {
		if err.Kind == KindUnauthorized {
			err.Extra = map[string]any{"loginUrl": s.loginURL(code)}
		}
		return nil, err
	}
	inv, ierr := s.store.InviteByCode(code)
	if ierr != nil {
		return nil, errf(KindNotFound, "invite_not_found", "邀请不存在", nil)
	}
	if e := s.checkInvite(inv); e != nil {
		return nil, e
	}
	if !strings.EqualFold(strings.TrimSpace(inv.Email), strings.TrimSpace(id.Email)) {
		return nil, errf(KindForbidden, "email_mismatch",
			"当前登录账号与邀请邮箱不一致，请使用被邀请的邮箱账号登录后重试",
			map[string]any{"inviteEmail": inv.Email, "currentEmail": id.Email})
	}

	team, terr := s.resolveTeam(ctx, inv.TeamUID)
	if terr != nil {
		return nil, errf(KindNotFound, "team_not_found", "团队不存在或已被删除", nil)
	}

	if inOrg, oerr := s.store.OrgHasUser(s.orgID, id.ID); oerr != nil || !inOrg {
		if aerr := s.gf.AddOrgUser(ctx, s.orgID, id.Login); aerr != nil {
			return nil, errf(KindUpstream, "org_join_failed", "加入组织失败："+aerr.Error(), nil)
		}
	}
	if _, merr := s.gf.AddTeamMember(ctx, team.UID, id.ID); merr != nil {
		return nil, errf(KindUpstream, "team_join_failed", "加入团队失败："+merr.Error(), nil)
	}
	if merr := s.store.MarkAccepted(code, id.ID); merr != nil {
		// The member is already written; a failed status update only affects later
		// duplicate-accept messages, so it does not fail this request.
		return &AcceptResult{TeamName: team.Name, TeamUID: team.UID, Redirect: s.teamPage(team.UID)}, nil
	}
	return &AcceptResult{TeamName: team.Name, TeamUID: team.UID, Redirect: s.teamPage(team.UID)}, nil
}

// Page assembles the state of the accept-invitation page.
func (s *Service) Page(ctx context.Context, cookie, code string) (*PageData, *Error) {
	inv, ierr := s.store.InviteByCode(code)
	if ierr != nil {
		return &PageData{
			Title:   "邀请不存在",
			Message: "链接可能不完整，或邀请已被清理。请向团队管理员重新获取邀请链接。",
		}, nil
	}
	team, terr := s.resolveTeam(ctx, inv.TeamUID)
	if terr != nil {
		// Team is gone: return a terminal message so the page does not show an
		// empty "Join team: " title together with a signup form.
		return &PageData{
			Code:    code,
			Title:   "团队不存在或已被删除",
			Message: "该邀请所属的团队已不存在，请联系管理员重新创建团队并邀请。",
			Email:   inv.Email,
		}, nil
	}
	data := &PageData{
		Code:      code,
		Email:     inv.Email,
		Expires:   time.Unix(inv.ExpiresAt, 0).Local().Format("2006-01-02 15:04"),
		LoginURL:  s.loginURL(code),
		AcceptURL: s.subPath + "/__bfe/invite/" + code + "/accept",
	}
	data.TeamName = team.Name
	data.TeamURL = s.teamPage(team.UID)

	switch {
	case inv.Status == store.StatusRevoked:
		data.Title, data.Message = "邀请已被撤销", "该邀请链接已失效。如需加入团队，请联系团队管理员重新邀请。"
	case inv.Status == store.StatusAccepted:
		data.Title, data.Message = "邀请已被接受", "该邀请已经使用过。若你已加入团队，可直接进入团队页面。"
		data.LoginURL = ""
	case inv.Expired(s.now()):
		data.Title, data.Message = "邀请已过期", "邀请有效期已过（有效期至 "+data.Expires+"）。请联系团队管理员重新邀请。"
		data.LoginURL = ""
	default:
		data.Title = "加入团队：" + data.TeamName
		data.SignupAction = s.subPath + "/__bfe/invite/" + code + "/signup"
		id, err := s.identity(ctx, cookie)
		switch {
		case err != nil && err.Kind == KindUnauthorized:
			if s.InviteeHasAccount(inv.Email) {
				data.Message = "该邀请发送给 " + inv.Email + "。请先用该邮箱对应的 Grafana 账号登录，再回到本页接受邀请。"
			} else {
				// Same as the Grafana invite flow: without an account, set a password first;
				// the account is created and joins the team right away.
				data.Message = "该邀请发送给 " + inv.Email + "，该邮箱还没有 Grafana 账号。设置密码即可创建账号并直接加入团队。"
				data.ShowSignup = true
			}
		case err != nil:
			data.Message = "无法确认你的登录状态，请稍后刷新重试。"
			data.LoginURL = ""
		case !strings.EqualFold(id.Email, inv.Email):
			data.Message = "你当前登录的是 " + id.Email + "，与邀请邮箱 " + inv.Email + " 不一致。请切换到被邀请的账号后重新打开链接。"
			data.LoginURL = ""
		default:
			data.Message = "你将以 " + id.Email + " 的身份加入该团队。"
			data.CurrentLogin = id.Login
			data.ShowAccept = true
			data.LoginURL = ""
		}
	}
	return data, nil
}

// ---------- Internal helpers ----------

func (s *Service) checkInvite(inv *store.Invite) *Error {
	switch inv.Status {
	case store.StatusRevoked:
		return errf(KindGone, "invite_revoked", "邀请已被撤销", nil)
	case store.StatusAccepted:
		return errf(KindConflict, "invite_accepted", "邀请已被接受", nil)
	}
	if inv.Expired(s.now()) {
		return errf(KindGone, "invite_expired", "邀请已过期", nil)
	}
	return nil
}

func (s *Service) identity(ctx context.Context, cookie string) (*grafana.Identity, *Error) {
	id, err := s.gf.Identity(ctx, cookie)
	if err == nil {
		return id, nil
	}
	if errors.Is(err, grafana.ErrNotLoggedIn) {
		return nil, errf(KindUnauthorized, "not_logged_in", "未登录", nil)
	}
	return nil, errf(KindUpstream, "grafana_unavailable", "无法访问 Grafana", nil)
}

// resolveTeam reads sqlite first and falls back to the admin API when the team is
// not found (teams in k8s/unified storage are not present in the team table).
func (s *Service) resolveTeam(ctx context.Context, key string) (*store.Team, *Error) {
	team, err := s.store.Team(s.orgID, key)
	if err == nil {
		return team, nil
	}
	// The team may live in Grafana's unified store instead of the legacy sqlite
	// `team` table (13.x writes it there), so "not found in sqlite" must still
	// fall back to the admin API before reporting the team as missing.
	if s.gf.HasAdminCredentials() {
		if apiTeam, apiErr := s.gf.TeamInfo(ctx, key); apiErr == nil {
			return &store.Team{ID: apiTeam.ID, UID: apiTeam.UID, Name: apiTeam.Name}, nil
		}
	}
	return nil, errf(KindNotFound, "team_not_found", "团队不存在", nil)
}

// permission queries Grafana's own RBAC permission endpoints, matching the
// permissions the UI uses for the member management button.
func (s *Service) permission(ctx context.Context, cookie string, id *grafana.Identity, team *store.Team) (canRead, canWrite bool, e *Error) {
	if id.IsGrafanaAdmin {
		return true, true, nil
	}
	perms, err := s.gf.Permissions(ctx, cookie)
	if err != nil {
		return false, false, errf(KindForbidden, "permission_check_failed", "无法确认权限，请联系管理员", nil)
	}
	canRead = hasScope(perms["teams.permissions:read"], team) ||
		hasScope(perms["teams.permissions:write"], team) ||
		hasScope(perms["teams:read"], team)
	canWrite = hasScope(perms["teams.permissions:write"], team)
	return canRead, canWrite, nil
}

func hasScope(scopes []string, team *store.Team) bool {
	for _, sc := range scopes {
		switch sc {
		case "*", "teams:*", "teams:id:*":
			return true
		}
		if team == nil {
			continue
		}
		if sc == fmt.Sprintf("teams:id:%d", team.ID) || sc == "teams:uid:"+team.UID {
			return true
		}
	}
	return false
}

func (s *Service) view(inv store.Invite) InviteView {
	v := InviteView{
		Code:           inv.Code,
		Email:          inv.Email,
		TeamUID:        inv.TeamUID,
		InvitedByLogin: inv.InvitedByLogin,
		ExpiresAt:      inv.ExpiresAt,
		Created:        inv.Created,
	}
	if t, err := s.store.Team(s.orgID, inv.TeamUID); err == nil {
		v.TeamName = t.Name
	}
	return v
}

func (s *Service) teamPage(teamUID string) string {
	return s.subPath + "/org/teams/edit/" + url.PathEscape(teamUID) + "/members"
}

func (s *Service) loginURL(code string) string {
	redirect := s.subPath + "/__bfe/invite/" + code
	return s.subPath + "/login?redirectTo=" + url.QueryEscape(redirect)
}

func inviteURL(origin, subPath, code string) string {
	return origin + subPath + "/__bfe/invite/" + code
}

func normalizeEmail(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

func newCode() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// MinPasswordLength is the minimum password length for self-service signup
// (kept in sync with the setup package).
const MinPasswordLength = 8

// InviteeHasAccount reports whether the invited email already has a Grafana account.
func (s *Service) InviteeHasAccount(email string) bool {
	u, err := s.store.UserByEmailOrLogin(email)
	return err == nil && u != nil
}

// Signup lets the invitee set a password while accepting: create account ->
// add to org -> add team member -> mark the invitation accepted.
// This matches Grafana's invite signup experience, but goes through the official
// API end to end and is bound to the invite code.
func (s *Service) Signup(ctx context.Context, code, name, password, confirm string) (*SignupResult, *Error) {
	inv, ierr := s.store.InviteByCode(code)
	if ierr != nil {
		return nil, errf(KindNotFound, "invite_not_found", "邀请不存在", nil)
	}
	if e := s.checkInvite(inv); e != nil {
		return nil, e
	}
	if s.InviteeHasAccount(inv.Email) {
		return nil, errf(KindConflict, "account_exists", "该邮箱已有 Grafana 账号，请登录后接受邀请", nil)
	}

	password = strings.TrimSpace(password)
	if len(password) < MinPasswordLength {
		return nil, errf(KindBadRequest, "password_too_short", fmt.Sprintf("密码至少 %d 位", MinPasswordLength), nil)
	}
	if password != confirm {
		return nil, errf(KindBadRequest, "password_mismatch", "两次输入的密码不一致", nil)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = inv.Email[:strings.IndexByte(inv.Email+"@", '@')]
	}

	team, terr := s.resolveTeam(ctx, inv.TeamUID)
	if terr != nil {
		return nil, errf(KindNotFound, "team_not_found", "团队不存在或已被删除", nil)
	}

	login := loginFromEmail(inv.Email)
	userID, cerr := s.gf.CreateUser(ctx, name, inv.Email, login, password)
	if cerr != nil {
		if errors.Is(cerr, grafana.ErrUserExists) {
			return nil, errf(KindConflict, "account_exists", "该邮箱已有 Grafana 账号，请登录后接受邀请", nil)
		}
		return nil, errf(KindUpstream, "signup_failed", "创建账号失败："+cerr.Error(), nil)
	}

	if err := s.gf.AddOrgUser(ctx, s.orgID, login); err != nil {
		return nil, errf(KindUpstream, "org_join_failed", "加入组织失败："+err.Error(), nil)
	}
	if _, err := s.gf.AddTeamMember(ctx, team.UID, userID); err != nil {
		return nil, errf(KindUpstream, "team_join_failed", "加入团队失败："+err.Error(), nil)
	}
	_ = s.store.MarkAccepted(code, userID)

	return &SignupResult{Login: login, LoginURL: s.loginTo(s.teamPage(team.UID))}, nil
}

func loginFromEmail(email string) string {
	local := email
	if i := strings.IndexByte(local, '@'); i > 0 {
		local = local[:i]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(local) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		}
	}
	login := strings.Trim(b.String(), "._-")
	if login == "" {
		login = "member"
	}
	if len(login) > 30 {
		login = login[:30]
	}
	return login
}

func (s *Service) loginTo(redirect string) string {
	return s.subPath + "/login?redirectTo=" + url.QueryEscape(redirect)
}

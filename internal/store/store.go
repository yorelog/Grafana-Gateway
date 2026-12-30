// Package store owns grafana.db:
//   - the gateway-owned tables bfe_team_invite (invite records) and bfe_gateway_config
//     (gateway state / new admin password)
//   - read-only queries against Grafana's own tables (team / team_member / user / org_user)
//
// Grafana's own tables are never written from here: member changes always go through the official HTTP API.
//
// Because this package shares the same sqlite file with Grafana, it deliberately does two things to avoid
// interfering with Grafana:
//  1. it does not change journal_mode on open (that is left to Grafana's GF_DATABASE_WAL);
//     it only sets busy_timeout;
//  2. write operations such as DDL are deferred until the tables are actually first used (the database
//     is left untouched while Grafana runs its migrations) and are retried on failure.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Invite statuses.
const (
	StatusPending  = 0
	StatusAccepted = 1
	StatusRevoked  = 2
)

var (
	ErrInviteNotFound = errors.New("邀请不存在")
	ErrTeamNotFound   = errors.New("团队不存在")
)

// Invite is an invite record.
type Invite struct {
	ID               int64
	OrgID            int64
	TeamID           int64
	TeamUID          string
	Email            string
	Code             string
	Status           int
	InvitedByUserID  int64
	InvitedByLogin   string
	AcceptedByUserID int64
	AcceptedAt       int64
	ExpiresAt        int64
	Created          int64
	Updated          int64
}

// Expired reports whether the invite has expired (only meaningful for pending invites).
func (i Invite) Expired(now time.Time) bool {
	return i.Status == StatusPending && i.ExpiresAt > 0 && now.Unix() > i.ExpiresAt
}

// Team is a Grafana team (read-only).
type Team struct {
	ID   int64
	UID  string
	Name string
}

// User is a Grafana user (read-only).
type User struct {
	ID    int64
	Login string
	Email string
}

// Store is the access layer for grafana.db.
type Store struct {
	db *sql.DB

	mu          sync.Mutex
	schemaReady bool
}

// schema holds idempotent DDL statements; every table name uses the bfe_ prefix so that it never interferes
// with Grafana's own migration history.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS bfe_team_invite (
		id                  INTEGER PRIMARY KEY AUTOINCREMENT,
		org_id              INTEGER NOT NULL,
		team_id             INTEGER NOT NULL,
		team_uid            TEXT    NOT NULL DEFAULT '',
		email               TEXT    NOT NULL DEFAULT '',
		code                TEXT    NOT NULL UNIQUE,
		status              INTEGER NOT NULL DEFAULT 0,
		invited_by_user_id  INTEGER NOT NULL DEFAULT 0,
		invited_by_login    TEXT    NOT NULL DEFAULT '',
		accepted_by_user_id INTEGER NOT NULL DEFAULT 0,
		accepted_at         INTEGER NOT NULL DEFAULT 0,
		expires_at          INTEGER NOT NULL DEFAULT 0,
		created             INTEGER NOT NULL DEFAULT 0,
		updated             INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS bfe_team_invite_team_idx ON bfe_team_invite (org_id, team_id, status)`,
	`CREATE INDEX IF NOT EXISTS bfe_team_invite_email_idx ON bfe_team_invite (email, status)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS bfe_team_invite_code_idx ON bfe_team_invite (code)`,
	`CREATE TABLE IF NOT EXISTS bfe_gateway_config (
		key     TEXT PRIMARY KEY,
		value   TEXT NOT NULL DEFAULT '',
		updated INTEGER NOT NULL DEFAULT 0
	)`,
}

// Open only opens the connection and sets busy_timeout; it performs no DDL at all:
// sql.Open is lazy, so no lock contention is introduced while Grafana runs its migrations.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(15000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Gateway writes are very low-frequency; a single connection keeps the lock footprint minimal.
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(time.Minute)
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// ensure creates the tables on first use; failures are retried with backoff
// (SQLITE_BUSY is possible while Grafana is migrating).
func (s *Store) ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.schemaReady {
		return nil
	}

	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if err := s.execSchema(); err == nil {
			s.schemaReady = true
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(time.Duration(100*(attempt+1)) * time.Millisecond)
	}
	return fmt.Errorf("初始化网关表失败: %w", lastErr)
}

func (s *Store) execSchema() error {
	for _, stmt := range schema {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// ---------- gateway-owned config ----------

// Config reads bfe_gateway_config (ok is false when the key does not exist).
func (s *Store) Config(key string) (string, bool, error) {
	if err := s.ensure(); err != nil {
		return "", false, err
	}
	var value string
	err := s.db.QueryRow(`SELECT value FROM bfe_gateway_config WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SetConfig upserts into bfe_gateway_config.
func (s *Store) SetConfig(key, value string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO bfe_gateway_config (key, value, updated) VALUES (?,?,?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated = excluded.updated`,
		key, value, time.Now().Unix())
	return err
}

// ---------- invite CRUD ----------

func (s *Store) CreateInvite(inv *Invite) error {
	if err := s.ensure(); err != nil {
		return err
	}
	now := time.Now().Unix()
	inv.Created, inv.Updated = now, now
	if inv.Status == 0 {
		inv.Status = StatusPending
	}
	res, err := s.db.Exec(`INSERT INTO bfe_team_invite
		(org_id, team_id, team_uid, email, code, status, invited_by_user_id, invited_by_login, expires_at, created, updated)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		inv.OrgID, inv.TeamID, inv.TeamUID, inv.Email, inv.Code, inv.Status,
		inv.InvitedByUserID, inv.InvitedByLogin, inv.ExpiresAt, inv.Created, inv.Updated)
	if err != nil {
		return err
	}
	inv.ID, _ = res.LastInsertId()
	return nil
}

const inviteColumns = `id, org_id, team_id, team_uid, email, code, status, invited_by_user_id,
	invited_by_login, accepted_by_user_id, accepted_at, expires_at, created, updated`

type scanner interface{ Scan(...any) error }

func scanInvite(row scanner) (*Invite, error) {
	var inv Invite
	err := row.Scan(&inv.ID, &inv.OrgID, &inv.TeamID, &inv.TeamUID, &inv.Email, &inv.Code, &inv.Status,
		&inv.InvitedByUserID, &inv.InvitedByLogin, &inv.AcceptedByUserID, &inv.AcceptedAt,
		&inv.ExpiresAt, &inv.Created, &inv.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInviteNotFound
	}
	if err != nil {
		return nil, err
	}
	return &inv, nil
}

// InviteByCode looks up an invite by its code.
func (s *Store) InviteByCode(code string) (*Invite, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	return scanInvite(s.db.QueryRow(`SELECT `+inviteColumns+` FROM bfe_team_invite WHERE code = ?`, code))
}

// InvitesForTeam returns the invites of a team in the given status (newest first).
func (s *Store) InvitesForTeam(orgID, teamID int64, status int) ([]Invite, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+inviteColumns+` FROM bfe_team_invite
		WHERE org_id = ? AND team_id = ? AND status = ? ORDER BY id DESC LIMIT 200`, orgID, teamID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectInvites(rows)
}

// PendingInvitesForEmail returns the pending invites for an email address (used by the top banner).
func (s *Store) PendingInvitesForEmail(email string) ([]Invite, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+inviteColumns+` FROM bfe_team_invite
		WHERE status = ? AND lower(email) = lower(?) ORDER BY id DESC LIMIT 50`, StatusPending, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectInvites(rows)
}

// FindPendingInvite returns the pending invite for the same email within the same team
// (used to make creation idempotent).
func (s *Store) FindPendingInvite(orgID, teamID int64, email string) (*Invite, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	inv, err := scanInvite(s.db.QueryRow(`SELECT `+inviteColumns+` FROM bfe_team_invite
		WHERE org_id = ? AND team_id = ? AND status = ? AND lower(email) = lower(?) ORDER BY id DESC LIMIT 1`,
		orgID, teamID, StatusPending, email))
	if errors.Is(err, ErrInviteNotFound) {
		return nil, nil
	}
	return inv, err
}

func collectInvites(rows *sql.Rows) ([]Invite, error) {
	out := make([]Invite, 0, 8)
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *inv)
	}
	return out, rows.Err()
}

// RevokeInvite revokes a pending invite and reports whether a row was updated.
func (s *Store) RevokeInvite(code string) (bool, error) {
	if err := s.ensure(); err != nil {
		return false, err
	}
	res, err := s.db.Exec(`UPDATE bfe_team_invite SET status = ?, updated = ? WHERE code = ? AND status = ?`,
		StatusRevoked, time.Now().Unix(), code, StatusPending)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkAccepted marks the invite as accepted.
func (s *Store) MarkAccepted(code string, userID int64) error {
	if err := s.ensure(); err != nil {
		return err
	}
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE bfe_team_invite SET status = ?, accepted_by_user_id = ?, accepted_at = ?, updated = ?
		WHERE code = ? AND status = ?`, StatusAccepted, userID, now, now, code, StatusPending)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("邀请状态已变化，无法标记为已接受")
	}
	return nil
}

// ---------- read-only queries against Grafana tables ----------

// Team looks up a team by uid (or numeric id); it falls back to the id lookup when the uid column is
// missing, etc.
func (s *Store) Team(orgID int64, key string) (*Team, error) {
	t := Team{}
	err := s.db.QueryRow(`SELECT id, uid, name FROM team WHERE org_id = ? AND uid = ?`, orgID, key).
		Scan(&t.ID, &t.UID, &t.Name)
	if err == nil {
		return &t, nil
	}
	if !errors.Is(err, sql.ErrNoRows) && !strings.Contains(strings.ToLower(err.Error()), "no such column") {
		return nil, err
	}

	id, convErr := strconv.ParseInt(key, 10, 64)
	if convErr != nil {
		return nil, ErrTeamNotFound
	}
	if scanErr := s.db.QueryRow(`SELECT id, uid, name FROM team WHERE org_id = ? AND id = ?`, orgID, id).
		Scan(&t.ID, &t.UID, &t.Name); scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, ErrTeamNotFound
		}
		return nil, scanErr
	}
	return &t, nil
}

// UserByEmailOrLogin looks up a Grafana user by email or login name (returns nil, nil when not found).
func (s *Store) UserByEmailOrLogin(v string) (*User, error) {
	u := User{}
	err := s.db.QueryRow(`SELECT id, login, email FROM user WHERE lower(email) = lower(?) OR login = ? LIMIT 1`, v, v).
		Scan(&u.ID, &u.Login, &u.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// IsTeamMember reports whether the user is already a member of the team.
func (s *Store) IsTeamMember(orgID, teamID, userID int64) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM team_member WHERE org_id = ? AND team_id = ? AND user_id = ? LIMIT 1`,
		orgID, teamID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// OrgHasUser reports whether the user is already a member of the org.
func (s *Store) OrgHasUser(orgID, userID int64) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM org_user WHERE org_id = ? AND user_id = ? LIMIT 1`, orgID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

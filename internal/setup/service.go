// Package setup implements the first-run bootstrap flow that changes the
// initial Grafana admin password.
//
// State and results are stored in the bfe_gateway_config table of grafana.db:
//   - admin_password_initialized=1: the bootstrap flow has been completed
//   - admin_password=<new password>: used by the gateway for subsequent admin
//     API calls (for example adding team members)
//   - admin_prompt_dismissed=1: the user chose "set up later"
//
// The password is changed through Grafana's official endpoint
// PUT /api/admin/users/:id/password. The current credentials are validated
// first, the new password is validated once more afterwards, and only then is
// it persisted, so an unusable password is never written to the database.
package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"bfe/grafana-gateway/internal/grafana"
	"bfe/grafana-gateway/internal/store"
)

const (
	KeyInitialized = "admin_password_initialized"
	KeyPassword    = "admin_password"
	KeyDismissed   = "admin_prompt_dismissed"

	// MinPasswordLength is stricter than Grafana's default minimum of 4: a
	// length of 8 is safer.
	MinPasswordLength = 8
)

var (
	ErrPasswordTooShort = fmt.Errorf("密码至少 %d 位", MinPasswordLength)
	ErrPasswordMismatch = errors.New("两次输入的密码不一致")
)

// Service is the bootstrap flow.
type Service struct {
	store *store.Store
	gf    *grafana.Client
	admin string
}

func New(st *store.Store, gf *grafana.Client, adminLogin string) *Service {
	if adminLogin == "" {
		adminLogin = "admin"
	}
	return &Service{store: st, gf: gf, admin: adminLogin}
}

func (s *Service) AdminUser() string { return s.admin }

func (s *Service) Initialized() bool {
	v, ok, err := s.store.Config(KeyInitialized)
	return err == nil && ok && v == "1"
}

func (s *Service) Dismissed() bool {
	v, ok, err := s.store.Config(KeyDismissed)
	return err == nil && ok && v == "1"
}

// Needed reports whether the setup is required (neither completed nor skipped).
func (s *Service) Needed() bool { return !s.Initialized() && !s.Dismissed() }

// Dismiss records that the user chose to set the password later.
func (s *Service) Dismiss() error { return s.store.SetConfig(KeyDismissed, "1") }

// SetPassword changes the admin password and persists it. Grafana must already
// be ready and the current credentials valid when this is called.
func (s *Service) SetPassword(ctx context.Context, newPassword, confirm string) error {
	newPassword = strings.TrimSpace(newPassword)
	if len(newPassword) < MinPasswordLength {
		return ErrPasswordTooShort
	}
	if newPassword != confirm {
		return ErrPasswordMismatch
	}

	id, err := s.gf.CheckAdmin(ctx)
	if err != nil {
		return fmt.Errorf("当前管理员凭据无效（请检查 GF_SECURITY_ADMIN_USER/PASSWORD）：%w", err)
	}
	if err := s.gf.SetUserPassword(ctx, id.ID, newPassword); err != nil {
		return fmt.Errorf("调用 Grafana 改密接口失败：%w", err)
	}
	if err := s.gf.VerifyLogin(ctx, s.admin, newPassword); err != nil {
		return fmt.Errorf("新密码校验失败（密码可能未生效）：%w", err)
	}

	// Swap the in-memory credentials first so that subsequent team-member writes
	// use the new password immediately; persist afterwards.
	s.gf.SetAdminPassword(newPassword)
	if err := s.store.SetConfig(KeyPassword, newPassword); err != nil {
		return fmt.Errorf("保存新密码失败：%w", err)
	}
	if err := s.store.SetConfig(KeyInitialized, "1"); err != nil {
		return fmt.Errorf("保存引导状态失败：%w", err)
	}
	return nil
}

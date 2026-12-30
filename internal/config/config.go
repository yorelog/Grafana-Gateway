// Package config loads and validates the gateway configuration from the
// environment.
//
// Variables are grouped by ownership:
//   - BFE_GATEWAY_* configures the gateway itself (listen address, upstream,
//     child process supervision, sub path).
//   - BFE_INVITE_* configures the team invite feature (database, organization,
//     link lifetime, public URL, admin credentials).
//
// Backwards compatibility: when BFE_INVITE_ADMIN_USER / BFE_INVITE_ADMIN_PASSWORD
// are absent the loader falls back to GF_SECURITY_ADMIN_USER / PASSWORD and
// finally to Grafana's first-start default (admin/admin).
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every runtime parameter of the gateway.
type Config struct {
	// ---- gateway ----
	Listen   string // BFE_GATEWAY_LISTEN, default ":3333"
	Upstream string // BFE_GATEWAY_UPSTREAM, default "http://127.0.0.1:3000"
	SubPath  string // BFE_GATEWAY_GF_SUB_PATH, set when Grafana uses serve_from_sub_path (e.g. "/grafana")

	// StartGrafana makes the gateway the parent (PID 1) of a Grafana child
	// process, i.e. the single-container deployment mode.
	StartGrafana bool
	// GrafanaCommand is the command used to start Grafana ("/run.sh" by default).
	GrafanaCommand []string
	// GrafanaReadyTimeout bounds how long we wait for Grafana readiness.
	GrafanaReadyTimeout time.Duration

	// ---- invites ----
	DBPath        string // BFE_INVITE_DB, default "/var/lib/grafana/grafana.db"
	OrgID         int64  // BFE_INVITE_ORG_ID, default 1
	PublicBaseURL string // BFE_INVITE_PUBLIC_URL, derived from the request when empty
	// AdminUser / AdminPassword are the Grafana server admin credentials used
	// for management API calls. They default to Grafana's first-start
	// admin/admin so a fresh deployment works without extra configuration.
	AdminUser     string
	AdminPassword string
	// AdminAuth selects how management API calls authenticate:
	// "auto" (default, session first with Basic fallback), "session" or "basic".
	AdminAuth string
	// PasswordSetup enables the optional first-start password setup flow
	// (BFE_INVITE_PASSWORD_SETUP). Off by default: the gateway never takes over
	// Grafana's admin password.
	PasswordSetup bool
	InviteTTL     time.Duration // BFE_INVITE_TTL, default 168h
}

// Load reads the environment, applies defaults and validates the result.
func Load() (*Config, error) {
	cfg := &Config{
		Listen:       env("BFE_GATEWAY_LISTEN", ":3333"),
		Upstream:     strings.TrimRight(env("BFE_GATEWAY_UPSTREAM", "http://127.0.0.1:3000"), "/"),
		SubPath:      NormalizeSubPath(env("BFE_GATEWAY_GF_SUB_PATH", "")),
		StartGrafana: boolEnv("BFE_GATEWAY_START_GRAFANA", false),

		GrafanaCommand: strings.Fields(env("BFE_GATEWAY_GRAFANA_CMD", "/run.sh")),

		DBPath:        env("BFE_INVITE_DB", "/var/lib/grafana/grafana.db"),
		OrgID:         1,
		PublicBaseURL: strings.TrimRight(env("BFE_INVITE_PUBLIC_URL", ""), "/"),
		AdminUser:     env("BFE_INVITE_ADMIN_USER", defaultString(os.Getenv("GF_SECURITY_ADMIN_USER"), "admin")),
		AdminPassword: env("BFE_INVITE_ADMIN_PASSWORD", defaultString(os.Getenv("GF_SECURITY_ADMIN_PASSWORD"), "admin")),
		AdminAuth:     env("BFE_GATEWAY_ADMIN_AUTH", "auto"),
		PasswordSetup: boolEnv("BFE_INVITE_PASSWORD_SETUP", false),
		InviteTTL:     168 * time.Hour,
	}

	var err error
	if cfg.GrafanaReadyTimeout, err = durationEnv("BFE_GATEWAY_GRAFANA_READY_TIMEOUT", 120*time.Second); err != nil {
		return nil, err
	}
	if cfg.InviteTTL, err = durationEnv("BFE_INVITE_TTL", 168*time.Hour); err != nil {
		return nil, err
	}
	if v := env("BFE_INVITE_ORG_ID", ""); v != "" {
		n, convErr := strconv.ParseInt(v, 10, 64)
		if convErr != nil || n <= 0 {
			return nil, fmt.Errorf("BFE_INVITE_ORG_ID 非法: %q", v)
		}
		cfg.OrgID = n
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks cross-field constraints and normalizes enumerations.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return fmt.Errorf("BFE_GATEWAY_LISTEN 不能为空")
	}
	if strings.TrimSpace(c.DBPath) == "" {
		return fmt.Errorf("BFE_INVITE_DB 不能为空")
	}

	u, err := url.Parse(c.Upstream)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("BFE_GATEWAY_UPSTREAM 非法: %q", c.Upstream)
	}
	if c.StartGrafana && len(c.GrafanaCommand) == 0 {
		return fmt.Errorf("BFE_GATEWAY_GRAFANA_CMD 为空")
	}
	if c.InviteTTL <= 0 {
		return fmt.Errorf("BFE_INVITE_TTL 必须大于 0")
	}
	if c.OrgID <= 0 {
		return fmt.Errorf("BFE_INVITE_ORG_ID 必须大于 0")
	}

	switch strings.ToLower(strings.TrimSpace(c.AdminAuth)) {
	case "auto", "session", "basic":
		c.AdminAuth = strings.ToLower(strings.TrimSpace(c.AdminAuth))
	default:
		return fmt.Errorf("BFE_GATEWAY_ADMIN_AUTH 非法: %q（可选 auto/session/basic）", c.AdminAuth)
	}

	c.SubPath = NormalizeSubPath(c.SubPath)
	return nil
}

// NormalizeSubPath returns either "" or a leading-slash path without a trailing
// slash, matching Grafana's serve_from_sub_path semantics.
func NormalizeSubPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimRight(p, "/")
}

// PublicBase returns the prefix used for invite links: the explicitly
// configured value when set, otherwise the request scheme and host.
func (c *Config) PublicBase(scheme, host string) string {
	if c.PublicBaseURL != "" {
		return c.PublicBaseURL
	}
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + host
}

func defaultString(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func boolEnv(key string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func durationEnv(key string, def time.Duration) (time.Duration, error) {
	v := env(key, "")
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s 非法: %q", key, v)
	}
	return d, nil
}

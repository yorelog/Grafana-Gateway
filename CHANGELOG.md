# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `ROADMAP.md` tracking the single feature (team invites): invite mechanics, the
  accept flow and the two delivery modes, plus an explicit out-of-scope list.
- GitHub issue templates (`feature_request`, `bug_report`) and a README section
  "What you can request", scoped to team invites only.
- `AGENTS.md` describing the stable HTTP surface, invariants and rules for AI
  agents and automation.
- README sections "Who it is for" and "For agents"; the README now states one
  feature (team invites) and two delivery mechanisms instead of calling the
  project a general team layer.

### Changed

- Renamed the injected asset and its wiring to match what it actually does:
  `assets/inject.js` → `assets/team-invites.js`, route
  `/__bfe/invite/static/team-invites.js`, marker `data-bfe-team-invites`,
  `shouldInject`/`injectScriptTag` → `shouldInjectTeamInvites`/`injectTeamInvitesTag`.
  The tag now carries `data-bfe-api-base`, so the script no longer infers the API
  prefix from its own filename.
- README.md is now English by default; the Chinese version moved to
  `README.zh-CN.md`.
- Project restructured for open-source release: `internal/app` owns wiring and
  lifecycle, `internal/buildinfo` carries link-time metadata, config gains
  `Validate()`, consumer-side interfaces decouple `invites`/`gateway` from
  concrete clients.
- All Go package, type and function comments are now English.
- Added `Makefile`, `golangci-lint` config, GitHub Actions CI, `CONTRIBUTING.md`,
  `LICENSE` (MIT), `.editorconfig` and `.gitignore`.

### Fixed

- Team resolution falls back to the Grafana admin API when the team is stored in
  Grafana's unified store instead of the legacy sqlite `team` table, so invites
  work for teams created after upgrading to Grafana 13.

### Removed

- The gateway no longer reads `bfe_gateway_config.admin_password`; admin
  credentials come from the environment only. First-start password setup is
  opt-in via `BFE_INVITE_PASSWORD_SETUP=true`.

## [0.2.0] - 2026-12-30

### Added

- Injected invite entry inside Grafana's own **Add member** dialog: when the
  typed user does not exist, the native *Save* button is replaced by
  *Invite user*, which creates an invite link and shows it in the dialog.
- Invite link acceptance with self-service signup: create the account through
  the official API, add the org membership, then the team membership.

### Fixed

- Admin API calls authenticate through `POST /login` session cookies (Grafana
  13.x only accepts a JSON body; form encoding returns `400 form-auth.invalid`),
  falling back to Basic auth. Defaults to `admin/admin` when no credentials are
  configured.
- Typed user is no longer cleared when the user picker loses focus.
- Invite button is a real primary button and reacts to clicks (the previous
  button inherited Grafana's disabled styling and lost its click handler on
  re-render).
- Readiness gate returns a 503 start page instead of surfacing
  `connection refused` during Grafana's first migration.
- Supervisor ignores `SIGPIPE` and downgrades log write failures, so the
  container no longer exits with code 141.

## [0.1.0] - 2026-12-24

### Added

- Initial gateway: reverse proxy on `:3333`, HTML injection for `/org/teams/**`,
  team invite API backed by a `bfe_team_invite` table, and optional Grafana
  supervision (`BFE_GATEWAY_START_GRAFANA=true`).
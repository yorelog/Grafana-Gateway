# AGENTS.md

Orientation for AI agents that work on this repository or call a running
grafana-gateway instance.

## What this project is

grafana-gateway adds **team invites** to Grafana OSS without forking Grafana. It
is a single Go binary that sits in front of Grafana: it proxies everything else
verbatim, injects one script into `/org/teams/**` pages so the native *Add
member* dialog can offer *Invite user*, and writes memberships through Grafana's
official HTTP APIs.

Scope discipline: the gateway has **one feature, team invites**. The reverse proxy
and the optional supervision are delivery mechanisms, not additional features. It
does not reimplement other Grafana features and does not patch Grafana source.

## Stable surface (call this, not internals)

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/__bfe/invite/api/status` | GET | Gateway status + build info; always 200 |
| `/__bfe/invite/api/me` | GET | Current user and their pending invites |
| `/__bfe/invite/api/teams/{uid}/invites` | GET | Pending invites for a team |
| `/__bfe/invite/api/teams/{uid}/invites` | POST | Create invite, body `{"email":"..."}`, idempotent per team+email |
| `/__bfe/invite/api/invites/{code}/revoke` | POST | Revoke an invite |
| `/__bfe/invite/api/invites/{code}/accept` | POST | Accept as the signed-in user (email must match) |
| `/__bfe/invite/{code}` | GET | Accept page (sign-in link or password form) |
| `/__bfe/invite/{code}/signup` | POST | Create account, join org, join team, redirect to sign-in |

Invariants:

- Team membership is always written through Grafana's APIs (`POST
  /api/teams/{uid}/members`, `POST /api/orgs/{id}/users`, `POST /api/admin/users`).
  RBAC and caches stay Grafana's responsibility.
- Creating an invite for the same (team, email) reuses the pending one.
- Accepting requires the signed-in user's email to match the invite.
- Invites have a TTL (`BFE_INVITE_TTL`, default 168h) and an accepted/revoked state.
- No SMTP: invites are links, not emails.

## Configuration that matters

`BFE_GATEWAY_LISTEN`, `BFE_GATEWAY_UPSTREAM`, `BFE_GATEWAY_START_GRAFANA`,
`BFE_INVITE_DB`, `BFE_INVITE_ORG_ID`, `BFE_INVITE_TTL`, `BFE_INVITE_ADMIN_USER`,
`BFE_INVITE_ADMIN_PASSWORD`, `BFE_GATEWAY_ADMIN_AUTH`, `BFE_INVITE_PASSWORD_SETUP`.
See `README.md` for defaults and semantics.

Admin calls use `POST /login` session cookies (Grafana 13.x takes a JSON body),
with Basic auth as a fallback. Credentials come from the environment only; the
gateway never stores an admin password in the database.

## Repository conventions

- Go: `make` (fmt + vet + test + build), `make test -race`, comments in English.
- Packages: `cmd → internal/app → gateway → invites → {store, grafana}`;
  `store`/`grafana` never import HTTP code; dependencies are injected.
- Docs: `README.md` is English by default, `README.zh-CN.md` is Chinese; keep both
  in sync when behaviour changes.
- Images: `docker build .` uses the official `grafana/grafana` base; CI publishes
  `ghcr.io/<owner>/<repo>` (see `.github/workflows/docker.yml`).

## Rules

- Do not patch Grafana or add a fork; extend through the gateway and official APIs.
- Do not commit `grafana.db`, `.env` files or credentials.
- Keep the injected script's anchor logic label-based and re-synced, so a Grafana
  UI change degrades to the native flow instead of breaking the page.
- Run `make` (or at least `go vet ./... && go test ./...`) before proposing changes.

## Not supported (be explicit with users)

- Sending invitation emails (no SMTP dependency by design).
- Grafana features outside teams/invites.
- PostgreSQL backend (only the Grafana sqlite database is verified).
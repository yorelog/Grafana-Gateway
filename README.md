# grafana-gateway

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![CI](.github/workflows/ci.yml)](.github/workflows/ci.yml)

Adds **team features** to Grafana OSS. Without modify to Grafana.

**The feature**

- **Team invites** – when an admin types a user that does not exist in Grafana's
  *Add member* dialog, *Save* becomes **Invite user** and creates an invite
  link. Accepting the link (signing up if needed) adds the user to the team.
  Invites can be revoked and expire.

**How it is delivered**

- **Reverse proxy plus a team-page script** – everything the gateway does not
  handle is proxied verbatim to Grafana (API, static assets, WebSocket/SSE,
  cookies, uploads); only `/org/teams/**` pages get the team-invites script that
  adds the entry to the native dialog.
- **Optional Grafana supervision** – in single-container mode the gateway is
  PID 1: it starts `/run.sh`, probes readiness, forwards Grafana logs, stops the
  child gracefully and propagates its exit code.

Grafana itself is never modified, so upgrading Grafana is just an image tag.

## Who it is for

- **Platform and SRE teams** running one Grafana OSS for several product teams,
  where members are still added by hand.
- **Grafana admins** who want invitations without enabling SMTP or exposing the
  admin API to the network.
- **Team leads** whose people should join by themselves instead of queueing for
  an admin.
- **AI agents and automation**: a stable HTTP surface, a machine-readable status
  endpoint with build info, and `AGENTS.md` spelling out the invariants and
  boundaries.

## Scope

Grafana OSS has teams as an entity but little around them: members are added one
by one through **Add member**, with no invite links, no self-service joining and
no visibility into pending invitations.

This project adds **one feature to Grafana OSS: team invites**. That is all it
does. A team admin types a colleague who has no account yet, *Save* becomes
*Invite user*, and the generated link — accepted with a password set when needed —
puts that person in the team. Writes go through Grafana's official HTTP APIs, so
nothing in Grafana is forked.

- The feature: team invites (invite links, self-service signup for unknown emails,
  accept-to-join, revoke and expiry).
- Not the feature: the reverse proxy and the optional Grafana supervision. They are
  how the binary is delivered and stay generic; anything the gateway does not handle
  is proxied verbatim to Grafana.

## Features

| | |
| --- | --- |
| Zero fork | Membership writes go through official HTTP APIs, so RBAC and caches are handled by Grafana. |
| No SMTP required | Invites are links; users without an account can set a password while accepting. |
| Forward compatible | The injected script anchors on the form name and control labels and re-syncs on re-render; if Grafana changes the dialog the gateway falls back to the native flow. |
| Single binary | Pure Go (no cgo), static build, shipped inside the Grafana image. |
| Database safe | Own tables only (`bfe_` prefix), created lazily, `busy_timeout` set, `journal_mode` untouched. |

## Architecture

```
                    ┌────────────────────────────────────────────┐
   :3333  ───────▶  │ cmd/grafana-gateway → internal/app          │
                    │   config → store → grafana → invites        │
                    │   gateway (router, middleware, proxy)       │
                    │   supervisor (optional child process)       │
                    └────────────────────────────────────────────┘
                                    │
                        ┌───────────┴───────────┐
                        │  /__bfe/invite/**     │ handled here
                        │  /org/teams/** (HTML) │ proxied + injected
                        │  everything else      │ proxied verbatim
                        └───────────┬───────────┘
                                    ▼
                            Grafana :3000
```

| Package | Responsibility |
| --- | --- |
| `cmd/grafana-gateway` | Entry point: flags, signal handling, exit code |
| `internal/app` | Dependency wiring, HTTP server, lifecycle |
| `internal/config` | Environment parsing and validation |
| `internal/gateway` | Routing, readiness middleware, reverse proxy, team-invites script injection, templates |
| `internal/invites` | Invite rules: create, list, revoke, accept, authorization, view models |
| `internal/store` | sqlite: own invite table + read-only Grafana lookups |
| `internal/grafana` | Grafana HTTP client (identity, permissions, org/team membership, users) |
| `internal/setup` | Optional first-start admin password setup (off by default) |
| `internal/supervisor` | Child supervision, readiness probe, log forwarding |
| `internal/buildinfo` | Version/commit/date injected at link time |

Dependencies point inwards only: `cmd → app → gateway → invites → {store, grafana}`.
`store` and `grafana` never import HTTP code; dependencies are injected through
constructors, so tests use fakes and never need a running Grafana.

## Quick start

`grafana-gateway/Dockerfile` builds the gateway from source and packs it into
the **official Grafana image** (`grafana/grafana:13.4.1`). The `Docker` workflow
(`.github/workflows/docker.yml`) builds it on every push and publishes to GHCR:

```bash
# 1) build the image (the gateway is compiled in a builder stage)
docker build -t grafana-gateway:latest .

# 2) run (gateway is PID 1, Grafana runs as a child process)
docker run -d --name grafana-gateway -p 3333:3333 \
  -e GF_SECURITY_ADMIN_PASSWORD=change-me \
  -v grafana-data:/var/lib/grafana grafana-gateway:latest
```

Open `http://localhost:3333`. Grafana listens on `127.0.0.1:3000` inside the
container and is not published directly.

Published images: `ghcr.io/<owner>/<repo>:<tag>` (branch, semver tag or sha). The
`Dockerfile` one level up is kept for deployments that need the in-house base
image plus the preinstalled MySQL datasource plugin.

| Topology | How | Notes |
| --- | --- | --- |
| Single container (default) | Start the image as-is (`BFE_GATEWAY_START_GRAFANA=true`) | Gateway supervises Grafana and proxies `127.0.0.1:3000` |
| Split deployment | `--entrypoint /usr/local/bin/grafana-gateway` with `BFE_GATEWAY_START_GRAFANA=false` and `BFE_GATEWAY_UPSTREAM=http://grafana:3000` | Independent restarts; share the `grafana.db` volume |

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `BFE_GATEWAY_LISTEN` | `:3333` | Listen address |
| `BFE_GATEWAY_UPSTREAM` | `http://127.0.0.1:3000` | Grafana base URL |
| `BFE_GATEWAY_GF_SUB_PATH` | empty | Set when Grafana uses `serve_from_sub_path` |
| `BFE_GATEWAY_START_GRAFANA` | `false` (`true` in the image) | Supervise a Grafana child process |
| `BFE_GATEWAY_GRAFANA_CMD` | `/run.sh` | Command used to start Grafana |
| `BFE_GATEWAY_GRAFANA_READY_TIMEOUT` | `120s` | Readiness wait before answering 502 |
| `BFE_GATEWAY_GRAFANA_LOG_PREFIX` | empty | Prefix added to every Grafana log line |
| `BFE_GATEWAY_ADMIN_AUTH` | `auto` | Admin API auth: `auto` (session, Basic fallback), `session`, `basic` |
| `BFE_INVITE_DB` | `/var/lib/grafana/grafana.db` | sqlite path |
| `BFE_INVITE_ORG_ID` | `1` | Target organization |
| `BFE_INVITE_TTL` | `168h` | Invite lifetime |
| `BFE_INVITE_PUBLIC_URL` | empty | Base URL for invite links |
| `BFE_INVITE_ADMIN_USER` / `BFE_INVITE_ADMIN_PASSWORD` | `GF_SECURITY_ADMIN_*`, then `admin/admin` | Credentials for admin API calls |
| `BFE_INVITE_PASSWORD_SETUP` | `false` | Enable first-start password setup |

## HTTP API

| Endpoint | Purpose |
| --- | --- |
| `GET /__bfe/invite/api/status` | Gateway status (always 200), process state and build info |
| `GET /__bfe/invite/api/me` | Current user plus pending invites |
| `GET /__bfe/invite/api/teams/{uid}/invites` | Pending invites for a team |
| `POST /__bfe/invite/api/teams/{uid}/invites` | Create an invite (`{"email": "..."}`), idempotent |
| `POST /__bfe/invite/api/invites/{code}/revoke` | Revoke an invite |
| `POST /__bfe/invite/api/invites/{code}/accept` | Accept as the signed-in user (email must match) |
| `GET /__bfe/invite/{code}` | Accept page: sign-in link or password form |
| `POST /__bfe/invite/{code}/signup` | Create the account, join org and team, redirect to sign-in |
| `GET`, `POST /__bfe/invite/setup` | Optional first-start password setup |

Everything else is proxied to Grafana unchanged.

## What you can request

The gateway has **one feature: team invites**. Requests are welcome as long as they
make that flow better:

- **Invite mechanics**: bulk invites, reminders before expiry, invite audit trail,
  preset team role on accept, inviting into several teams in one step.
- **Accept flow**: signup for unknown emails, clearer errors when a team or invite
  is gone, accept-page copy.
- **Injection and compatibility**: keeping the *Invite user* entry working across
  Grafana releases, languages and themes.
- **Delivery**: reverse proxy versus supervised Grafana, single container versus
  split deployment.

Out of scope by design, not by omission: any other team capability (bulk member
removal, member export, team templates, team notifications, schedulers), Grafana
forks or custom frontend builds, dashboard/alerting/data-source features, and
sending invite emails (no SMTP).

How to propose: open a
[feature request](.github/ISSUE_TEMPLATE/feature_request.md) naming the invite
workflow you cannot do today, or check [ROADMAP.md](ROADMAP.md).

## For agents

`AGENTS.md` describes the stable surface, invariants and rules for automation.
Useful entry points: `GET /__bfe/invite/api/status` (health plus build metadata),
`GET|POST /__bfe/invite/api/teams/{uid}/invites`, and
`POST /__bfe/invite/{code}/signup`. Membership writes always go through Grafana's
official APIs, so RBAC and caches stay Grafana's responsibility.

## How invites work

1. An admin opens the team **Members** tab and clicks **Add member**.
2. Typing an unknown user replaces *Save* with *Invite user*; clicking it stores a
   row in `bfe_team_invite` and returns a link.
3. The invitee opens the link: with an account they sign in and accept;
   otherwise they set a password and the gateway creates the account via
   `POST /api/admin/users`, adds the org membership, then the team membership.
4. The invite is marked accepted and the user lands back on the team page.

## Development

```bash
make            # fmt + vet + test + build
make test       # go test -race ./...
make lint       # golangci-lint (optional)
make build      # static linux/amd64 binary in dist/
make docker     # bundled Grafana image
```

Tests run against an `httptest` fake Grafana and a temporary sqlite database; no
running Grafana is required.

## Compatibility notes

- Grafana 13.x: `POST /login` only accepts a JSON body (`{"user","password"}`);
  form encoding returns `400 form-auth.invalid`. The gateway logs in with JSON
  and falls back to Basic auth.
- The injected script only reads the team UID from the URL; it anchors on
  `form[name="addPermission"]` and the user picker labels.
- Changing the admin password inside Grafana requires updating
  `BFE_INVITE_ADMIN_PASSWORD` (or `GF_SECURITY_ADMIN_PASSWORD`); the gateway no
  longer caches passwords in the database.
- Own tables: `bfe_team_invite`, `bfe_gateway_config`. PostgreSQL backend is not
  verified.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| Stuck on the start page | Normal during the first migration (~1 minute); watch for `logger=migrator` |
| No *Invite user* button | Port 3333, path `/org/teams/edit/...`, a non-existent user; `team-invites.js` returns 200 |
| `403` creating an invite | The account needs `teams.permissions:write` |
| `team_join_failed` on accept | Admin credentials missing or stale |
| Missing Grafana logs | Split mode does not supervise Grafana; check the Grafana container |

## License

[MIT](LICENSE)

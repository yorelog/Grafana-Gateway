# Roadmap

grafana-gateway adds exactly **one feature** to Grafana OSS: **team invites**. A
team admin types a colleague who has no account yet, *Save* becomes *Invite user*,
and the generated link — accepted with a password set when needed — puts that
person in the team.

Two mechanisms deliver it, and they are implementation, not features: a reverse
proxy plus a script injected only into `/org/teams/**`, or the gateway supervising
Grafana in one container. Every item below is about the invite flow itself.

Status legend: `shipped` (already in this repo), `considering` (agreed direction,
not scheduled), `idea` (open for discussion — open an issue if you need it).

## Invite flow

| Item | Status | Notes |
| --- | --- | --- |
| Invite link with accept-to-join | shipped | `POST /__bfe/invite/api/teams/{uid}/invites` |
| *Invite user* inside the native *Add member* dialog | shipped | Injected script; native *Save* kept when the user exists |
| Self-service signup for unknown emails | shipped | Sets a password, creates the account, joins org + team |
| Revoke and expiry (TTL) | shipped | `BFE_INVITE_TTL`, default 168h |
| Idempotent create per team + email | shipped | Reuses the pending invite |
| Stable HTTP API with build info | shipped | `GET /__bfe/invite/api/status` |
| Bulk invites (paste or CSV of addresses) | considering | One link per address, same table |
| Reminders before expiry | considering | Surfaced in the gateway; no email |
| Invite audit trail (who invited whom, when) | considering | Inviter and timestamps are already stored |
| Preset team role on accept | idea | Today the Grafana team default |
| Invite into several teams in one step | idea | |
| Per-team invite list page | idea | Today through the HTTP API only |

## Delivery, compatibility and docs

| Item | Status | Notes |
| --- | --- | --- |
| Reverse proxy with `/org/teams/**` injection | shipped | Everything else is proxied verbatim |
| Gateway supervises Grafana (single container) | shipped | PID 1: start, readiness, log passthrough, graceful stop |
| Fallback to the native add-member flow | shipped | Anchor logic is label-based and re-synced |
| Documented Grafana version matrix | idea | Tested on 13.4.1 today |

## Out of scope — by design, not by omission

- Any other team capability: bulk member removal, member export, team templates,
  team ownership, team notifications, schedulers. This is a one-feature gateway.
- Forking Grafana, custom Grafana frontend builds, or replacing its permission
  model.
- Grafana features unrelated to teams (dashboards, alerting, data sources).
- Sending invitation emails (the project deliberately has no SMTP dependency).

Missing an invite workflow, or hit a case where the entry point does not appear?
Open a [feature request](.github/ISSUE_TEMPLATE/feature_request.md) or a
[bug report](.github/ISSUE_TEMPLATE/bug_report.md).
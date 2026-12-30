---
name: Feature request
about: Propose an improvement to the team-invite flow
title: "feat: "
labels: enhancement
---

## What invite workflow can you not do today?

<!-- Describe the team-invite scenario, not the implementation. -->

## Proposed behaviour

<!-- What should happen, from a team admin's or invitee's point of view? -->

## Where it fits

The gateway has one feature — team invites. Pick the part this request touches:

- [ ] Invite mechanics (bulk, reminders, audit trail, role preset, several teams)
- [ ] Accept flow (signup for unknown emails, errors, accept page copy)
- [ ] Injection on `/org/teams/**` (Grafana versions, languages, themes)
- [ ] Delivery mode (reverse proxy / supervised Grafana, container topology)
- [ ] Documentation / deployment

## Environment

- Grafana version:
- Deployment (single container / split):
- Authentication (local / LDAP / OAuth):

## Scope check

This project adds team invites to Grafana OSS and nothing else. Requests for other
team capabilities (member management, notifications, schedulers), Grafana forks,
custom frontend builds, permission-model changes, or sending invite emails are out
of scope — see `ROADMAP.md`.
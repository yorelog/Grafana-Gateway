# Contributing

Thanks for taking the time to contribute. This document describes how the
project is built, tested and reviewed.

## Requirements

- Go 1.27+ (see `go.mod`)
- Linux for the container image build; macOS/Windows work for development
- Optional: `golangci-lint` for `make lint`

## Getting started

```bash
git clone <repo>
cd grafana-gateway
make            # fmt + vet + test + build
make test       # unit tests with -race
make build      # static linux binary in dist/
```

Run the gateway against a Grafana you already have:

```bash
BFE_GATEWAY_UPSTREAM=http://127.0.0.1:3000 make run
```

## Project layout

```
cmd/grafana-gateway      process entry point (assembly, signals, exit codes)
internal/app             application wiring and lifecycle
internal/config          environment parsing and validation
internal/gateway         HTTP layer: routing, middleware, reverse proxy, templates
internal/invites         invite domain rules (create/list/revoke/accept)
internal/store           sqlite persistence (own tables + read-only Grafana queries)
internal/grafana         Grafana HTTP API client
internal/setup           optional first-start password setup
internal/supervisor      Grafana child process supervision
internal/buildinfo       link-time build metadata
```

Dependencies point inwards only: `cmd → app → gateway → invites → {store, grafana}`.
`store` and `grafana` never import HTTP code.

## Code style

- `gofmt` is mandatory; CI fails on unformatted files.
- `go vet ./...` must be clean. `make lint` (golangci-lint) is advisory.
- All comments and identifiers are English; user-facing strings stay in the
  language the feature targets.
- Errors: return `%w`-wrapped errors, define sentinel errors (`var ErrX = errors.New(...)`)
  for conditions callers must branch on, and never log-and-return the same error.
- Interfaces are defined by the consumer package (small, one or two methods),
  not by the implementation.
- Keep `internal/` packages free of globals: constructors take their
  dependencies explicitly.

## Tests

- Table-driven tests live next to the code they test (`*_test.go`).
- The gateway is tested against an `httptest` fake Grafana plus a temporary
  sqlite database, so tests never need a running Grafana.
- New behaviour needs a test that fails before the change and passes after.

## Scope and feature requests

The gateway does one thing: **team invites on Grafana OSS**. Requests are welcome
when they make that flow better — invite mechanics, the accept page, the injected
entry point, or the two delivery modes (reverse proxy, supervised Grafana).

Out of scope by design: any other team capability (bulk member removal, member
export, team templates, notifications, schedulers), Grafana forks or custom
frontend builds.

- Open a [feature request](.github/ISSUE_TEMPLATE/feature_request.md) naming the
  invite workflow you cannot do today.
- Check [ROADMAP.md](ROADMAP.md): `considering` items are agreed directions,
  `idea` items need a use case.

## Commit messages

We use [Conventional Commits](https://www.conventionalcommits.org/):

```
feat(gateway): surface invite link when user does not exist
fix(grafana): send JSON body to /login
docs(readme): document password setup switch
```

Keep the subject under 72 characters, use the imperative mood, and describe the
user-visible effect rather than the implementation.

## Pull requests

- One logical change per PR.
- `make` and `go test -race ./...` pass locally.
- Update `CHANGELOG.md` under `## [Unreleased]`.
- Mention manual verification (screenshots, curl transcripts) for UI or proxy
  changes.

## Security

Please report security issues privately to the maintainers instead of opening a
public issue. The gateway stores invites in the Grafana sqlite database; never
commit a real `grafana.db`, credentials or `.env` files.
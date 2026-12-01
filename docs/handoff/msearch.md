# msearch — Milestone A board

Approved scope: start with Phase 0 for `https://truongca.com/` and `https://www.dieuca.net/`, then build the Milestone A demo offline. No live crawl, schedules, storage publication, or deployment. Manual review of public policy/contact pages is not a crawl; no real source content may become a fixture until reuse is confirmed. The user approved the synthetic-only demo after the manual review. Both real sources remain disabled, and the real-source Milestone A criteria and live-crawl gate remain open. Use `msearch` as a provisional module path. Real crawler contact not supplied yet.

| Task | State | Worker | Files | Depends on | Next step / done check |
|---|---|---|---|---|---|
| T0 Source review | done | T0-review (retired) | `docs/sources.md`, `docs/decisions.md` | Source and policy evidence | Review committed in `a8e3ed2`. Neither candidate is cleared; real-source gate remains blocked. |
| T1 Go foundation | done | T1-foundation (retired) | `go.mod`, `go.sum`, `.gitignore`, `Makefile`, `.github/workflows/test.yml`, `config/sources.example.json`, `internal/config/` | T0, synthetic-only path approved | Committed `206afd3`; offline fmt, vet, tests, race, build, tidy and uncached FTS5 smoke passed. |
| T2 State | done | T2-state (retired) | `internal/state/`, `migrations/state/` | T1 | Committed `a24426a`; transactional migrations, FK enforcement, persistence and unsupported-schema tests passed. |
| T3 Fixture adapter | done | T3-fixtures (retired) | `internal/sources/`, `testdata/sources/`, `cmd/hymncrawl/`, `go.mod`, `go.sum` | T2; starts after T4 (module pins) | Committed `53dae0a`; 14 invented fixtures, idempotent import, parser-drift preservation and no HTTP client dependency. |
| T4 Normalization | done | T4-normalize (retired) | `internal/normalize/`, `go.mod`, `go.sum` | T1 | Committed `53c483f`; `normalize.Text`, `normalize.Version` and uncached Unicode tests passed. |
| T5 Index and search | done | T5-index (retired) | `internal/index/`, `internal/search/`, `cmd/hymnindex/`, `internal/state/` (read-only opener) | T2–T4 | Committed `30a7f34`; 38 fixture relevance checks, immutable reader, integrity and no-replace builder tests passed. |
| T6 HTML demo | done | T6-web (retired) | `cmd/hymnserve/`, `internal/web/`, `Makefile`, `README.md` | T5 | Committed `03c6c5f`; fresh committed tree passed full offline checks and fixture-to-loopback demo. |

## Conductor handoff

The approved synthetic-only Milestone A demo is complete. Phase 0 manual policy review used seven public requests and did not crawl or collect any fixtures. All implementation tasks are committed and workers retired. From a fresh copy of the committed tree, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build` and `go mod tidy -diff` passed. The loopback smoke verified 14 fixture records, both `duc me` and `Đức Mẹ` returning `Mảnh Trăng Dành Đức Mẹ`, malformed input returning 400, missing-index liveness and 503 readiness/search, and clean shutdown. See `README.md` to reproduce.

Real-source Phase 0 and the source-specific part of Milestone A remain unmet. No crawler access, real fixture import, live trial, scheduling, or deployment was implemented or enabled. Next: obtain documented permission and authorized fixtures for one source, confirm attribution and a monitored crawler contact/removal process, and validate its adapter offline before starting the Milestone B fetcher and live-trial gates.

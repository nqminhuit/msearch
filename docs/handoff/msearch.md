# msearch — milestone board

## Milestone A (offline synthetic demo)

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

## Milestone B (offline safety work only)

User approved a metadata-only target. Keep all source traffic in loopback tests; neither real site is cleared, no real source adapter or live crawler CLI mode, no schedules or deployment. Finish B1–B5 and leave the future real-source trial gate open.

| Task | State | Worker | Files | Depends on | Next step / done check |
|---|---|---|---|---|---|
| B1 Metadata-only indexing | done | B1-metadata (retired) | `internal/config/`, `internal/sources/`, `cmd/hymncrawl/` (mode wiring), `internal/state/`, `internal/index/`, `migrations/state/` | — | `f79bba2`; offline checks and SQL smoke verify FTS title hits, no lyrics/opening/assets retained. |
| B2 Robots policy | done | B2-robots (retired) | `internal/robots/` | — | `9718b55`; pure fixture tests cover groups, precedence, escapes, conservative status and bounded parser work. |
| B3 Durable budgets and revisits | done | B3-state (retired) | `internal/state/`, `migrations/state/` | B1 | `5c32246`; atomic host budget admission, reopen and concurrency, due/outcome and atomic extraction tests passed. |
| B4 Bounded HTTP | done | B4-fetch (retired) | `internal/crawl/`, `internal/state/` (monotonic spacing extension) | B2, B3 | `6285fc5`; mock/loopback tests for robots/hop budgets, safe dial, gzip and cancellation; durable completion-based pacing verified. |
| B5 Integrated loopback trial | done | B5-loopback (retired) | `internal/crawl/`, `README.md` | B1–B4 | `a3a8cdc`; `TestLoopbackCrawlResumes` verifies 304, parser drift, and 429 with restart and resume. Fresh tree checks passed. |

## Milestone B continuation — Trường Ca

The project owner selected Trường Ca (`https://truongca.com/`) and approved the revised plan. The one approved GET for its public `robots.txt` was used; no further outbound requests are approved. A diagnostic hymn-page trial that keeps no content does not depend on fixture clearance or the offline adapter, but requires scoped URLs, policy review, a monitored contact, and separate approval. Metadata reuse and fixture retention still need documented clearance. The public CLI remains fixture-only.

| Task | State | Worker | Files | Depends on | Next step / done check |
|---|---|---|---|---|---|
| B6a Public policy check | done | B6a-rules (retired) | `docs/sources.md` | User-supplied copy reviewed | `d3723ba` records the supplied rules separately from the uninspected HTTP 200 response. No additional requests; live rules remain unverified. |
| B6b Diagnostic trial proposal | blocked | — | `docs/handoff/msearch.md` | Exact public hymn URLs and a monitored project contact | Review the proposed URLs against the supplied rules and project limits. Propose a 3–5-request cap that includes one fresh robots check. No redirects, retries, saved bodies, extracted metadata, or index writes. Stop on blocks and rate limits. Do not execute the trial without separate approval. |
| B7 Offline adapter | blocked | — | `internal/sources/`, `testdata/sources/`; fixture files only if repo storage is permitted | Approved local fixtures and documented metadata-use scope | Verify extraction, state/index exclusion of opening lines, lyrics and assets, and preservation of good records on parser failure. Run the full offline checks. |

## Conductor handoff

The approved synthetic-only Milestone A demo is complete. Phase 0 manual policy review used seven public requests and did not crawl or collect any fixtures. All implementation tasks are committed and workers retired. From a fresh copy of the committed tree, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build` and `go mod tidy -diff` passed. The loopback smoke verified 14 fixture records, both `duc me` and `Đức Mẹ` returning `Mảnh Trăng Dành Đức Mẹ`, malformed input returning 400, missing-index liveness and 503 readiness/search, and clean shutdown. See `README.md` to reproduce.

The approved offline part of Milestone B is also complete. All tasks are committed and workers retired. On a fresh copy of `a3a8cdc`, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build`, `go mod tidy -diff`, and uncached `TestLoopbackCrawlResumes` passed. A fresh metadata-only index served `duc me`; SQL checks found no stored/indexed opening lines, lyrics, or asset links. The crawl package is not linked into `hymncrawl`. See `README.md` for commands.

Real-source Phase 0, the source-specific part of Milestone A, and the authorized live Milestone B trial remain unmet. Neither candidate was contacted during B1–B5. No real adapter, live CLI wiring, discovery, scheduling, automation, or deployment. The single approved Trường Ca robots GET and the later, unverified user-supplied copy are documented separately in `docs/sources.md` (`2c02269`, `d3723ba`). Full offline checks (format, vet, unit/race, build, module tidy, and uncached loopback smoke) passed on review. B6b needs exact public hymn URLs and a monitored contact; B7 needs fixture and metadata-use clearance. Do not make outbound requests without new approval. If a diagnostic trial is approved, test the parsing and cleanup on synthetic input first, then verify fresh robots rules within the cap before any hymn-page GET.

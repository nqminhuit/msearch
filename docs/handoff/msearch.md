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
| B6b Diagnostic trial proposal | done | B6b-runbook (retired) | `docs/handoff/msearch.md` | Four candidate URLs and a project email supplied privately | Runbook reviewed offline. Building and testing the one-shot guard and executing the proposed trial are pending approval; no additional requests were made. |
| B7 Offline adapter | blocked | — | `internal/sources/`, `testdata/sources/`; fixture files only if repo storage is permitted | Approved local fixtures and documented metadata-use scope | Verify extraction, state/index exclusion of opening lines, lyrics and assets, and preservation of good records on parser failure. Run the full offline checks. |

### B6b candidate URLs (supplied by the user; not fetched)

- `https://truongca.com/nhac/19542-tu-chon-luyen-hinh`
- `https://truongca.com/nhac/37639-kia-ai`
- `https://truongca.com/nhac/10194-dep-thay`
- `https://truongca.com/nhac/38977-tam-tinh-dang-tien`

### B6b proposed diagnostic trial runbook — not approved to execute

1. **Approval and offline gate.** No requests until separate trial approval and operator review of the policy notes and exact scope. Before any live request, build and prove a separate, one-shot guard offline (runner not part of B6b); do not assume the general fetcher provides no content redirects, a five-attempt cap, or a memory-only robots cache. Use synthetic policies and a loopback server with no live dependencies to verify the exact sequence and cap (including failures), identity/rule matching, policy freshness, pacing, destination checks, fail-closed stops, and cleanup on success and abort. The project CLI stays fixture-only; no GitHub or deployment.
2. **Identity and scope.** Use `MSearchDiagnostic (contact: mailto:<runtime-contact>)` for every request; match robots with the leading bare product token `MSearchDiagnostic`, not a named bot. Supply the privately provided monitored email only at runtime after approval. Trường Ca will see it in the User-Agent; never store it in the repo or test cases or expose it in output, logs, or on GitHub. Attempt one GET to `https://truongca.com/robots.txt`, then at most one GET to each of the four exact URLs above in listed order. Charge every attempt before dispatch, including a failure before a response; hard ceiling five. No redirects, automatic resends or retries, query changes, prefix-wide `/nhac/` allowance, discovery or queueing, assets, sitemaps, authentication, or requests to other hosts.
3. **Policy and pacing.** Require a fresh, complete HTTP 200 `text/plain` robots response from this run (no conditional request, cached fallback, partial body, or stale policy). Strictly parse it for the same identity and all four exact targets, using robots group and path precedence. Stop if parsing, identity, an applicable delay, or permission is uncertain, or if any target is denied. The operator reviews the live rules, permissions, and scope before the first hymn GET. Keep rules in memory only; expire them no later than five minutes after receipt or sooner if response freshness requires it. Stop if freshness is uncertain or expires before a remaining request; no second robots check. From each response's full completion (including robots), wait at least `max(10 seconds, applicable crawl delay)` plus jitter bounded to 0–2 seconds before the next attempt.
4. **Transport and stop rules.** HTTPS only, with verified hostname and certificate, no proxy, and a validated public destination pinned to the dial (not a private, local, or reserved address). Bound headers and total time (15 seconds per attempt, including connection and body); cap robots at 512 KiB and hymn HTML at 2 MiB, rejecting unexpected encodings. Stop on the first block, error, or unexpected response: any 3xx, 401, 403, 429, 503 or other non-200, DNS/TLS/transport error, timeout, partial or oversized body, invalid type (expect `text/html` for hymn pages), or suspected challenge, even on 200. Do not wait out a block (including `Retry-After`) or retry.
5. **Cleanup and result.** Keep bodies and policy only in bounded memory for validation; do not extract hymn metadata. Release buffers and in-memory state on completion or abort. No body, extracted metadata, crawler state, or index writes. Retain only a sanitized status/class/count/timing summary, without headers, contact, or body text.

## Conductor handoff

The approved synthetic-only Milestone A demo is complete. Phase 0 manual policy review used seven public requests and did not crawl or collect any fixtures. All implementation tasks are committed and workers retired. From a fresh copy of the committed tree, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build` and `go mod tidy -diff` passed. The loopback smoke verified 14 fixture records, both `duc me` and `Đức Mẹ` returning `Mảnh Trăng Dành Đức Mẹ`, malformed input returning 400, missing-index liveness and 503 readiness/search, and clean shutdown. See `README.md` to reproduce.

The approved offline part of Milestone B is also complete. All tasks are committed and workers retired. On a fresh copy of `a3a8cdc`, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build`, `go mod tidy -diff`, and uncached `TestLoopbackCrawlResumes` passed. A fresh metadata-only index served `duc me`; SQL checks found no stored/indexed opening lines, lyrics, or asset links. The crawl package is not linked into `hymncrawl`. See `README.md` for commands.

Real-source Phase 0, the source-specific part of Milestone A, and the authorized live Milestone B trial remain unmet. Neither candidate was contacted during B1–B5. No real adapter, live CLI wiring, discovery, scheduling, automation, or deployment. The single approved Trường Ca robots GET and the later, unverified user-supplied copy are documented separately in `docs/sources.md` (`2c02269`, `d3723ba`). Full offline checks (format, vet, unit/race, build, module tidy, and uncached loopback smoke) passed on review. B6b's proposal is complete and awaits a user decision; B7 needs fixture and metadata-use clearance. The full offline checks passed on review of the proposal. No GitHub use or outbound requests. If the diagnostic trial is approved, implement and test its guard offline first, then verify fresh robots rules within the cap before any hymn-page GET.

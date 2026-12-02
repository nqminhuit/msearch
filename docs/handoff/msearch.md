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

The project owner selected Trường Ca (`https://truongca.com/`) and approved the revised plan. The earlier one-request robots check is complete. The project owner separately approved one conditional diagnostic trial, which was attempted and stopped at the robots freshness check. The project owner then approved one retry under the same rules, which stopped at the same check. Both crawler-trial approvals are spent. The owner separately approved a one-off HTML response check of the first candidate URL, outside the crawler. That check is complete and no additional requests are authorized. The crawler contact was supplied privately and is not recorded here. Metadata reuse and fixture retention still need documented clearance. The public CLI remains fixture-only.

| Task | State | Worker | Files | Depends on | Next step / done check |
|---|---|---|---|---|---|
| B6a Public policy check | done | B6a-rules (retired) | `docs/sources.md` | User-supplied copy reviewed | `d3723ba` records the supplied rules separately from the uninspected HTTP 200 response. No additional requests; live rules remain unverified. |
| B6b Diagnostic trial proposal | done | B6b-runbook (retired) | `docs/handoff/msearch.md` | Four candidate URLs and a project email supplied privately | Runbook reviewed offline and approved for one conditional execution; no additional requests were made. |
| B7 Offline adapter | blocked | — | `internal/sources/`, `testdata/sources/`; fixture files only if repo storage is permitted | Approved local fixtures and documented metadata-use scope | Verify extraction, state/index exclusion of opening lines, lyrics and assets, and preservation of good records on parser failure. Run the full offline checks. |
| B8a Offline diagnostic runner | done | B8a-guard (retired) | `internal/crawl/diagnostic*.go` | User-approved B6b runbook | `a626175`; synthetic and pinned TLS loopback checks passed for scope, attempt accounting, policy, pacing, privacy, cleanup, and stop behavior. No outbound requests. |
| B8b One diagnostic trial | done | conductor (operator) | `docs/handoff/msearch.md` (sanitized results only) | B8a accepted and exact scope reviewed | One GET to `robots.txt`: HTTP 200, 187 ms total. Stopped at `policy-freshness`; zero hymn-page requests, no redirects or retries, no retained bodies or extracted metadata. |
| B8c Separately approved retry | done | conductor (operator) | `docs/handoff/msearch.md` (sanitized results only) | New user approval, unchanged runbook and exact scope | One GET to `robots.txt`: HTTP 200, 256 ms total. Stopped at `policy-freshness`; zero hymn-page requests, no redirects or resends, no retained bodies or extracted metadata. |
| B8d Offline freshness diagnostics | done | B8d-freshness (retired) | `internal/crawl/diagnostic*.go` | B8c and user approval for the offline follow-up | `02c8074`; fixed reason codes verified offline, no acceptance changes and no outbound requests. |
| B9 Single public hymn-page check | done | conductor (operator); B9-page retired without making requests | `docs/handoff/msearch.md` (status only) | User approval of exact one-off scope | First candidate only: one direct GET, HTTP 200, server reported HTML, 226 ms. No robots request, redirects, retries, saved body, or index writes. |

### B6b candidate hymn URLs (only the first was checked, in B9)

- `https://truongca.com/nhac/19542-tu-chon-luyen-hinh`
- `https://truongca.com/nhac/37639-kia-ai`
- `https://truongca.com/nhac/10194-dep-thay`
- `https://truongca.com/nhac/38977-tam-tinh-dang-tien`

### B6b diagnostic trial runbook — both approvals used; do not rerun

1. **Approval and offline gate.** No requests until separate trial approval and operator review of the policy notes and exact scope. Before any live request, build and prove a separate, one-shot guard offline (runner not part of B6b); do not assume the general fetcher provides no content redirects, a five-attempt cap, or a memory-only robots cache. Use synthetic policies and a loopback server with no live dependencies to verify the exact sequence and cap (including failures), identity/rule matching, policy freshness, pacing, destination checks, fail-closed stops, and cleanup on success and abort. The project CLI stays fixture-only; no GitHub or deployment.
2. **Identity and scope.** Use `MSearchDiagnostic (contact: mailto:<runtime-contact>)` for every request; match robots with the leading bare product token `MSearchDiagnostic`, not a named bot. Supply the privately provided monitored email only at runtime after approval. Trường Ca will see it in the User-Agent; never store it in the repo or test cases or expose it in output, logs, or on GitHub. Attempt one GET to `https://truongca.com/robots.txt`, then at most one GET to each of the four exact URLs above in listed order. Charge every attempt before dispatch, including a failure before a response; hard ceiling five. No redirects, automatic resends or retries, query changes, prefix-wide `/nhac/` allowance, discovery or queueing, assets, sitemaps, authentication, or requests to other hosts.
3. **Policy and pacing.** Require a fresh, complete HTTP 200 `text/plain` robots response from this run (no conditional request, cached fallback, partial body, or stale policy). Strictly parse it for the same identity and all four exact targets, using robots group and path precedence. Stop if parsing, identity, an applicable delay, or permission is uncertain, or if any target is denied. The operator reviews the live rules, permissions, and scope before the first hymn GET. Keep rules in memory only; expire them no later than five minutes after receipt or sooner if response freshness requires it. Stop if freshness is uncertain or expires before a remaining request; no second robots check. From each response's full completion (including robots), wait at least `max(10 seconds, applicable crawl delay)` plus jitter bounded to 0–2 seconds before the next attempt.
4. **Transport and stop rules.** HTTPS only, with verified hostname and certificate, no proxy, and a validated public destination pinned to the dial (not a private, local, or reserved address). Bound headers and total time (15 seconds per attempt, including connection and body); cap robots at 512 KiB and hymn HTML at 2 MiB, rejecting unexpected encodings. Stop on the first block, error, or unexpected response: any 3xx, 401, 403, 429, 503 or other non-200, DNS/TLS/transport error, timeout, partial or oversized body, invalid type (expect `text/html` for hymn pages), or suspected challenge, even on 200. Do not wait out a block (including `Retry-After`) or retry.
5. **Cleanup and result.** Keep bodies and policy only in bounded memory for validation; do not extract hymn metadata. Release buffers and in-memory state on completion or abort. No body, extracted metadata, crawler state, or index writes. Retain only a sanitized status/class/count/timing summary, without headers, contact, or body text.

## Conductor handoff

The approved synthetic-only Milestone A demo is complete. Phase 0 manual policy review used seven public requests and did not crawl or collect any fixtures. All implementation tasks are committed and workers retired. From a fresh copy of the committed tree, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build` and `go mod tidy -diff` passed. The loopback smoke verified 14 fixture records, both `duc me` and `Đức Mẹ` returning `Mảnh Trăng Dành Đức Mẹ`, malformed input returning 400, missing-index liveness and 503 readiness/search, and clean shutdown. See `README.md` to reproduce.

The approved offline part of Milestone B is also complete. All tasks are committed and workers retired. On a fresh copy of `a3a8cdc`, `GOPROXY=off GOTOOLCHAIN=local make fmt-check vet test test-race build`, `go mod tidy -diff`, and uncached `TestLoopbackCrawlResumes` passed. A fresh metadata-only index served `duc me`; SQL checks found no stored/indexed opening lines, lyrics, or asset links. The crawl package is not linked into `hymncrawl`. See `README.md` for commands.

Real-source Phase 0 clearance, the source-specific part of Milestone A, and live hymn-page validation remain unmet. Neither candidate was contacted during B1–B5. No real adapter, live CLI wiring, discovery, scheduling, automation, or deployment. The earlier Trường Ca robots GET and the later user-supplied copy are documented separately in `docs/sources.md` (`2c02269`, `d3723ba`).

B8b made one robots attempt and returned `decision=policy-freshness attempts=1 statuses=[200] elapsed=187ms`. The separately approved B8c retry under the unchanged guard returned the same decision and status on its sole robots attempt (`elapsed=256ms`). Neither run reached hymn pages or wrote bodies, metadata, state, or index. Scratch directories were removed; full offline checks passed after both runs. No GitHub use. The specific freshness rejection was not recorded and cannot be inferred from either summary. B8d adds a sanitized code for future diagnostics; it does not authorize another request. B7 still needs fixture and metadata-use clearance.

### B8d handoff — offline diagnostics complete

Commit `02c8074` adds a fixed `freshness=` code for the first rejecting check, preserving acceptance, expiry, scope, pacing, caps, and stop rules. Example from a synthetic test: `freshness=date-invalid`. No raw headers, bodies, contact, or parse errors are emitted. Tests cover each code, output sanitization, and unchanged acceptance. Full offline checks and the tagged compile/vet passed; the live entry was not invoked. A robots-only diagnostic is a possible next request if separately approved; do not send hymn requests as part of that check.

B9 was a separate one-off manual GET of the first candidate, not a crawler run or adapter test. The response was HTTP 200 and labeled HTML; the body was discarded without inspection. The contact email was not sent. None of the other three candidates was requested. The crawler freshness gate and the fixture/metadata-use clearance requirements remain unchanged.

### B8a runner handoff (offline or separately approved use only)

Commit `a626175` adds the guard, response validation, and offline tests in `internal/crawl/diagnostic*.go`. The only public transport entry point is the Linux-only `msearch_diagnostic_manual` build-tagged standalone test binary; neither the project CLI nor ordinary tests can invoke it. The guard precharges the one robots request and up to four exact ordered hymn requests, requires a fresh policy that allows all four, and stops on the first unexpected condition. The runner keeps validation data in memory only and emits just the sanitized policy decision and attempt summary. B8a made no external requests.

Offline checks passed with `GOPROXY=off GOTOOLCHAIN=local`:

```sh
make fmt-check vet test test-race build
go mod tidy -diff
go test -count=1 -tags sqlite_fts5 ./internal/crawl ./internal/robots
go test -race -count=1 -tags sqlite_fts5 ./internal/crawl -run '^TestDiagnostic'
go test -count=1 -tags sqlite_fts5 ./internal/crawl -run '^TestLoopbackCrawlResumes$'
go vet -tags 'sqlite_fts5,msearch_diagnostic_manual' ./internal/crawl
git diff --check
```

The tagged compile can be reproduced offline without launching the binary:

```sh
export GOPROXY=off GOTOOLCHAIN=local
tmp=$(mktemp -d) && go test -c -tags 'sqlite_fts5,msearch_diagnostic_manual' \
  -o "$tmp/msearch-diagnostic.test" ./internal/crawl
```

For reference, the manual launch syntax is below. **Do not launch without new explicit approval** and a review of the policy notes and exact scope:

```sh
(ulimit -c 0 && GODEBUG= GOTRACEBACK=none "$tmp/msearch-diagnostic.test" --msearch-diagnostic-live)
```

Enter the privately supplied monitored contact only at the hidden stdin prompt, never as a shell argument or in a file. After the fresh robots check, review the displayed product, eligible count, effective delay, usable expiry, and decision against the approved scope. Type the exact displayed `APPROVE <usable_expiry>` only if approving the hymn requests; any other line or Ctrl-C aborts. If the policy fails or expires, do not override it. Do not relaunch after success or abort. Remove the scratch directory (`rm -rf "$tmp"`) and record only the permitted sanitized outcome, status/count and timing. B7 remains blocked on documented metadata-use and fixture-retention clearance regardless of the trial result.

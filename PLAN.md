# Vietnamese Catholic Hymn Search — Implementation Plan

## 1. Goal and boundaries

Build a small, focused search engine for Vietnamese Catholic hymns from explicitly approved websites.

Unlike SearXNG, this service searches a local index. User searches must never trigger requests to source websites.

Primary priorities, in order:

1. Do not disrupt critical services on the hosting machine.
2. Respect source websites, their policies, and their rate limits.
3. Return useful Vietnamese title, author, and lyric matches.
4. Keep operations and dependencies simple.
5. Expand coverage only after the first sources work reliably.

### Version 1 scope

- Two or three manually reviewed sources.
- Static HTML pages, RSS, and XML sitemaps only.
- Metadata and permitted lyrics; links to sheet music and audio.
- Server-rendered HTML search and an optional JSON endpoint.
- Hourly crawler invocation, with adaptive per-page revisit schedules.
- Read-only SQLite search database on the production server.

### Explicit non-goals

- General web search or arbitrary user-submitted crawl URLs.
- Bypassing robots rules, authentication, CAPTCHAs, or rate limits.
- Proxy rotation or runner/IP rotation to evade blocking.
- PDF OCR, audio transcription, media downloads, browser automation.
- Embeddings, vector databases, Redis, Elasticsearch, Kubernetes.
- User accounts, personalization, or a public write API.

## 2. Architecture and chosen defaults

```text
Approved websites
       |
       | bounded, polite requests
       v
GitHub Actions runner
  Go crawler -> persistent state.sqlite
                   |
                   v
             Go index builder
                   |
                   v
             search-<version>.sqlite
                   |
                   v
Private object storage
  crawler state + immutable indexes + current manifest
                   |
                   | outbound polling; no public deployment endpoint
                   v
Production host
  bounded updater -> local versioned SQLite file
                          |
                          v
                    Go search service
                          |
                    reverse proxy / HTTPS
```

Use one repository and three commands:

- `hymncrawl`: discovery, fetching, extraction, and state management.
- `hymnindex`: builds a self-contained search database from crawl state.
- `hymnserve`: serves HTML and JSON from a read-only index.

Use a small updater script or Go command for production snapshot downloads. It must not crawl websites.

### Technology decisions

- Go, with the selected supported release pinned in `go.mod` and CI.
- Standard library HTTP server, HTTP client, templates, logging, and tests.
- `database/sql` with `github.com/mattn/go-sqlite3` and the `sqlite_fts5` build tag.
- CGO enabled; use the same Linux distribution family as production for release builds, or explicitly test the resulting binary on production's distribution.
- `golang.org/x/net/html` for HTML parsing; optionally `goquery` for site selectors.
- `golang.org/x/text/unicode/norm` for search normalization.
- A maintained robots parser supporting applicable user-agent groups, allow/disallow matching, and sitemaps. Review its behavior with fixtures before adopting it.
- JSON configuration initially, so no YAML parsing dependency is required.
- Private S3-compatible object storage for durable state and index snapshots.

Do not make GitHub Actions caches or expiring artifacts the only copy of crawler state. Do not commit database snapshots into Git.

## 3. Phase 0 — Source and permission review

Complete this before implementing live crawling.

For each proposed source, record in `docs/sources.md`:

- Site name, canonical origin, and approved alternate hostnames.
- Owner/contact information if available.
- Terms and robots URL, review date, and relevant restrictions.
- Whether storing lyrics and displaying snippets is permitted.
- Attribution requirements and removal/contact process.
- Sitemap/feed/listing URLs.
- Allowed hymn page path patterns and disallowed paths.
- Example hymn pages covering different layouts.
- Whether content is static HTML and whether an API/feed is preferred.
- Estimated page count and update frequency.

Rules:

- Ask for permission when policies are unclear or the intended use requires it.
- If lyric republication is not permitted, use the permitted metadata-only mode. Do not assume that storing full lyrics privately is automatically permitted either.
- Link to original assets rather than copying PDFs or recordings.
- Do not crawl search-result pages, calendars, login routes, or tracking URLs.
- Do not assume that absence of a robots prohibition grants copyright permission.

Acceptance:

- [ ] At least one source has a documented, acceptable crawl and content-use policy.
- [ ] Small representative fixtures can be retained legally for parser tests.
- [ ] A descriptive user agent and real contact URL/email are ready.

## 4. Phase 1 — Repository and build foundation

Suggested layout:

```text
cmd/
  hymncrawl/
  hymnindex/
  hymnserve/
  hymnupdate/              # optional Go updater
internal/
  config/
  crawl/
  robots/
  sources/
    <source-id>/
  normalize/
  state/
  index/
  search/
  web/
  snapshot/
config/
  sources.example.json
docs/
  sources.md
  operations.md
  decisions.md
migrations/
  state/
testdata/
  sources/<source-id>/
web/
  templates/
  static/
.github/workflows/
  test.yml
  crawl.yml
  release.yml
```

Steps:

1. Initialize the Go module and Git repository.
2. Pin dependencies and commit `go.sum`.
3. Add configuration validation with unknown-field rejection.
4. Add structured logs with `log/slog`.
5. Add Makefile targets: `fmt`, `test`, `test-race`, `build`, `crawl-dry-run`, `index`, and `serve`.
6. Build and test with `CGO_ENABLED=1` and `-tags sqlite_fts5`.
7. Add an FTS5 smoke test that creates a virtual table and performs a query.
8. Ignore databases, credentials, downloaded HTML, local configuration, and build outputs.
9. Add CI for formatting, vet, unit tests, race tests, and builds.

Acceptance:

- [ ] A fresh checkout builds using documented commands.
- [ ] FTS5 is tested, not merely assumed available.
- [ ] Tests require no live source websites.

## 5. Phase 2 — Data model

Keep crawler state and public search index separate. Version both schemas.

### Persistent crawler database: `state.sqlite`

Use migrations and a single writer. WAL is acceptable while running, but close connections and checkpoint before uploading a self-contained state snapshot; alternatively use SQLite's backup API.

Tables and key fields:

#### `sources`

- `id TEXT PRIMARY KEY`
- `origin TEXT NOT NULL`
- `enabled INTEGER NOT NULL`
- `config_hash TEXT NOT NULL`
- `next_allowed_at INTEGER NOT NULL DEFAULT 0`
- `paused_until INTEGER NOT NULL DEFAULT 0`
- `last_success_at INTEGER`

Times are UTC Unix seconds. Domain/origin scheduling must also cover sources that share a hostname: do not give each adapter its own independent request budget to the same site.

#### `urls`

- `id INTEGER PRIMARY KEY`
- `source_id TEXT NOT NULL REFERENCES sources(id)`
- `url TEXT NOT NULL UNIQUE`
- `kind TEXT NOT NULL` — sitemap, feed, listing, or hymn
- `discovered_at INTEGER NOT NULL`
- `last_fetch_at INTEGER`
- `last_success_at INTEGER`
- `next_fetch_at INTEGER NOT NULL`
- `etag TEXT`
- `last_modified TEXT`
- `content_hash TEXT` — hash of normalized extracted content
- `http_status INTEGER`
- `failure_count INTEGER NOT NULL DEFAULT 0`
- `missing_count INTEGER NOT NULL DEFAULT 0`
- `status TEXT NOT NULL` — pending, active, missing, blocked, disabled

Indexes: `(next_fetch_at, id)` and `(source_id, next_fetch_at)`.

#### `hymns`

- `id INTEGER PRIMARY KEY`
- `url_id INTEGER NOT NULL UNIQUE REFERENCES urls(id)`
- `title TEXT NOT NULL`
- `alternate_titles TEXT NOT NULL DEFAULT ''`
- `composer TEXT NOT NULL DEFAULT ''`
- `lyricist TEXT NOT NULL DEFAULT ''`
- `opening_line TEXT NOT NULL DEFAULT ''`
- `lyrics TEXT NOT NULL DEFAULT ''` — only when permitted
- `categories_json TEXT NOT NULL DEFAULT '[]'`
- `assets_json TEXT NOT NULL DEFAULT '[]'` — validated URL/type/label objects
- `language TEXT NOT NULL DEFAULT 'vi'`
- `content_hash TEXT NOT NULL`
- `parser_version TEXT NOT NULL`
- `extracted_at INTEGER NOT NULL`
- `updated_at INTEGER NOT NULL`

One record per source page initially. Cross-site deduplication is presentation-only and must not delete provenance. Identical titles do not necessarily identify identical hymns.

#### `robots_cache`

- Origin and user-agent policy identity.
- Fetch/expiry time, response status, validators, and bounded robots content.
- Failure and retry state.

#### `crawl_runs`

- Run ID, start/end time, code/config version.
- Request counts, response classes, changed pages, extraction failures, and outcome.

Avoid unbounded growth: retain detailed run summaries for approximately 90 days and roll up or delete older entries.

### Published database: `search-<version>.sqlite`

Build from scratch initially. For a small corpus, this is simpler and safer than incremental FTS maintenance.

Include:

- `metadata(key, value)` with schema version, build time, content version, source counts, and builder version.
- `documents` with display fields, source identity/URL, categories/assets, and normalized search fields.
- An FTS5 table containing normalized title, alternate titles, authors, opening line, and lyrics.
- Useful category/source indexes only after query plans justify them.

Initial FTS table can store its own content for simplicity; measure database size before adopting external-content FTS.

Use the same document ID for `documents.id` and the FTS rowid.

Acceptance:

- [ ] Migrations run transactionally and reject a newer unsupported schema.
- [ ] Foreign keys are enabled on state connections.
- [ ] Crawl state survives process termination and restart.
- [ ] Search snapshots contain no credentials, private logs, or unnecessary crawl state.

## 6. Phase 3 — Safe HTTP fetching and scheduling

Implement the transport and scheduling layer before source adapters.

### Initial limits

| Setting | Initial value |
|---|---|
| Global in-flight source requests | 1 |
| In-flight requests per origin | 1 |
| Delay between requests to a site | At least 10 seconds, plus 0–3 seconds jitter |
| Total source requests per run | 60 |
| Requests per site per run | 20 |
| Requests per site per UTC day | 100 |
| Crawler work deadline | 15 minutes |
| Workflow timeout | 25 minutes |
| Individual request timeout | 20 seconds |
| Max redirects | 3 |
| Max decoded HTML body | 2 MiB |
| Max decoded sitemap body | 5 MiB |
| Max robots body | 512 KiB |
| Max URLs discovered per run | 500 |
| Max queued URLs per site | 10,000 initially |

All source requests count toward budgets: robots, feeds, sitemaps, redirects, conditional requests, and failed attempts. Persist daily usage; otherwise hourly jobs would reset the daily budget. An adapter cannot bypass the shared fetcher.

These are ceilings, not targets. Lower them for sites with stricter rules. Stop when any budget or deadline is exhausted, save state, and continue next run.

### Transport requirements

1. Use a descriptive user agent, for example `VietHymnSearch/0.1 (+https://your-domain.example/crawler)`; replace the placeholder before live use.
2. Permit only HTTP/HTTPS, preferably HTTPS; reject URL credentials.
3. Restrict destinations to configured hostnames and approved ports.
4. Reject loopback, private, link-local, multicast, and cloud-metadata destinations. Check resolved IPs at connection time, not just URL parsing time.
5. Validate every redirect destination, its robots permission, and its budget before following it. Count and pace each hop.
6. Disable implicit environment proxies unless intentionally configured and reviewed.
7. Bound decoded body size, including compressed responses. Bound XML entry counts and nesting in addition to byte size.
8. Limit connection pools and idle connections; reuse one client.
9. Propagate cancellation and close response bodies on all paths.
10. Accept only expected content types, with narrowly documented exceptions for misconfigured sources.

### Robots policy

- Fetch `/robots.txt` before fetching content from a new origin.
- Use the applicable user-agent group and correct allow/disallow precedence.
- Cache successful policy checks for up to 24 hours, or less if policy/cache headers require it.
- Honor a published crawl-delay conservatively if supported; it is an extension, not part of the core robots standard.
- Treat 404/410 as no published robots policy, subject to the separate source permission review.
- Treat 401/403 as a reason to pause and review.
- Treat 429, 5xx, timeouts, and ambiguous failures conservatively: postpone crawling rather than assuming permission.
- Do not fetch a sitemap declared in robots unless its destination passes the allowlist and permission checks.

### Scheduling

Default revisit intervals:

- New-content feed: hourly only if the source actually updates frequently; otherwise daily.
- Sitemap/listing: daily.
- Hymn page: 14 days.
- Unchanged hymn page: gradually increase to 30 days.
- Recently changed hymn: 7 days until stable.

Persist `next_fetch_at`; a fresh hourly runner must not imply a full recrawl. Add schedule jitter so large batches do not become due simultaneously.

Use a fair scheduler across sources and URL kinds. Prevent discovery pages from starving already-discovered hymn pages. Keep a bounded discovery portion of each run's request budget, for example one quarter.

### Conditional requests and failures

- Send stored `If-None-Match` and/or `If-Modified-Since` when available.
- On 304, preserve extracted content and advance the revisit schedule.
- On 200, extract and compare the normalized content hash; update the hymn only when meaningful content changed.
- Hash title, authors, categories, asset links, and lyrics, not page navigation or advertising.
- Parser version changes must schedule a fresh 200 response when raw HTML is not retained; omit validators for this deliberate bounded reparse.
- On 429, stop requests to that origin for the run. Persist a pause at least as long as `Retry-After`; use a conservative fallback such as 24 hours if absent.
- Parse both integer and HTTP-date `Retry-After` forms. Never shorten a valid server-requested delay.
- On 503 with `Retry-After`, pause the origin accordingly.
- Other transient errors: retry on a future run with increasing delays, for example 1 hour, 6 hours, 24 hours, then 7 days, plus jitter.
- Do not repeatedly retry inside the same run in version 1.
- On 401/403 or CAPTCHA-like responses, pause and alert; do not attempt evasion.
- Confirm 404/410 across two separated fetches before removing a document from search, unless there is an explicit removal request.
- A parser failure must not erase the previously valid record.

Acceptance tests use a local fixture HTTP server, never production sources:

- [ ] Request spacing and all budgets are enforced, including redirects.
- [ ] Conditional requests and 304 handling work.
- [ ] Robots disallow prevents content fetches.
- [ ] 429 pauses survive restart.
- [ ] Large/decompression-heavy responses are rejected safely.
- [ ] Off-allowlist and private-network redirect attempts fail.
- [ ] Deadline cancellation leaves a valid, resumable state database.

## 7. Phase 4 — First source adapter

Implement only one adapter initially.

Adapter responsibilities:

- Recognize supported URLs.
- Extract candidate links from approved discovery pages.
- Extract a hymn from an HTML document.
- Return structured content and parser warnings.

Adapters do not perform networking directly.

Steps:

1. Obtain a small authorized set of HTML fixtures manually and politely.
2. Identify title, author, lyric, category, and asset selectors.
3. Remove navigation, repeated headers, scripts, tracking, and promotional blocks.
4. Preserve meaningful lyric line breaks and refrain/verse labels.
5. Validate that title is nonempty and the page is actually a hymn.
6. Validate asset links as safe HTTP/HTTPS URLs; do not fetch the assets.
7. Resolve relative URLs and normalize them conservatively.
8. Strip fragments and known tracking parameters. Do not indiscriminately remove all queries or merge distinct pages.
9. Treat canonical links as hints only; never trust an off-site canonical without review.
10. Add fixtures for missing lyrics, multiple authors, alternate layouts, and malformed HTML.
11. Add a manual dry run capped at 3–5 source requests.

Do not log or persist full downloaded pages by default. If diagnostic samples are needed, require an explicit debug flag, small limits, short retention, and permission.

Acceptance:

- [ ] Fixture extraction is deterministic.
- [ ] Parser drift produces warnings, not silent empty replacements.
- [ ] One small live run respects policies and captures useful records.
- [ ] Review extracted output manually before expanding the request budget.

## 8. Phase 5 — Vietnamese normalization and search index

### Normalization

Retain the original strings for display. Normalize dedicated search strings and user queries with the same versioned function:

1. Unicode canonical decomposition (NFD).
2. Lowercase.
3. Map `đ` to `d` (including uppercase through lowercasing).
4. Remove combining marks for accent-insensitive matching.
5. Normalize punctuation/separators and collapse whitespace consistently.

Do not use the accent-stripped text as an identity key. Distinct names and words can collapse to the same search text.

Test composed and decomposed Vietnamese, `Đức Mẹ` versus `duc me`, `Thánh Ca` versus `thanh ca`, mixed case, apostrophes, hyphens, and extra whitespace.

### FTS and ranking

- Use FTS5 with `unicode61 remove_diacritics 2`; explicit normalization handles Vietnamese `đ` and keeps query behavior predictable.
- Initial ranking weights: title 10, alternate titles 8, authors 5, opening line 4, lyrics 1.
- SQLite FTS5 BM25 ranks better results with lower numeric scores: order ascending.
- If needed, add a small exact-normalized-title preference, backed by relevance tests.
- Apply source/category filters using parameterized SQL.
- Initial query semantics: all normalized tokens must match somewhere in a document.
- Do not expose raw FTS query syntax in version 1. Build a quoted, escaped token expression in application code and bind it as a parameter. SQL binding alone does not prevent malformed FTS expressions.
- Reject empty normalized queries gracefully.
- Start without prefix, wildcard, or fuzzy search. Add these only when real queries justify them.

### Index build procedure

1. Read a consistent view of committed crawler state.
2. Create a new database at a temporary path.
3. Insert active, permitted documents and FTS rows transactionally.
4. Store schema and normalization versions in metadata.
5. Run `PRAGMA optimize` and any measured FTS optimization needed.
6. Run `PRAGMA integrity_check` and application-level document/FTS consistency checks.
7. Verify counts, required fields, and expected sample queries.
8. Close all database connections. Publish only a self-contained file, without a required WAL or journal sidecar.
9. Compute SHA-256 and byte size.

Publish only if searchable content or index format changed. A routine 304-only crawl should update state but not publish a new search snapshot.

Add a publication guard: reject an unexpected large corpus drop, initially more than 10% after the initial bootstrap, pending human review. Allow intentional removals through an explicit reviewed override.

Acceptance:

- [ ] At least 20 curated relevance queries have expected top results.
- [ ] Accented and unaccented queries find the intended hymns.
- [ ] Search results retain correct Vietnamese display text.
- [ ] Index build is reproducible in content, even if byte-level files differ.
- [ ] Invalid or unexpectedly empty indexes are never published.

## 9. Phase 6 — Search service

Routes:

- `GET /`: search form and results; query parameters `q`, `source`, `category`, and `page`.
- `GET /api/search`: optional JSON equivalent.
- `GET /healthz`: process liveness; inexpensive.
- `GET /readyz`: whether a validated index is loaded; no full integrity scan per request.
- `GET /about`: scope, sources, attribution, contact/removal policy, and freshness.

Initial request bounds:

- Query: at most 200 Unicode code points and 12 normalized tokens.
- Page size: 20; maximum page: 50.
- Search timeout: 1 second, including waiting for a connection.
- In-flight search limit: 4, with prompt overload rejection rather than an unbounded waiting queue.
- SQLite pool: at most 2 connections initially.

SQLite:

- Open published snapshots using a properly escaped read-only URI.
- `immutable=1` is appropriate only because each versioned snapshot will never be modified after publication.
- Configure connection-scoped pragmas for every connection, not just once on an arbitrary pooled connection.
- Start with a modest per-connection page cache, approximately 4 MiB, and `mmap_size=0`; tune based on measurement.
- Remember SQLite/CGO memory is outside the Go heap target.

HTTP/UI security:

- Use `html/template`; never mark source HTML or FTS snippet output as trusted HTML.
- Initially show escaped title, author, and opening-line excerpts without highlighting. If adding highlights, split and escape text safely before inserting trusted markup.
- Validate external href schemes, including asset links.
- Configure header/read/write/idle timeouts and maximum header size.
- Serve behind the existing HTTPS reverse proxy and bind to loopback.
- Trust forwarded client IP headers only from the configured proxy.
- Add conservative per-client rate limiting at the proxy and a bounded global service concurrency limit.
- Do not log raw queries by default; search terms can be sensitive.
- Use local static assets; no third-party tracking or font dependencies.
- Use bounded caches only if measurement demonstrates a benefit. Start without a result cache.

Acceptance:

- [ ] Service makes zero outbound source-site requests.
- [ ] Malformed queries return a friendly error, not SQL/FTS diagnostics.
- [ ] Stored HTML/script payloads cannot execute.
- [ ] Missing index yields readiness failure and a clear unavailable page.
- [ ] Large or concurrent requests cannot create unbounded work.

## 10. Phase 7 — Durable state and snapshot publishing

Choose and provision one private S3-compatible bucket before enabling schedules.

Suggested keys:

```text
crawler/state/<run-id>.sqlite
crawler/current.json
indexes/<version>/search.sqlite
indexes/<version>/manifest.json
indexes/current.json
```

Index manifest fields:

- Format/schema/normalization versions.
- Index version, build time, code revision.
- Object key, SHA-256, size, document count, source counts.

State manifest fields:

- State object key, checksum, schema version, run ID, creation time.

### Commit order

1. Finish the bounded crawl and safely close/checkpoint state.
2. Upload an immutable state snapshot and verify upload success.
3. Update `crawler/current.json` only after its referenced object exists.
4. If needed, build and validate an index from that state.
5. Upload immutable index and its versioned manifest.
6. Update `indexes/current.json` last.

If indexing fails after state publication, the next run must still detect that indexed content is behind crawler content and retry the build. Compare a deterministic searchable-content version to the published manifest; do not rely solely on a per-run `changed` boolean.

Only one publisher may write these pointers. GitHub concurrency serializes scheduled and manually dispatched runs in this repository; do not run an independent local publisher concurrently. If multiple publishing systems are introduced, add an object-store lease or conditional generation check first.

If state is missing unexpectedly, fail and alert. Do not silently reset state and recrawl everything. Allow a deliberate bootstrap flag only for the first run or reviewed recovery.

Retention:

- Keep at least the last 7 known-good state snapshots, plus weekly recovery copies for 4 weeks.
- Keep at least the last 3 search indexes and 30 days of published versions where practical.
- Never delete objects referenced by current manifests.
- Bound storage with lifecycle rules and a documented garbage collection procedure.

Security:

- Actions publisher has only necessary bucket/prefix permissions.
- Production has read-only access to published indexes, not crawler state.
- Prefer short-lived OIDC credentials where supported; otherwise use scoped secrets and rotate them.
- Never run secret-bearing crawl workflows for untrusted pull request code.
- Checksums detect corruption, not a compromised publisher. TLS and credential/access controls remain essential; signing manifests is a later hardening option.

## 11. Phase 8 — GitHub Actions hourly crawling

Hourly scheduling is appropriate for this small corpus, but it is best-effort, not a precise timer or availability guarantee.

Relevant limitations to verify against current GitHub documentation when setting up:

- Scheduled workflows run from the default branch.
- Scheduled jobs may be delayed or dropped, especially during busy periods.
- Public-repository schedules may be disabled after 60 days without repository activity.
- Hosted runner disks are ephemeral.
- Private-repository usage and runner costs depend on the current plan.
- Hosted runner IP ranges may be blocked. Pause or obtain permission; do not use IP changes to evade restrictions.

Workflow skeleton, intentionally incomplete until storage and credentials are configured:

```yaml
name: Crawl hymns

on:
  schedule:
    - cron: '17 * * * *'
  workflow_dispatch:

permissions:
  contents: read
  # id-token: write  # only if using OIDC with the storage provider

concurrency:
  group: hymn-crawl-publish
  cancel-in-progress: false

jobs:
  crawl:
    runs-on: ubuntu-latest
    timeout-minutes: 25
    steps:
      # 1. Checkout trusted default-branch code.
      # 2. Set up pinned Go and build, or download a verified release binary.
      # 3. Authenticate to object storage.
      # 4. Download and verify latest state; fail if unexpectedly missing.
      # 5. Run bounded crawler with a 15-minute internal deadline.
      # 6. Validate and persist updated state.
      # 7. Build/publish a new index only if searchable version is behind.
      # 8. Write a concise job summary and notify on relevant failures.
```

Implementation checklist:

- [ ] Pin third-party actions to reviewed commit SHAs.
- [ ] Keep credentials in Actions secrets/OIDC, never repository configuration.
- [ ] Validate configuration before any source request.
- [ ] Make publication conditional on explicit successful validation.
- [ ] Handle the crawler's internal deadline gracefully, leaving time for state upload before the job timeout.
- [ ] Define exit statuses for successful budget exhaustion versus genuine failures.
- [ ] Record a run heartbeat even when no URLs are due.
- [ ] Publish logs/summaries without secrets or full lyric content.
- [ ] Alert after repeated failures or no heartbeat for 24 hours.
- [ ] Keep manual dispatch available for recovery, subject to the same budgets.

Avoid expensive no-op rebuilds. Start with Go dependency/build caching, then consider downloading a versioned release binary. Such caches are acceleration only, not durable crawler state.

Cost estimate before enabling: hourly runs mean approximately 720 jobs per 30-day month. A 2-minute average is about 1,440 runner-minutes; a 10-minute average is about 7,200. Actual billing/rounding depends on runner and repository plan. If changes are rare, reduce discovery frequency or run the workflow less often.

## 12. Phase 9 — Production deployment with resource isolation

Use the existing reverse proxy. Avoid deploying another proxy or container platform just for this project.

Run as an unprivileged dedicated user. Separate permissions:

- Search service: read access to index files, no storage credentials.
- Updater: write access to the local index directory and read-only object-store credentials.

Starting limits, to be adjusted only after measuring available host headroom:

| Setting | Initial target |
|---|---|
| Go `GOMAXPROCS` | 1 |
| Go `GOMEMLIMIT` | 64 MiB |
| systemd `MemoryHigh` | 96 MiB |
| systemd `MemoryMax` | 128 MiB |
| systemd `CPUQuota` | 10% of one CPU |
| CPU weight / IO weight | Low relative to critical services |
| File descriptors | 1,024 |
| SQLite connections | 2 |

These are starting constraints, not guaranteed capacity figures. Go's memory limit is soft and does not include all SQLite/native allocations. If limits cause failure, first reduce workload/features; do not automatically increase host resource allocation.

Apply systemd hardening such as `NoNewPrivileges`, a read-only filesystem policy, restricted writable paths, and protected home directories where compatible. Bound restart frequency so persistent failures do not cause a restart storm.

### Snapshot updater

Run a low-priority systemd timer approximately every 30 minutes with randomized delay. Permit only one updater at a time.

1. Fetch the small current index manifest over authenticated HTTPS with a timeout.
2. If version is already installed, exit.
3. Validate schema compatibility, size limit, and object key constraints.
4. Download to a temporary file on the same filesystem as the final index directory, with a hard byte limit and optional bandwidth limit.
5. Verify checksum, metadata, integrity, and smoke queries under a strict resource/time budget.
6. Move it to an immutable versioned final path.
7. Atomically update a small local current-version manifest.
8. Ask the service to reload, or let it poll that local manifest periodically.
9. Service opens and validates the new pool before swapping it into use.
10. New requests use the new pool; in-flight requests finish using the old pool.
11. Close the old pool after its users drain. Delete old files only after the service no longer uses them; retain one rollback version.

Use a reference-counted snapshot handle or an equivalent synchronization design. Loading a pointer alone is not enough if the old pool can close before a request acquires it.

Never overwrite a database file that the service has open. Do not point SQLite at a mutable symlink and assume open connections will follow future changes.

Updater failure must leave the current service and index untouched. Run the updater with its own memory/CPU/IO constraints; downloads and integrity scans also consume host resources.

Acceptance:

- [ ] An invalid download cannot replace the current database.
- [ ] Reload under concurrent search traffic produces no closed-pool errors.
- [ ] Disk-full and failed-network tests preserve the old index.
- [ ] Previous version can be restored without rebuilding.
- [ ] Service and updater remain below agreed resource limits.

## 13. Phase 10 — Measurement, monitoring, and operations

Do not add a separate monitoring stack initially. Use structured logs, existing host monitoring, workflow summaries, and a small status report.

Track:

- Crawl heartbeat, source success time, due URL backlog, request counts, 304 ratio, 429/403 counts, parsing failures.
- Published index version, document count, and last successful source checks.
- Search count, error count, latency, memory, CPU, and index size.
- Updater failures and available disk space.

Distinguish index build age from crawl freshness: an unchanged corpus may legitimately have an old index while successful crawls continue.

Alert on:

- No crawler heartbeat for 24 hours.
- Repeated robots/fetch/parser failures.
- Any 429 or unexpected access denial requiring policy review.
- Large unexpected document-count changes.
- Failed index validation or repeated updater failure.
- Host memory pressure or measurable degradation of critical services.

Do load tests off the critical-services host first. On production, perform only a small controlled verification during a safe window.

Initial performance acceptance:

- Representative dataset of 10,000 documents, including long lyrics where permitted.
- Common warm queries: p95 under 250 ms at one concurrent search on the test host.
- No unbounded memory growth during a 30-minute controlled test.
- Overload causes bounded rejection/timeouts, not a growing request backlog.
- Resource limits remain authoritative even if latency is worse under CPU throttling.

These are validation targets, not promises. Record hardware, corpus size, cache state, and concurrency with results.

### Required runbooks in `docs/operations.md`

1. Disable all crawling immediately.
2. Pause/resume one source without resetting its rate-limit state.
3. Handle a source-owner removal request promptly, including local records and retained copies as required.
4. Recover crawler state from a known-good snapshot.
5. Roll back the published search index.
6. Rotate storage credentials.
7. Handle parser layout changes using fixtures and a small manual run.
8. Restore a disabled or stalled scheduled workflow.
9. Handle disk exhaustion and corrupted downloads.
10. Add a source through review, fixtures, small live trial, then gradual expansion.

## 14. Implementation order and completion gates

Follow this order; do not enable broad crawling before the safety gates pass.

### Milestone A — Offline prototype

- [ ] Source review for the first site.
- [ ] Repository, CI, FTS5 build test.
- [ ] Schemas and migrations.
- [ ] First adapter using saved fixtures.
- [ ] Vietnamese normalization and relevance tests.
- [ ] Index builder and basic HTML search over fixtures.

Gate: a useful search demo works without making any live requests.

### Milestone B — Safe manual crawling

- [ ] Shared fetcher, robots, allowlists, DNS/redirect checks.
- [ ] Persistent schedules, validators, and all request budgets.
- [ ] Failure/backoff and extraction-preservation tests.
- [ ] Dry run and a 3–5-request authorized live trial.
- [ ] Manual content and attribution review.

Gate: live crawling is demonstrably polite, bounded, and resumable.

### Milestone C — Durable automation

- [ ] Private storage and least-privilege credentials.
- [ ] State backup/restore and immutable snapshot publication.
- [ ] Manifest integrity and schema checks.
- [ ] Manual GitHub Actions runs with persisted state.
- [ ] Failure simulation between each publication step.
- [ ] Hourly schedule enabled with conservative budgets.

Gate: multiple runs preserve state, skip unchanged work, and recover safely from failures.

### Milestone D — Production service

- [ ] Read-only service with bounds, timeouts, and security tests.
- [ ] Systemd isolation and reverse proxy integration.
- [ ] Bounded updater, safe reload, and rollback tests.
- [ ] Off-host performance measurements.
- [ ] Monitoring and operational runbooks.

Gate: production search cannot cause source-site requests and remains subordinate to critical services.

### Milestone E — Controlled expansion

- [ ] Observe the first source for at least one week.
- [ ] Review request volume, parser stability, index usefulness, and costs.
- [ ] Add second source through the same review/test/trial process.
- [ ] Add third source only after the second is stable.
- [ ] Improve ranking based on a curated query set, not speculative features.

## 15. Decisions to record before starting

Fill these in `docs/decisions.md`:

- Public project name and Go module path.
- Initial approved site and content-use permissions.
- Real crawler user-agent/contact details.
- Object-store provider, expected monthly cost, and credential method.
- Production OS/architecture and available CPU/RAM/disk budget.
- Whether lyrics may be stored and displayed per source.
- Whether the JSON API is needed in version 1.
- Alert destination and person responsible for source-owner requests.

The simplest useful release is one approved source, correct Vietnamese title/author/lyric search where permitted, a polite resumable crawler, durable state, and a read-only service with strict resource limits. Expand only after this path is reliable.

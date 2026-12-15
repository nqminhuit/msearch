# msearch: Offline Knowledge Archive and Search

## Implementation brief for the coding agent

### 1. Mission

Extend **msearch**, an existing personal search engine currently used to discover Vietnamese Catholic hymns, into a lightweight, local-first search engine and knowledge archive.

The new capability must retrieve, extract, preserve, index, and serve complete technical documents. Searching and reading previously archived content must work without Internet access, cloud services, external AI providers, or an LLM running locally.

The primary motivation is disaster recovery and preserving independent software development skills. The owner should be able to continue programming using offline documentation, technical Q&A, examples, and personal notes even if AI services and public websites become unavailable.

This is an extension of the existing msearch project, not a replacement for it.

### 2. Existing environment and constraints

- Preferred implementation: Go and SQLite with FTS5; reuse the project's existing libraries and conventions wherever possible.
- Intended deployment: a personal Linux homelab, including a low-power Intel NUC with a nominal 1 TB disk shared with other services.
- The current hymn collection, crawler, search behavior, API, and existing data must remain functional.
- Keep CPU, RAM, network, and disk usage low. Other homelab services have higher operational priority.
- No mandatory AI, embeddings, vector database, external search service, Redis, Elasticsearch, browser automation, or additional always-on service.
- Prefer standard Go libraries and small, well-maintained dependencies. Avoid unnecessary abstractions and framework migrations. `go.mod` has three dependencies today (`mattn/go-sqlite3`, `golang.org/x/net`, `golang.org/x/text`). The only new ones allowed without asking the owner are `github.com/microcosm-cc/bluemonday` (HTML sanitizer) and `github.com/yuin/goldmark` (Markdown renderer); pin their versions and check them for known vulnerabilities when adding. Any other new dependency needs the owner's approval first.
- The serving process must not depend on the crawler, GitHub Actions, or Internet connectivity.
- Use official downloadable archives, repositories, or approved data dumps instead of crawling when available and appropriate.

#### 2.1 Repository facts (checked 2026-12-11; re-verify before relying on a line number)

- **Pipeline:** `hymncrawl` writes `state.sqlite`, `hymnindex` builds a read-only `search.sqlite` snapshot from it, and `hymnserve` serves that snapshot. `hymnindex` never overwrites a file; a new snapshot is swapped in by restarting the server. There is no reload.
- **Hymn snapshot:** opened with `mode=ro&immutable=1` and rejected unless its SchemaVersion matches (`internal/search/search.go`, `internal/index/snapshot`). Its FTS5 tokenizer is `unicode61 remove_diacritics 2 categories 'L* N* M*'` (`internal/index/build.go`), which is tuned for Vietnamese and drops punctuation.
- **Hymn state:** `migrations/state/` is hymn-shaped: `urls.kind` allows only `sitemap`, `feed`, `listing` and `hymn`, and content lives in a `hymns` table.
- **Config:** `config/sources.json` is strict JSON; unknown or duplicate fields are rejected (`decodeObject` in `internal/config/config.go`). There is no YAML dependency. The file is committed to a repository with a public remote.
- **Fetcher (`internal/crawl`):** enforces robots.txt, per-host spacing (default 5 s, floor 1 s, plus jitter), at most 3 redirects, and durable request budgets. Its destination guard (`transport.go`) admits only global unicast, non-private addresses, rejects IPv4-mapped IPv6, and checks every resolved address at connect time, with loopback allowed only through a private test seam. It already takes a list of origins, each with a path scope (`Origin.Paths`). It accepts only `text/html`, `application/xhtml+xml` and XML responses and never downloads assets (hymn assets are only linked). The one-HTTPS-origin-per-source rule comes from `internal/config`, not the fetcher.
- **Web (`internal/web`):** one handler with a fixed route switch (`/`, `/search`, `/healthz`, `/readyz`, `/about`, `/static/style.css`), a CSP of `default-src 'none'; style-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`, Vietnamese UI text, at most four concurrent searches and a one-second search deadline. Queries are capped at 200 characters and 12 words (`internal/search/search.go`).
- **SearXNG:** `/search?format=json` is consumed by the owner's SearXNG instance as a hymn engine.
- **Build:** Go 1.26.1, CGO, build tag `sqlite_fts5`; `make fmt-check vet test test-race build`. The Makefile builds the three `cmd/hymn*` binaries and the Containerfile copies `bin/hymn*`.
- **CI and publishing:** `.github/workflows/crawl.yml` crawls hymn sites on GitHub Actions and `.github/scripts/publish-index.sh` uploads `search.sqlite` to the **public** `index-latest` release. The crawl-state cache must be treated as public too.
- **Fixtures:** never commit real page content. Fixtures are invented pages that copy a site's markup (`testdata/sources/`).

#### 2.2 Decisions already made

These are settled; do not reopen them without asking the owner.

1. **Separate databases, mandatory.** The archive uses its own state database and its own search snapshot. Nothing archive-related is written to `state.sqlite` or `search.sqlite`, the hymn SchemaVersion does not change, and no migration is added under `migrations/state/`. A published hymn index must keep working with the new server.
2. **Same snapshot model.** Ingestion writes archive files plus an archive state database. A separate build step produces a read-only `archive.sqlite` from the archive files, never overwriting an existing file. The server opens it immutable, beside the hymn index, and picks up a new one on restart. There is no live-writable search index.
3. **Archive files are the source of truth.** The archive search snapshot is always rebuilt from the files and their sidecar metadata, never the other way round.
4. **Homelab only.** Archive ingestion, indexing and data never run on or pass through GitHub Actions. `crawl.yml`, `publish-index.sh` and the `index-latest` release stay hymn-only and unchanged.
5. **Separate source config.** Archive sources live in their own JSON file (`config/archive.example.json` is committed with invented sources only; the real file stays outside the repository or is git-ignored), because it can hold local paths and note locations.
6. **Binaries.** `hymncrawl` and `hymnindex` are unchanged. Add `arcingest` (subcommands `import`, `archive`, `crawl`, `status`) and `arcindex` (builds `archive.sqlite`; this is also the offline reindex). `hymnserve` keeps its name and gains optional flags `-archive-index` and `-archive-dir`; without them it behaves exactly as today. Update the Makefile and Containerfile to build and copy the new binaries. The owner may rename the new binaries.
7. **Routes.** `/` and `/search` (HTML and SearXNG JSON) stay hymn-only with unchanged behavior. Archive pages live under `/archive/`: search at `/archive/`, the reader at `/archive/doc/<id>`, assets at `/archive/asset/<sha256>`. `/readyz` keeps reporting the hymn index only; a missing or invalid archive snapshot makes `/archive/` return 503 but never affects hymn search. Archive UI text follows the existing Vietnamese UI.

Available disk capacity on the homelab is not supplied in this brief; measure it before any substantial import.

### 3. Repository discovery and implementation strategy

Before modifying code:

1. Read the repository's agent instructions, README, configuration, tests, migrations, and deployment workflows.
2. Identify the existing crawler, source adapters, SQLite integration, FTS5 support, search API, UI, scheduled jobs, and data publication process.
3. Establish the current test baseline and identify how to preserve backward compatibility.
4. Decide the smallest additive change that meets the requirements. Reuse existing code; do not redesign msearch merely to match this document.
5. Work one ticket from section 11 at a time. Each ticket is planned, implemented, tested and reviewed on its own branch before the next starts; do not attempt a whole milestone in one run. Record any deviation from this brief in the ticket's pull request.

Keep commits or changes logically separated. Never perform destructive database migrations, download multi-gigabyte archives, or crawl production websites during automated tests. Use local fixtures and explicit operator approval for substantial data acquisition. Do not deploy automatically unless separately authorized.

### 4. Functional requirements

#### 4.1 Collections and sources

Support at least these logical collections:

| Collection | Purpose |
| --- | --- |
| `hymns` | Existing Catholic hymn search; no behavior regression |
| `docs` | Official language, library, framework, and tool documentation |
| `qa` | Technical questions and answers, initially Stack Overflow imports |
| `articles` | Individually saved technical articles and blog posts |
| `notes` | Optional local Markdown or Org-mode knowledge base |

A collection can contain multiple independently configured sources. A source defines its type, allowed scope, attribution, version information, refresh policy, and resource limits. Support enabling or disabling sources without deleting their previously archived content.

`hymns` is not an archive collection: it stays in its existing databases and pipeline (section 2.2). The archive collections (`docs`, `qa`, `articles`, `notes`) share one archive state database and one archive search snapshot, separated logically by a collection column. One snapshot is the default; do not create a database per collection.

This model has a cost: every change, even one archived article, needs a full snapshot rebuild and a server restart, and the disk must hold the old and new snapshots at once. That is fine for documentation but may not be once millions of Q&A records are imported. Ticket A3 must measure and report rebuild time and snapshot size per document count. A separate `qa` snapshot is allowed in Milestone C if those measurements justify it and the owner approves.

#### 4.2 Ingestion methods

Implement a shared ingestion contract and a common normalization/indexing pipeline. Reuse it across these acquisition methods:

- **HTTP page archiving:** fetch a specific URL and preserve its complete meaningful content.
- **Scoped HTTP crawling:** discover permitted pages from explicit seeds, sitemaps, or links, and archive them under configured host/path restrictions.
- **Local documentation import:** ingest HTML and Markdown trees, including local assets and relative links. Accept files extracted from official documentation archives; direct archive unpacking is optional.
- **DevDocs import:** import locally acquired, compatible DevDocs documentation data and metadata without writing a separate crawler for each technology. Inspect the actual input format and license before implementing; pin or document supported formats.
- **Stack Overflow import:** stream a legally acquired Stack Exchange data dump, filter questions by configured tags, and associate questions with their answers. Do not implement mass HTTP scraping of Stack Overflow.

The first usable release is local documentation import, full-content search and offline reading, because the P0 sources in section 7 are all best acquired as local files. Single-URL archiving and scoped crawling come next, then the DevDocs importer, and the Stack Overflow importer last of all, all on the same core (see section 11 for the order). If source-format fixtures or necessary inputs are unavailable, finish the core, document the exact blocker and the remaining adapter work, and do not pretend the adapter is complete.

Git repositories may initially be cloned or updated by the operator or existing scheduled tooling, then ingested as local files. A dedicated Git synchronization adapter, Kiwix/ZIM integration, Org-mode support, and other source types are follow-up work, not prerequisites for the core.

#### 4.3 Full-content preservation

The archive must preserve the **complete meaningful document**, not merely its title, URL, search snippet, first paragraph, or an AI-generated summary.

Preserve headings, paragraphs, lists, tables, fenced and inline code, code indentation, examples, warnings, blockquotes, anchor IDs, relevant diagrams and images, and meaningful links. Keep all available source attribution, licensing, version, and publication/update metadata.

Remove navigation chrome, advertisements, tracking, executable JavaScript, forms, and unrelated page widgets. Use per-source content selectors for documentation where generic article extraction loses important sections. A generic extraction fallback may be used for articles; if extraction is empty or clearly incomplete, report a failure and preserve the last good archived version rather than silently replacing it.

Prefer sanitized standalone HTML as the canonical readable representation, with a shared local stylesheet or a portable reader wrapper. Markdown inputs may also retain their original text. Generate a separate plain-text representation for indexing; it must include code and headings. Optional raw HTML snapshots may be retained under a bounded policy, but must never be served as trusted HTML.

Preserve downloadable assets required to understand the document, especially diagrams, screenshots, and illustrations. Capture assets lazily or during ingestion according to configuration, not during reading. Do not mirror arbitrary binaries, videos, fonts, or remote resources by default. Record asset failures, missing content, and truncation visibly; do not claim that a partially archived document is complete.

#### 4.4 Links and offline reading

- Resolve relative URLs using the original document URL or local import root.
- Preserve section anchors and rewrite known archived document links to local reader routes.
- Rewrite archived images and other supported assets to local URLs. Handle `srcset` and lazy image attributes deliberately; strip unsupported external resource references.
- Retain the original URL and expose a clearly labeled original-source link.
- For destinations not yet archived, display an external link or a clear unarchived state. Never automatically fetch remote content when the reader opens a document or performs a search.
- Show document title, source, version (when known), archived date, source update date (when known), author/license attribution (when available), and partial/stale status when applicable.
- Provide readable, mobile-friendly HTML with code blocks, tables, and working local navigation. Reuse the existing UI and avoid CDN-hosted CSS, JS, fonts, or syntax highlighters.
- A previously archived document must remain readable if the original site is down or the source is disabled.

Store links in archived HTML with their canonical original targets. Resolve them at read time by looking the target up in the archive snapshot, so that a later import plus a rebuilt snapshot makes previously external links local without re-importing any page.

#### 4.5 Search

Build archive search on SQLite FTS5 in the archive snapshot, following the patterns of `internal/index` and `internal/search` (external-content FTS table, immutable read-only open, bound parameters, admission slots, deadline) without changing those packages' hymn behavior. Do not reuse the hymn tokenizer settings unexamined: they drop punctuation and fold diacritics. Choose the archive tokenizer and any identifier column from the punctuation tests below, and document the choice. Requirements:

- Search titles, headings, body text, and code; support queries for API names, error messages, and command names.
- Filter by collection, source, and version where available. Keep hymn search behavior intact.
- Rank exact or strong title matches above general body matches; use BM25 or the current ranking mechanism with documented weights.
- Return useful snippets and a local reader link, along with source and version metadata.
- Treat ordinary user queries safely; escape or parse FTS syntax intentionally, bind SQL parameters, and return useful errors rather than exposing raw database failures.
- Test technical tokens containing punctuation (e.g., `context.WithCancel`, `ConcurrentModificationException`, `go.mod`, `git reset --hard`, `C++`). FTS5 tokenizers do not necessarily preserve symbols. Use tested exact-match or identifier-search fallbacks if needed rather than promising exact symbol support automatically.
- Provide bounded pagination, query length limits, and sensible result limits. The hymn limits (200 characters, 12 words) are too tight for pasted error messages, so archive search has its own documented limits (suggested: 500 characters, 32 words) while staying inside the handler's 4 KiB raw-query cap. Hymn limits do not change.
- The SearXNG-compatible `/search` endpoint keeps returning hymn results only.

Do not require embeddings, an LLM reranker, or an Internet search fallback. A single archive search box with collection filters is sufficient; it is separate from the hymn search box, and complex federated ranking can be deferred.

### 5. Storage and portability

The archive files and their sidecar metadata are the source of truth. The SQLite snapshot is a derived search index that `arcindex` can always rebuild from them; the archive state database holds only ingestion progress and can be lost without losing content.

Layout (the archive directory is separate from the hymn `state.sqlite` and `search.sqlite`, which do not move):

```text
<archive-dir>/
  archives/
    docs/<source>/<document-id>/
      content.html
      metadata.json
    qa/<source>/...
    articles/<source>/...
  assets/<sha256-prefix>/<sha256>.<ext>
  archive-state.sqlite             # ingestion checkpoints, fetch validators, run reports
  archive.sqlite                   # read-only search snapshot built by arcindex
  backups/                         # optional; may be external
```

Do not move, rewrite or migrate the existing hymn data. Use stable IDs that include collection/source identity, source-native document ID or canonical URL, and version when relevant. Do not merge different documentation versions simply because they have the same title or body. Deduplicate identical assets and, where practical, identical payloads by SHA-256 while retaining separate logical records and provenance.

Store enough metadata with each archived document to reconstruct the search index without downloading any content. A manifest or sidecar metadata file must remain sufficient if the SQLite index is lost. For large Q&A imports, portable sharded JSONL or another documented open format is acceptable in place of millions of tiny files; support a practical way to read or export individual records without msearch. Keep code and images intact during import/export.

Document metadata for the sidecar file (field names may be adjusted; this is not a mandatory SQL schema):

| Field | Meaning |
| --- | --- |
| `id` | Stable local document identity |
| `collection`, `source_id` | Ownership and logical grouping |
| `source_document_id`, `canonical_url` | Original source identity, if known |
| `title`, `version`, `language` | Search and display metadata |
| `authors`, `license`, `attribution` | Preserve source-supplied provenance and license URLs |
| `published_at`, `updated_at` | Original timestamps, nullable |
| `fetched_at` | When this copy was archived |
| `content_hash`, `archive_path` | Integrity and portable content location |
| `status` | Complete or partial, describing the archived copy |

Refresh bookkeeping (`last_checked_at`, `etag`, `last_modified`, failure counts, stale or failed state) lives only in `archive-state.sqlite`, so an unchanged recheck (HTTP 304) never rewrites `metadata.json`. Staleness shown in the reader comes from `fetched_at`.

Keep ingestion state in `archive-state.sqlite` with its own embedded migrations (a new `migrations/archive/` directory, following the `migrations/state/` conventions). Give `archive.sqlite` its own schema version, independent of the hymn SchemaVersion, and have the server reject a mismatched one the way it rejects an old hymn snapshot. Use transactions, prepared statements and bounded write batches. Because the server only ever opens an immutable snapshot, there is no concurrent reader on a database being written, so WAL mode and busy-timeout tuning are not needed for serving.

Write archive files atomically (temporary file + rename). The file write is the commit point: after a crash, a rerun must detect documents whose files exist but whose state row is missing or stale, and reconcile from the files. A failed or interrupted update must not destroy the last successfully archived copy. Document reconciliation and orphan cleanup. Avoid deleting data automatically when a source returns 404 or is unavailable; mark the source status and retain the archive unless the operator explicitly prunes it.

Compression may be useful for raw snapshots or large Q&A shards. Start with a simple, portable format and introduce gzip/Zstandard only when measured storage savings justify the reader and maintenance complexity. Do not compress ordinary HTML if doing so would compromise direct readability without a documented extraction path.

### 6. Source policies, crawler behavior, and security

#### 6.1 Responsible acquisition

- Make each HTTP crawl explicitly scoped by allowed domains, paths, and maximum depth/page count. Do not follow an unrestricted link graph or generate arbitrary parameter combinations.
- Respect robots.txt, applicable site terms, access restrictions, content licenses, and attribution obligations. Robots permission is not a substitute for permission under site terms or copyright. Do not bypass authentication, paywalls, CAPTCHAs, or rate limits.
- Prefer source-provided exports and versioned repositories when authorized. Do not assume that publicly accessible content may be mirrored or redistributed. Keep the archive personal/private by default; any later public hosting needs separate license review.
- Use an identifiable, configurable User-Agent and contact information if appropriate.
- Use conditional HTTP requests with `ETag` and `Last-Modified` where supported. On `304`, update check state without unnecessary re-indexing.
- Use bounded concurrency per host, request delays, timeouts, bounded retries, exponential backoff with jitter, and `Retry-After` for rate limiting and temporary unavailability.
- Normalize URLs carefully: remove fragments for fetch identity, keep meaningful query parameters, and avoid unsafe canonicalization that collapses distinct documents. Deduplicate visited URLs and prevent crawl loops.
- Persist crawl/import progress and support restart after interruption. Do not re-download unchanged content or reprocess completed input unnecessarily.

Reuse `internal/crawl` for robots.txt, per-host spacing, the destination guard, redirect limits and request budgets instead of writing a second HTTP stack. Path scope already exists (`Origin.Paths`) and extra asset hosts can be passed as additional origins. The new work is fetching non-HTML assets (images) with their own content-type allowlist and byte limits, and a crawl depth limit. Add these as opt-in options that `hymncrawl` does not enable, so hymn crawling is not weakened.

Suggested conservative initial settings, configurable per source and subject to stricter site rules: one concurrent request per host, two concurrent HTTP requests globally, the existing 5-second default inter-request delay per host (never below the existing 1-second floor), and a bounded page budget per run. Stop or slow down on repeated 429/403/503 responses. Set explicit byte limits for each response, image, decompressed payload, and archive/import run. These are starter policies, not measured throughput targets or a claim that a site permits this crawl rate.

#### 6.2 Treat all archived content as untrusted

- Prevent SSRF in command-line URL archiving, crawling, redirects, and asset downloads, by keeping every request behind the existing destination guard. Allow HTTP(S) only by default. Block loopback, link-local, private, reserved, and cloud metadata addresses, including IPv6 variants and IPv4-mapped addresses, unless the operator enables a narrowly scoped trusted local-source policy. Validate resolved destinations and redirects at connection time to mitigate DNS rebinding. Test with local fixtures via an explicit test-only override, not a weakened production default.
- Enforce source scope across redirects and asset requests. Allow additional asset hosts only through explicit configuration.
- Sanitize HTML using a strict allowlist. Remove scripts, event handlers, forms, iframes, object/embed elements, active SVG, dangerous URLs, and unsafe CSS. Treat SVG as untrusted; sanitize safely or exclude it and report the omission.
- Keep the existing CSP on all hymn routes. On `/archive/` routes add only `img-src 'self'`; do not allow inline or remote styles or scripts. Because `style-src` stays `'self'`, strip `style` attributes and `<style>` elements during sanitization and style the reader from the embedded stylesheet. Serve local assets with verified content types and `X-Content-Type-Options: nosniff`. Do not load remote resources automatically. Never render raw downloaded HTML under the trusted application origin.
- Restrict local imports and asset serving to configured roots; reject path traversal, unsafe symlinks, malicious archive paths, decompression bombs, and unsupported file types.
- Treat XML and JSON imports as untrusted input; stream them, validate schema and limits, and do not execute content or instructions embedded in documents.
- Ingestion is CLI-only: the server exposes no endpoint that submits a URL, starts a crawl or import, or changes the archive, so there is nothing to authenticate or protect against CSRF. Adding such an endpoint later needs a separate design. Do not expose the service publicly by default. Never log secrets, authorization headers, or private imported content unnecessarily.

### 7. Initial source catalog

Do not enable every source by default. Start with one small, verified documentation source and then add sources progressively. Verify acquisition methods, formats, policies, and licenses against the relevant official source before live ingestion. The URLs below are discovery starting points, not a claim that bulk scraping is permitted.

| Priority | Source | Preferred approach |
| --- | --- | --- |
| P0 | Go language and standard library — https://go.dev/doc/ | Local SDK, official source repository or documentation export |
| P0 | Java/JDK API — https://docs.oracle.com/en/java/ | Authorized, versioned Javadoc archive |
| P0 | SQLite — https://sqlite.org/docs.html | Official documentation archive or permitted local copy |
| P0 | DevDocs — https://devdocs.io/ | Import compatible locally acquired documentation data, verify underlying licenses |
| P1 | PostgreSQL — https://www.postgresql.org/docs/ | Versioned documentation archive |
| P1 | Git — https://git-scm.com/docs | Official docs or local man pages |
| P1 | GNU Emacs — https://www.gnu.org/software/emacs/manual/ | HTML manuals; Info integration can follow |
| P1 | gRPC, Gin, grpc-gateway | Official repositories and documentation, local import |
| P1 | Maven, Gradle, Linux, Docker, Podman, Kubernetes | Versioned official docs, selected local files |
| P0 | HTML, CSS, JavaScript and Web APIs (MDN) — https://developer.mozilla.org/ | The MDN-derived HTML, CSS, JavaScript and DOM sets through the DevDocs import, which are already rendered; or the official `mdn/content` repository as a local Markdown import. Verify how its Markdown macros render before choosing the repository route, and do not crawl the site. Keep MDN attribution and license |
| Last | Stack Overflow — https://stackoverflow.com/help/data-dumps | Authorized data dump, filtered offline import. Deferred until every other source and ticket is done (Milestone C) |
| P2 | Selected technical blogs and personal notes | On-demand archive or local import, subject to applicable permissions |

For Stack Overflow, start with a configurable tag allowlist such as:

```text
go, java, sql, sqlite, postgresql, mongodb, linux, bash,
emacs, git, docker, kubernetes, grpc, http, concurrency,
multithreading, maven, gradle, security, html, css, javascript
```

`javascript`, `java`, `html` and `css` are among the largest tags on the site, so they dominate the import size. Use the dry-run estimate to decide whether to keep them whole or add a minimum score for those tags.

Retain question body, question ID, tags, score, accepted-answer ID, answer IDs, full selected answer bodies, author/source attribution, timestamps, and license information as supplied. Default to retaining all answers for selected questions where practical, including non-accepted answers; optional score/answer-count limits must be explicit and visible in import metadata. Comments and revisions may be optional and must not be implied to be present. Preserve the license applicable to each record rather than assuming all historical posts have the same license.

For large XML dumps, use a streaming parser and disk-backed staging or a bounded multi-pass algorithm to join selected questions with answers, regardless of record order. Do not load the dump or all IDs into memory. Support local sample input and import progress; do not automatically download the full Stack Overflow dump. Report input size, processed/selected counts, skipped records, and archive/index disk usage.

The full dump is tens of gigabytes compressed and several times that unpacked, and staging adds more. Before a real import, the importer must offer a dry run that reports the selected question and answer counts and an estimated output size for the configured tags, and it must check that estimate plus staging space against free disk and the archive budget before writing. How the dump is distributed has changed in recent years; verify the current official acquisition route and its terms at import time and document what was used, without assuming an older route still works.

### 8. Operator interface and configuration

Commands follow the existing single-dash flag style. Flag names may be adjusted, but these capabilities are required:

```sh
arcingest import  -config archive.json -dir "$archive" -source sqlite-docs -path /data/import/sqlite-docs
arcingest archive -config archive.json -dir "$archive" https://example.org/technical-article
arcingest crawl   -config archive.json -dir "$archive" -source example-http-docs -max-pages 100
arcingest import  -config archive.json -dir "$archive" -source stackoverflow -path /data/import/stackoverflow
arcingest status  -dir "$archive"
arcindex  -dir "$archive" -out "$archive/archive-new.sqlite"
hymnserve -index "$data/search.sqlite" -archive-index "$archive/archive.sqlite" -archive-dir "$archive"
```

`arcindex` is also the offline reindex: like `hymnindex`, it never overwrites an existing file, so build to a new name, stop the server, move it into place and restart. Searching is done through the server's `/archive/` page; a search CLI is optional.

Serve the archive search page and reader from `internal/web` as server-rendered pages under `/archive/` (section 2.2), reusing the embedded stylesheet and templates approach. An archive JSON API is optional; if added, it lives under `/archive/` and returns stable document IDs and local reader URLs. Search/read requests must not launch crawls, run LLMs, or block on external requests.

Archive configuration is a separate strict JSON file, validated like `config/sources.json` (exact field names, unknown fields rejected). Example shape for `config/archive.example.json`:

```json
{
  "archive": {
    "max_total_bytes": 53687091200,
    "max_response_bytes": 8388608,
    "max_asset_bytes": 10485760,
    "min_free_disk_bytes": 5368709120
  },
  "sources": [
    {
      "id": "local-example-docs",
      "collection": "docs",
      "type": "local_html",
      "enabled": true,
      "root": "/data/import/example-docs",
      "version": "operator-specified",
      "content": ["main"]
    },
    {
      "id": "example-http-docs",
      "collection": "docs",
      "type": "http",
      "enabled": false,
      "user_agent": "msearch/0.1",
      "origin": "https://example.org",
      "seeds": ["https://example.org/docs/"],
      "follow": "^/docs/",
      "pages": "^/docs/.+",
      "content": ["main"],
      "asset_hosts": [],
      "max_pages": 100,
      "max_depth": 4
    }
  ]
}
```

HTTP sources keep the existing one-HTTPS-`origin`-per-source rule and reuse the existing field names and meanings from `config/sources.json` (`seeds`, `sitemaps`, `sitemap_urls`, `pages`, `follow`, `skip`, `max_pages`, `content`, `exclude`, `title`, `asset_hosts`) instead of inventing parallel ones. `max_depth` is the only new scope field. Reuse the validation code where practical without changing hymn config behavior. The archive directory is given on the command line, not in the config.

The 50 GiB example is an initial configurable archive budget, not a measured size estimate. Account for archive, index, temporary import files, and backup headroom separately. Stop ingestion safely before exhausting disk space; preserve existing read/search availability. Do not silently delete data to satisfy quotas.

Provide an operator-visible ingestion report: fetched, unchanged, archived, partial, skipped, failed, bytes stored, duration, and last successful run. Include bounded logs and progress information without requiring a monitoring stack.

### 9. Scheduling, backups, and operational behavior

- Run ingestion manually or as a bounded job from a systemd timer or cron on the homelab; do not require a new resident crawler service and do not use the GitHub Actions workflow.
- Ensure overlapping ingestion runs cannot corrupt state or trigger duplicate crawling: a second `arcingest` or `arcindex` on the same archive directory must fail fast with a clear message. Serving reads only the immutable snapshot and atomically written files, so it stays available during ingestion; keep ingestion CPU, memory and I/O bounded so it stays responsive too.
- Treat documentation as versioned snapshots where appropriate. Weekly or release-triggered refreshes are sufficient initial suggestions for many sources; Stack Overflow dumps and large archives can be refreshed manually or quarterly when appropriate. Keep schedules configurable and subject to source policies. Do not alter current hymn scheduling unless necessary.
- Archive ingestion, indexing and data stay on the homelab. Do not add archive steps to `.github/workflows/crawl.yml` or `.github/scripts/publish-index.sh`, do not upload archive content, snapshots or state as release assets, workflow artifacts or Actions caches (the existing release and cache are public), and do not commit archived content or the real archive config to Git. The only CI change allowed is that `.github/workflows/test.yml` also runs the new packages' tests, which use invented fixtures.
- Provide backup and restore instructions for the archive files, assets and archive config. Those three are sufficient: after a restore, `arcindex` rebuilds `archive.sqlite`, and a lost `archive-state.sqlite` only costs re-checking sources. Back up while no `arcingest` run is active.
- `arcindex` is the offline recovery path. It rebuilds from archive files and metadata only, without Internet, into a new file; a failed rebuild leaves the snapshot in use untouched.
- Recommend at least one backup on a separate physical device. No cloud service is required to restore the archive.

### 10. Acceptance criteria and test plan

Use deterministic local fixtures and temporary directories/databases. Tests must not depend on external services or download real datasets. Fixtures must be invented content that copies a source's markup or format; never commit real documentation pages, Stack Overflow posts or other downloaded content. Follow the project's existing test framework and add regression tests for the current hymn behavior. Each row below belongs to the ticket in section 11 that implements it.

| Test | Required outcome |
| --- | --- |
| Existing hymn search | Existing search results, API/UI behavior, and persisted data remain compatible; `hymnserve` without archive flags behaves as before; the hymn SchemaVersion and `migrations/state/` are unchanged; `/search` JSON returns hymn results only |
| Database isolation | Ingestion and `arcindex` never open `state.sqlite` or `search.sqlite` for writing; a missing or invalid `archive.sqlite` leaves hymn search and `/readyz` working |
| Full-page archive | Complete fixture content, code, tables, headings, and attribution survive extraction and can be read locally |
| Asset preservation | An archived image is served locally, duplicate bytes are not stored repeatedly, missing assets are reported |
| Offline reading | With outbound networking disabled and origin unavailable, search and full-document reading still work, with no CDN or remote asset requests |
| Local links | Relative links, anchors, and links to later-imported documents resolve appropriately; unarchived links are distinguishable |
| Full-text search | Title/body/code queries, collection and source filters, punctuation cases, ranking, and pagination behave as documented |
| Conditional refresh | An unchanged page does not duplicate documents or assets; modified content updates successfully; failed update retains previous content |
| Version isolation | Different documentation versions remain individually discoverable and readable |
| Import | HTML/Markdown fixtures import successfully; implemented DevDocs/Stack Overflow adapters pass format-specific fixtures, including non-accepted answers and out-of-order answer records |
| Responsible crawl | Scope restrictions, robots policy, rate limits, retries, page limits, and cancellation are enforced |
| Security | SSRF/redirect checks, traversal attempts, malicious HTML, active SVG, and oversized input are rejected or sanitized as designed |
| Interruption and restart | An interrupted job can resume or rerun idempotently without corrupting archives/indexes |
| Disk quota | Ingestion halts safely at configured limits, preserves old content, and reports the reason |
| Rebuild/restore | A new index rebuilt from copied archive files returns equivalent logical results and works without Internet |
| Concurrent use | Search/read remain functional during bounded ingestion; a second ingestion or index build on the same archive directory fails fast; no unbounded goroutines or memory growth |

Run the applicable existing build and tests, formatting, static checks, and race detection where supported (e.g., `go test ./...`, `go vet ./...`, `go test -race ./...`). Check actual project build tags and SQLite driver requirements first. If a check cannot run, state the exact command and blocker.

Record representative resource measurements for a small fixture workload (document count/size, peak memory if available, ingestion duration, index size, and basic query latency). Do not invent performance results or declare hardware capacity without measurement. Large-dump testing is operator-approved follow-up work.

### 11. Implementation milestones

Each numbered item is one ticket: one branch, one pull request, production code and its tests, done fully before the next starts. Every ticket must leave hymn behavior unchanged and the full test suite green.

**Milestone A — Core offline archive (first usable release after A4)**

- **A1 — Archive config and store.** Strict JSON archive config and validation; archive directory layout; atomic document and sidecar-metadata writes; stable document IDs; `archive-state.sqlite` with `migrations/archive/`; run lock; disk-quota and free-space checks.
- **A2a — Local HTML/Markdown import.** `arcingest` binary (Makefile and Containerfile wiring) with `arcingest import` for local trees: content selectors with generic fallback, sanitization, plain-text generation, idempotent rerun, last-good preservation, ingestion report and `arcingest status`.
- **A2b — Local image assets.** Local image assets deduplicated by SHA-256 through the store's limit checks, `src` rewriting, missing assets reported. Runs in parallel with A3 after A2a; A4 needs both (split agreed with the owner, 2026-12-15).
- **A3 — Archive index and search.** `arcindex` binary (Makefile and Containerfile wiring) building a read-only `archive.sqlite` from archive files only; measured rebuild time and snapshot size; tokenizer choice backed by the punctuation tests; ranking weights; collection, source and version filters; snippets; pagination and archive query limits.
- **A4 — Reader and web integration.** `hymnserve -archive-index -archive-dir`; `/archive/` search page, document reader and asset route; read-time link resolution and unarchived-link state; archive CSP; README (setup, import, offline verification, backup, restore).
- **A5 — Single-URL archiving.** `arcingest archive <url>` on the existing fetcher: opt-in asset fetching with type and size limits, `asset_hosts`, conditional requests, failed update keeps the last good copy, SSRF and redirect tests.
- **A6 — Scoped crawling.** `arcingest crawl`: seeds and sitemaps, path-prefix scope, depth and page budgets, resume after interruption, refresh policy.

**Milestone B — DevDocs import**

- **B1 — DevDocs adapter** for a documented, pinned input format, with invented fixtures.
- **B2 — DevDocs dataset documentation:** how to acquire the data lawfully (route verified at the time of writing) and the license of each documentation set used.

**Milestone C — Stack Overflow (deferred to last)**

Do not start this milestone until Milestones A and B are finished, the documentation sources are loaded, and the owner confirms it is still wanted. By then the A3 measurements and real disk usage are known.

- **C1 — Stack Overflow importer:** streaming dump import with configurable tags, answer relationships, attribution, sharded portable storage, restartable processing, and the dry-run size estimate from section 7.
- **C2 — Stack Overflow dataset documentation:** how to acquire the dump lawfully (route verified at the time of writing) and how to estimate storage from a sample before the full import.

**Optional future extensions (unscheduled)**

- Git synchronization, man/Info pages, Org-mode notes, Kiwix/ZIM adapter, Emacs integration, saved-document tagging, and more source-specific extractors.
- Optional version history, content compression, advanced ranking, or archive export improvements, only when a concrete need exists.

Work through Milestone A in order, then Milestone B where feasible without external dataset downloads. Milestone C waits for the owner's go-ahead. Do not let optional work delay the core. If a ticket cannot be finished, record what is incomplete with a reproducible reason and the smallest next step, and stop there instead of starting the next ticket on top of it.

### 12. Final deliverables expected from the coding agent

- Working repository changes, not just design documentation or pseudocode.
- Safe migrations/configuration changes and preserved hymn functionality.
- Automated tests and fixture datasets for implemented functionality.
- Updated operator documentation and example configuration with sources disabled until intentionally enabled.
- A concise report per ticket listing changes, tests actually executed and their results, measurements actually obtained, migration/rollback instructions, compatibility considerations, and any unfinished work or blockers.

## Definition of success

Disconnect the homelab from the Internet. On a machine with no AI provider credentials, launch the locally installed msearch. Search for a Go API, a Java error, or an archived technical article, open the result, read its complete saved content including available examples and local diagrams, and follow archived references without external requests. Restore the archive onto another machine and rebuild the search index without accessing the original websites. Existing hymn search still works.

**msearch must preserve knowledge, not merely point to it. The system should remain useful when the Internet, AI services, and even the original msearch search index are unavailable.**

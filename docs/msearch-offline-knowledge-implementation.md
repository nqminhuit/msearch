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
- Prefer standard Go libraries and small, well-maintained dependencies. Avoid unnecessary abstractions and framework migrations.
- The serving process must not depend on the crawler, GitHub Actions, or Internet connectivity.
- Use official downloadable archives, repositories, or approved data dumps instead of crawling when available and appropriate.

The actual repository structure, current schemas, storage layout, deployment scripts, and available disk capacity are not supplied in this brief. Inspect them before choosing implementation details. Do not assume the illustrative interfaces or paths below already exist.

### 3. Repository discovery and implementation strategy

Before modifying code:

1. Read the repository's agent instructions, README, configuration, tests, migrations, and deployment workflows.
2. Identify the existing crawler, source adapters, SQLite integration, FTS5 support, search API, UI, scheduled jobs, and data publication process.
3. Establish the current test baseline and identify how to preserve backward compatibility.
4. Decide the smallest additive change that meets the requirements. Reuse existing code; do not redesign msearch merely to match this document.
5. Document the chosen design and any deviations in a short implementation note, then implement it. Do not stop after producing a plan.

Keep commits or changes logically separated. Never perform destructive database migrations, download multi-gigabyte archives, or crawl production websites during automated tests. Use local fixtures and explicit operator approval for substantial data acquisition. Do not deploy automatically unless separately authorized.

### 4. Functional requirements

#### 4.1 Collections and sources

Support at least these logical collections, retaining existing names if different:

| Collection | Purpose |
| --- | --- |
| `hymns` | Existing Catholic hymn search; no behavior regression |
| `docs` | Official language, library, framework, and tool documentation |
| `qa` | Technical questions and answers, initially Stack Overflow imports |
| `articles` | Individually saved technical articles and blog posts |
| `notes` | Optional local Markdown or Org-mode knowledge base |

A collection can contain multiple independently configured sources. A source defines its type, allowed scope, attribution, version information, refresh policy, and resource limits. Support enabling or disabling sources without deleting their previously archived content.

Use logical collection separation as the baseline. Separate physical SQLite databases only if that fits the existing architecture or provides a concrete operational benefit. Do not force a database-per-collection migration.

#### 4.2 Ingestion methods

Implement a shared ingestion contract and a common normalization/indexing pipeline. Reuse it across these acquisition methods:

- **HTTP page archiving:** fetch a specific URL and preserve its complete meaningful content.
- **Scoped HTTP crawling:** discover permitted pages from explicit seeds, sitemaps, or links, and archive them under configured host/path restrictions.
- **Local documentation import:** ingest HTML and Markdown trees, including local assets and relative links. Accept files extracted from official documentation archives; direct archive unpacking is optional.
- **DevDocs import:** import locally acquired, compatible DevDocs documentation data and metadata without writing a separate crawler for each technology. Inspect the actual input format and license before implementing; pin or document supported formats.
- **Stack Overflow import:** stream a legally acquired Stack Exchange data dump, filter questions by configured tags, and associate questions with their answers. Do not implement mass HTTP scraping of Stack Overflow.

The first usable release should include HTTP archiving/crawling, local documentation import, full-content search and offline reading. Implement the DevDocs and Stack Overflow importers as the next incremental milestone using the same core. If source-format fixtures or necessary inputs are unavailable, finish the core, document the exact blocker and the remaining adapter work, and do not pretend the adapter is complete.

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

Resolve links at read time from stable document identities or maintain a rebuildable link mapping so that later imports can make previously external links local without re-crawling every page. Preserve the canonical original targets in the archive.

#### 4.5 Search

Use the existing search mechanism where possible, extending SQLite FTS5 for full-text technical search. Requirements:

- Search titles, headings, body text, and code; support queries for API names, error messages, and command names.
- Filter by collection, source, and version where available. Keep hymn search behavior intact.
- Rank exact or strong title matches above general body matches; use BM25 or the current ranking mechanism with documented weights.
- Return useful snippets and a local reader link, along with source and version metadata.
- Treat ordinary user queries safely; escape or parse FTS syntax intentionally, bind SQL parameters, and return useful errors rather than exposing raw database failures.
- Test technical tokens containing punctuation (e.g., `context.WithCancel`, `ConcurrentModificationException`, `go.mod`, `git reset --hard`, `C++`). FTS5 tokenizers do not necessarily preserve symbols. Use tested exact-match or identifier-search fallbacks if needed rather than promising exact symbol support automatically.
- Provide bounded pagination, query length limits, and sensible result limits.

Do not require embeddings, an LLM reranker, or an Internet search fallback. A single search box with collection filters is sufficient; complex federated ranking can be deferred.

### 5. Storage and portability

SQLite is the search and metadata store, not the only recoverable copy of the knowledge archive.

Suggested layout (adapt to existing msearch paths):

```text
<data-dir>/
  archives/
    docs/<source>/<document-id>/
      content.html
      metadata.json
    qa/<source>/...
    articles/<source>/...
  assets/<sha256-prefix>/<sha256>.<ext>
  indexes/
    msearch.db
  state/
    ingestion checkpoints and manifests
  backups/                         # optional; may be external
```

Do not move or rewrite the existing hymn data to fit this layout unless required and covered by a safe migration. Use stable IDs that include collection/source identity, source-native document ID or canonical URL, and version when relevant. Do not merge different documentation versions simply because they have the same title or body. Deduplicate identical assets and, where practical, identical payloads by SHA-256 while retaining separate logical records and provenance.

Store enough metadata with each archived document to reconstruct the search index without downloading any content. A manifest or sidecar metadata file must remain sufficient if the SQLite index is lost. For large Q&A imports, portable sharded JSONL or another documented open format is acceptable in place of millions of tiny files; support a practical way to read or export individual records without msearch. Keep code and images intact during import/export.

Illustrative document metadata (not a mandatory SQL schema):

| Field | Meaning |
| --- | --- |
| `id` | Stable local document identity |
| `collection`, `source_id` | Ownership and logical grouping |
| `source_document_id`, `canonical_url` | Original source identity, if known |
| `title`, `version`, `language` | Search and display metadata |
| `authors`, `license`, `attribution` | Preserve source-supplied provenance and license URLs |
| `published_at`, `updated_at` | Original timestamps, nullable |
| `fetched_at`, `last_checked_at` | Local archive and refresh timestamps |
| `content_hash`, `archive_path` | Integrity and portable content location |
| `etag`, `last_modified` | HTTP cache validators when available |
| `status` | Complete, partial, stale, failed, etc. as appropriate |

Store relationship/asset mappings and ingestion state separately where appropriate. Maintain schema versions. Use SQLite transactions, prepared statements, bounded write batches, and an appropriate busy timeout; evaluate WAL mode against the existing deployment and backup strategy. Ensure metadata and FTS indexes remain consistent and rebuildable.

Write archive files atomically (temporary file + rename); design recovery for a crash between filesystem writes and SQLite transactions. A failed or interrupted update must not destroy the last successfully archived copy. Document reconciliation and orphan cleanup. Avoid deleting data automatically when a source returns 404 or is unavailable; mark the source status and retain the archive unless the operator explicitly prunes it.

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

Suggested conservative initial settings, configurable per source and subject to stricter site rules: one concurrent request per host, two concurrent HTTP requests globally, a minimum 2-second inter-request delay per host, and a bounded page budget per run. Stop or slow down on repeated 429/403/503 responses. Set explicit byte limits for each response, image, decompressed payload, and archive/import run. These are starter policies, not measured throughput targets or a claim that a site permits this crawl rate.

#### 6.2 Treat all archived content as untrusted

- Prevent SSRF in URL submission, crawling, redirects, and asset downloads. Allow HTTP(S) only by default. Block loopback, link-local, private, reserved, and cloud metadata addresses, including IPv6 variants and IPv4-mapped addresses, unless the operator enables a narrowly scoped trusted local-source policy. Validate resolved destinations and redirects at connection time to mitigate DNS rebinding. Test with local fixtures via an explicit test-only override, not a weakened production default.
- Enforce source scope across redirects and asset requests. Allow additional asset hosts only through explicit configuration.
- Sanitize HTML using a strict allowlist. Remove scripts, event handlers, forms, iframes, object/embed elements, active SVG, dangerous URLs, and unsafe CSS. Treat SVG as untrusted; sanitize safely or exclude it and report the omission.
- Apply an appropriate Content Security Policy to archive reader pages and serve local assets with verified content types and `X-Content-Type-Options: nosniff`. Do not load remote resources automatically. Never render raw downloaded HTML under the trusted application origin.
- Restrict local imports and asset serving to configured roots; reject path traversal, unsafe symlinks, malicious archive paths, decompression bombs, and unsupported file types.
- Treat XML and JSON imports as untrusted input; stream them, validate schema and limits, and do not execute content or instructions embedded in documents.
- Keep archive management endpoints private or authenticated, with CSRF protection where applicable. Do not expose the service publicly by default. Never log secrets, authorization headers, or private imported content unnecessarily.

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
| P1 | MDN — https://developer.mozilla.org/ | Official content repository, selected topics and attribution |
| P1 | Stack Overflow — https://stackoverflow.com/help/data-dumps | Authorized data dump, filtered offline import |
| P2 | Selected technical blogs and personal notes | On-demand archive or local import, subject to applicable permissions |

For Stack Overflow, start with a configurable tag allowlist such as:

```text
go, java, sql, sqlite, postgresql, mongodb, linux, bash,
emacs, git, docker, kubernetes, grpc, http, concurrency,
multithreading, maven, gradle, security
```

Retain question body, question ID, tags, score, accepted-answer ID, answer IDs, full selected answer bodies, author/source attribution, timestamps, and license information as supplied. Default to retaining all answers for selected questions where practical, including non-accepted answers; optional score/answer-count limits must be explicit and visible in import metadata. Comments and revisions may be optional and must not be implied to be present. Preserve the license applicable to each record rather than assuming all historical posts have the same license.

For large XML dumps, use a streaming parser and disk-backed staging or a bounded multi-pass algorithm to join selected questions with answers, regardless of record order. Do not load the dump or all IDs into memory. Support local sample input and import progress; do not automatically download the full Stack Overflow dump. Report input size, processed/selected counts, skipped records, and archive/index disk usage.

### 8. Operator interface and configuration

Adapt to existing CLI/API conventions. The following command names are illustrative, but equivalent capabilities are required:

```sh
msearch archive https://example.org/technical-article
msearch crawl --source go-docs --max-pages 100
msearch import --source sqlite-docs --path /data/import/sqlite-docs
msearch import --source stackoverflow --path /data/import/stackoverflow
msearch search --collection docs 'context.WithCancel'
msearch reindex --collection docs
msearch status
```

Support the existing UI or an equivalent local search page and document reader. Prefer a small server-rendered interface if no suitable UI exists. A new API should follow the project's naming conventions and return stable document IDs and local reader URLs. Search/read requests must not launch crawls, run LLMs, or block on external requests.

Example configuration shape (illustrative YAML; use the existing format instead if different):

```yaml
archive:
  enabled: true
  data_dir: /var/lib/msearch/archive
  max_total_bytes: 53687091200  # 50 GiB example; operator configurable
  max_response_bytes: 8388608
  max_asset_bytes: 10485760
  min_free_disk_bytes: 5368709120
  preserve_last_good: true
crawler:
  max_concurrency: 2
  per_host_concurrency: 1
  min_host_delay: 2s
  request_timeout: 30s
sources:
  - id: local-go-docs
    collection: docs
    type: local_html
    enabled: true
    root: /data/import/go-docs
    version: operator-specified
  - id: example-http-docs
    collection: docs
    type: http
    enabled: false
    seeds: [https://example.org/docs/]
    allowed_hosts: [example.org]
    allowed_path_prefixes: [/docs/]
    max_pages_per_run: 100
    max_depth: 4
```

The 50 GiB example is an initial configurable archive budget, not a measured size estimate. Account for archive, index, temporary import files, and backup headroom separately. Stop ingestion safely before exhausting disk space; preserve existing read/search availability. Do not silently delete data to satisfy quotas.

Provide an operator-visible ingestion report: fetched, unchanged, archived, partial, skipped, failed, bytes stored, duration, and last successful run. Include bounded logs and progress information without requiring a monitoring stack.

### 9. Scheduling, backups, and operational behavior

- Run ingestion manually or as a bounded job. Reuse existing scheduled workflows or systemd timers where appropriate; do not require a new resident crawler service.
- Ensure overlapping ingestion runs cannot corrupt state or trigger duplicate crawling. Keep serving responsive while ingestion runs; use bounded jobs, batches, and concurrency.
- Treat documentation as versioned snapshots where appropriate. Weekly or release-triggered refreshes are sufficient initial suggestions for many sources; Stack Overflow dumps and large archives can be refreshed manually or quarterly when appropriate. Keep schedules configurable and subject to source policies. Do not alter current hymn scheduling unless necessary.
- GitHub Actions may produce archive/index artifacts or incremental snapshots if the existing workflow uses them, but never publish private notes or restricted content, commit large generated dumps to Git, or assume unlimited CI storage. Validate artifact integrity before importing. The local deployment must serve content without CI.
- Provide backup and restore instructions for the portable archive, assets, source configuration, and SQLite database. Use SQLite's supported consistent-backup mechanism or a coordinated stopped-writer snapshot, not an arbitrary copy of an active WAL database. Coordinate database and archive consistency, or document reindexing after restore.
- Provide an offline `reindex` or equivalent recovery path. Rebuild from archive and metadata only, without Internet. Build into a separate index or use a safe transactional mechanism; failed rebuilds must leave the working index available.
- Recommend at least one backup on a separate physical device. No cloud service is required to restore the archive.

### 10. Acceptance criteria and test plan

Use deterministic local fixtures and temporary directories/databases. Tests must not depend on external services or download real datasets. Follow the project's existing test framework and add regression tests for the current hymn behavior.

| Test | Required outcome |
| --- | --- |
| Existing hymn search | Existing search results, API/UI behavior, and persisted data remain compatible |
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
| Concurrent use | Search/read remain functional during bounded ingestion; no unbounded goroutines or memory growth |

Run the applicable existing build and tests, formatting, static checks, and race detection where supported (e.g., `go test ./...`, `go vet ./...`, `go test -race ./...`). Check actual project build tags and SQLite driver requirements first. If a check cannot run, state the exact command and blocker.

Record representative resource measurements for a small fixture workload (document count/size, peak memory if available, ingestion duration, index size, and basic query latency). Do not invent performance results or declare hardware capacity without measurement. Large-dump testing is operator-approved follow-up work.

### 11. Implementation milestones

**Milestone A — Core offline archive (first usable release)**

- Backward-compatible collection/source model and configuration.
- Scoped HTTP archiver/crawler and local HTML/Markdown importer.
- Sanitized full-content archive, assets, metadata, and local reader.
- FTS5 technical search, filters, and local result links.
- Bounded resource usage, safe refresh, portable storage, offline reindex, and regression/security tests.
- README with setup, ingestion, offline verification, backup, and restore instructions.

**Milestone B — Bulk developer knowledge import**

- DevDocs adapter for a documented input format.
- Stack Overflow streaming dump importer with configurable tags, answer relationships, and attribution.
- Import reports, incremental/restartable processing where practical, and tests with small fixtures.
- Document how to acquire datasets lawfully and estimate storage using a sample before large imports.

**Milestone C — Optional future extensions**

- Git synchronization, man/Info pages, Org-mode notes, Kiwix/ZIM adapter, Emacs integration, saved-document tagging, and more source-specific extractors.
- Optional version history, content compression, advanced ranking, or archive export improvements, only when a concrete need exists.

Implement Milestone A and proceed to Milestone B where feasible without external dataset downloads. Do not let optional work delay the core. If any required feature remains incomplete, record it explicitly with a reproducible reason and the smallest next step.

### 12. Final deliverables expected from the coding agent

- Working repository changes, not just design documentation or pseudocode.
- Safe migrations/configuration changes and preserved hymn functionality.
- Automated tests and fixture datasets for implemented functionality.
- Updated operator documentation and example configuration with sources disabled until intentionally enabled.
- A concise final report listing changes, tests actually executed and their results, measurements actually obtained, migration/rollback instructions, compatibility considerations, and any unfinished work or blockers.

## Definition of success

Disconnect the homelab from the Internet. On a machine with no AI provider credentials, launch the locally installed msearch. Search for a Go API, a Java error, or an archived technical article, open the result, read its complete saved content including available examples and local diagrams, and follow archived references without external requests. Restore the archive onto another machine and rebuild the search index without accessing the original websites. Existing hymn search still works.

**msearch must preserve knowledge, not merely point to it. The system should remain useful when the Internet, AI services, and even the original msearch search index are unavailable.**

# msearch offline archive: tasks

This is the working checklist for the offline knowledge archive. The full requirements are in [msearch-offline-knowledge-implementation.md](msearch-offline-knowledge-implementation.md) (called "the brief" below); this file only says what to do next and in what order.

## How to use this file

- Start here. Before working on any ticket, read the brief's sections 2.1 (repository facts) and 2.2 (settled decisions), then the brief sections the ticket names. Where this file and the brief disagree, the brief wins; fix this file.
- Do the tickets top to bottom. Start a ticket only when the tickets it needs are merged.
- Tick the box when the ticket's pull request is merged, and write the PR number next to it.
- "You" steps are things the owner does by hand (downloads, real imports, decisions). Agents never do them.
- If a ticket turns out wrong or too big, fix this file and the brief first, then continue.

## Rules for every ticket

- One ticket is one branch and one pull request, based on `master`. Branch names are given below.
- Production code goes to stacea, then tests to chacea on the same branch, then two review rounds (see the global CLAUDE.md).
- Hymn behavior must not change: no edits to `migrations/state/`, the hymn SchemaVersion, `crawl.yml`, `publish-index.sh`, or the `/` and `/search` responses.
- Fixtures are invented content only. No real documentation pages or downloaded data in the repository.
- No new dependency except `bluemonday` and `goldmark` without asking the owner.
- Before merge: `make fmt-check vet test test-race build` passes.

## Where we are

- [x] Brief reviewed and committed.
- [ ] **Next: You: load the first real sources** (then A5; DevDocs data any time for B1).

## Milestone A: core archive

The archive is usable for real after A4.

### [x] A1: archive config and store (#35)

- **Branch:** `feat/archive-config-store`
- **Goal:** the foundation everything else writes to. No binary yet.
- **Build:**
  - Strict JSON archive config and validation (brief §8), with `config/archive.example.json` holding invented sources.
  - Archive directory layout, stable document IDs, and atomic writes of `content.html` plus `metadata.json` (brief §5).
  - `archive-state.sqlite` with its own migrations in `migrations/archive/`.
  - A run lock so a second writer on the same archive directory fails fast.
  - Disk checks: archive budget and minimum free space; stop safely and report why.
- **Done when:** a test can write a document, read it back from files alone, survive a simulated crash between the file write and the state write, and be refused when the quota is exceeded. Nothing opens `state.sqlite` or `search.sqlite`.

### [x] A2a: local HTML and Markdown import (#36)

A2 was split into A2a and A2b (minh, 2026-12-15). After A2a merges, A2b and A3 run in parallel; A4 needs both.

- **Branch:** `feat/archive-local-import`
- **Needs:** A1.
- **Goal:** turn a folder of documentation into archived documents.
- **Build:**
  - New `arcingest` binary with `import` and `status`, wired into the Makefile and Containerfile.
  - Extraction with content selectors and a generic fallback; an empty or clearly incomplete extraction is a reported failure that keeps the last good copy.
  - Sanitized HTML (strict allowlist; scripts, forms, iframes, inline styles and active SVG removed) and a plain-text version that keeps headings and code (brief §4.3, §6.2).
  - Local `<img>` kept with its authored relative `src`; remote, `data:` and inline-SVG images dropped, and the document marked partial with a warning.
  - Path safety: stay inside the configured root, reject traversal, unsafe symlinks and special files.
  - Rerunning an import changes nothing if the input is unchanged. An ingestion report is printed and stored (migration `0002`).
- **Done when:** importing the invented HTML and Markdown fixtures twice gives the same archive, with code blocks, tables, headings and attribution intact, and the malicious-HTML fixtures come out clean.

### [x] A2b: local image assets (#38)

- **Branch:** `feat/archive-assets`
- **Needs:** A2a. Runs in parallel with A3.
- **Goal:** archived documents keep their local images.
- **Build:**
  - A store method that writes assets under the archive limits, deduplicated by SHA-256 under `assets/`.
  - Local images copied as assets and their `src` rewritten; `srcset` and lazy-loading attributes handled; missing assets mark the document partial and are reported.
  - Asset paths use A2a's root handling (same path safety).
- **Done when:** importing the invented fixtures twice stores each image once, shared images are deduplicated, a missing image is reported, and a quota-exceeding asset is refused with nothing written.

### [x] A3: archive index and search (#37)

- **Branch:** `feat/archive-index-search`
- **Needs:** A2a. Runs in parallel with A2b.
- **Goal:** build a searchable snapshot from the archive files.
- **Build:**
  - New `arcindex` binary, wired into the Makefile and Containerfile. It reads archive files only, writes a new read-only `archive.sqlite`, and never overwrites a file.
  - Archive search package: title, headings, body and code; filters by collection, source and version; ranking with documented weights; snippets; pagination; archive query limits (500 characters, 32 words).
  - Tokenizer chosen from tests, not copied from the hymn index. The test queries are `context.WithCancel`, `ConcurrentModificationException`, `go.mod`, `git reset --hard` and `C++` (brief §4.5).
  - A measurement of rebuild time and snapshot size for a fixture workload, reported in the PR.
- **Done when:** deleting `archive.sqlite` and `archive-state.sqlite` and rerunning `arcindex` gives the same search results, and every punctuation query finds its fixture document.

### [x] A4: reader and web integration (#39)

- **Branch:** `feat/archive-reader`
- **Needs:** A2b and A3.
- **Goal:** search and read the archive in the browser. This is the first usable release.
- **Build:**
  - `hymnserve` flags `-archive-index` and `-archive-dir`; without them it behaves exactly as today.
  - Routes `/archive/` (search), `/archive/doc/<id>` (reader) and `/archive/asset/<sha256>`.
  - Reader page: title, source, version, archived date, license and attribution, partial status, and a labelled link to the original (text "Tệp gốc: <path>" for local imports). Stale status moved to A6 (minh, 2026-12-15).
  - Links resolved at read time: archived targets become local links, others are shown as external or unarchived. Nothing is ever fetched while reading or searching.
  - Archive CSP (existing policy plus `img-src 'self'`); assets served with verified content types.
  - README: setup, import, offline check, backup and restore.
- **Done when:** with networking off, the fixture archive can be searched and read with working local links and images; a missing or broken `archive.sqlite` gives 503 on `/archive/` while hymn search and `/readyz` still work; the hymn regression tests pass unchanged.

### [ ] You: load the first real sources

- Download the official documentation archives for Go, SQLite, PostgreSQL, Git and the JDK API onto the homelab (brief §7).
- Write the real archive config outside the repository.
- Run `arcingest import` for each, then `arcindex`, then restart `hymnserve` with the archive flags.
- Note the real numbers: document count, disk used, import time, rebuild time, and how search feels.
- Decide: do B1 (DevDocs, which brings the HTML, CSS and JavaScript docs) before A5 and A6, or keep the order below.

### [ ] A5: single-URL archiving

- **Branch:** `feat/archive-url`
- **Needs:** A4.
- **Goal:** save one article from the web with `arcingest archive <url>`.
- **Build:**
  - Fetch through the existing `internal/crawl` fetcher (robots, spacing, destination guard, redirect limit).
  - Opt-in image fetching with a content-type allowlist and byte limits, and `asset_hosts` for images on other hosts. `hymncrawl` does not enable any of it.
  - Conditional requests with `ETag` and `Last-Modified`; a 304 updates the state database only.
  - A failed or incomplete update keeps the last good copy.
  - Resolve absolute links in archived pages by `canonical_url` at read time, so links to archived URLs become local (deferred from A4). This needs an index on `canonical_url` in `archive.sqlite` and a `SchemaVersion` bump.
- **Done when:** against a loopback fixture server, an article with an image is archived once, an unchanged recheck stores nothing new, a changed page updates, a failed fetch keeps the old copy, and the SSRF and redirect tests are refused.

### [ ] A6: scoped crawling

- **Branch:** `feat/archive-crawl`
- **Needs:** A5.
- **Goal:** archive a documentation site that has no downloadable archive, with `arcingest crawl`.
- **Build:**
  - Discovery from seeds and sitemaps, scoped by `pages`, `follow`, `skip`, `max_pages` and the new `max_depth`.
  - Resume after interruption without refetching finished pages.
  - Refresh policy per source; a 404 or an unavailable site marks status and deletes nothing.
  - Stale status on the reader page, based on the refresh bookkeeping (moved here from A4: an unchanged re-import keeps the old `fetched_at`, so a fixed age threshold would mark local docs stale forever).
- **Done when:** a loopback fixture site is crawled within its scope and budgets, an interrupted run resumes cleanly, and robots, spacing and page limits are shown to hold.

## Milestone B: DevDocs

### [ ] You: get DevDocs data

- Acquire the DevDocs documentation data locally and check the license of each set you want (HTML, CSS, JavaScript and DOM at least).
- Give the agent a description of the on-disk format, or a small invented sample in the same shape.

### [ ] B1: DevDocs adapter

- **Branch:** `feat/archive-devdocs`
- **Needs:** A4 (A5 and A6 are not required).
- **Goal:** import DevDocs documentation sets through the same pipeline as A2a and A2b.
- **Build:** an `arcingest import` source type for a documented, pinned DevDocs format, keeping each set's version, attribution and license.
- **Done when:** invented fixtures in the DevDocs format import, index and read correctly, and two versions of the same set stay separate.

### [ ] B2: DevDocs documentation

- **Branch:** `docs/archive-devdocs`
- **Needs:** B1.
- **Build:** README section on how to acquire the data lawfully, which format versions are supported, and the licenses involved.

### [ ] You: load DevDocs and review

- Import the sets you want, rebuild the index, and check the HTML, CSS and JavaScript docs offline.
- Run the "definition of success" test from the end of the brief: disconnect the Internet, search, read, follow links.
- Back up the archive to a separate physical disk and test a restore plus `arcindex` on another machine.

## Milestone C: Stack Overflow (last, needs your go-ahead)

Do not start until everything above is done and the owner confirms it is still wanted. Expect a large disk cost: estimated 80–130 GB stored with the current tag list, plus about 100 GB temporary. These are estimates, not measurements.

### [ ] You: decide and prepare

- Check free disk on the homelab against the estimate.
- Decide the tag list and whether the largest tags (`javascript`, `java`, `html`, `css`) get a minimum score.
- Verify the current official way to obtain the dump and its terms, then download it.

### [ ] C1: Stack Overflow importer

- **Branch:** `feat/archive-stackoverflow`
- **Build:**
  - Streaming import of the dump with a tag allowlist, joining questions to all their answers regardless of record order, without loading the dump or all IDs into memory.
  - Sharded, portable storage instead of millions of small files, with per-record license and attribution.
  - Restartable processing, a progress report, and a dry run that estimates output size and checks it against free disk and the archive budget before writing.
  - A separate `qa` snapshot if the A3 and real-world measurements justify it and the owner approves.
- **Done when:** invented fixtures with out-of-order and non-accepted answers import correctly, an interrupted import resumes, and the dry run refuses an import that would not fit.

### [ ] C2: Stack Overflow documentation

- **Branch:** `docs/archive-stackoverflow`
- **Build:** README section on lawful acquisition, estimating size from a sample, and the import and rebuild procedure.

## Not scheduled

Git synchronization, man and Info pages, Org-mode notes, Kiwix/ZIM, Emacs integration, saved-document tagging, version history, compression, advanced ranking. Pick one up only when there is a concrete need.

## Open questions

- Homelab free disk is unknown; measure it at the first "You" step.
- Whether B1 moves ahead of A5 and A6 (decide after A4).
- Whether the real archive config lives outside the repository or in a git-ignored file.

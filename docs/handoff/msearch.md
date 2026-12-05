# msearch handoff

## Board

Set `msearch`, conductor `msearch-conductor`. "Merged" means merged into `master`; only minh merges. Each task has its own branch off `master` and follows the stacea → chacea → review flow.

| Ticket | Goal | State | PR | Blocker | Next |
|---|---|---|---|---|---|
| T1 | Robots TTL counts from our own receipt; delete diagnostic tests | merged (3f8c2ef) | [#4](https://github.com/nqminhuit/msearch/pull/4) | – | done |
| T6 | FTS5 `snippet()` with highlights, domain and source link in HTML results | merged (10fa7f6) | [#1](https://github.com/nqminhuit/msearch/pull/1) | – | done |
| T2 | Source config v2; owns the selector grammar (`config.Selector`) | merged (67f86b6) | [#3](https://github.com/nqminhuit/msearch/pull/3) | – | done |
| T3 | Discovery parsers with no network access | merged (438f977) | [#2](https://github.com/nqminhuit/msearch/pull/2) | – | done |
| T10 | Let real sources into the index: `lyric_mode` `text`, migration `0004`, multi-source snapshot | merged (9fe56d7) | [#6](https://github.com/nqminhuit/msearch/pull/6) | – | done |
| T4 | Generic extractor | merged (6548881) | [#5](https://github.com/nqminhuit/msearch/pull/5) | – | done |
| T8 | SearXNG-compatible `/search` returning JSON | merged (aa14dcc) | [#7](https://github.com/nqminhuit/msearch/pull/7) | – | done |
| T5a | `hymncrawl` live crawl loop, resume, caps | merged (5b4ce34) | [#8](https://github.com/nqminhuit/msearch/pull/8) | – | done |
| T5b | Skip unchanged pages (feed `updated` time, conditional GET) | merged (37703d3) | [#10](https://github.com/nqminhuit/msearch/pull/10) | – | done |
| T9 | Containerfile; `hymnserve` accepts an explicit non-loopback `-listen` | merged (24b800e) | [#9](https://github.com/nqminhuit/msearch/pull/9) | – | done; optional IPv4-only follow-up for `0.0.0.0` (binds dual-stack) if minh wants |
| T7 | Real `sources.json`, README, trial of about 50 requests | merged (ea5d3a5): robots no-final-newline fix, `sitemap_urls`, `config/sources.json` (truongca 7 categories, dieuca www + sitemap.xml), README live-crawl section; ~80 live requests | [#12](https://github.com/nqminhuit/msearch/pull/12) | – | done |
| T11 | A newer feed/sitemap hint pulls a hymn's revisit forward (today a changed page waits up to 30 d) | merged (24ce826) | [#11](https://github.com/nqminhuit/msearch/pull/11) | – | done |
| T12 | Per-source title selector or strip rule (truongca h1 is "Sheet X PDF (composer), hợp âm") | merged (5a1afc3); truongca has `"title": ["h1 strong"]` | [#13](https://github.com/nqminhuit/msearch/pull/13) | – | done |
| T13 | README matches v1 (intro, `/search` bullet, `title` refetch note, schema note, no ticket names) | merged (dd625e1) | [#14](https://github.com/nqminhuit/msearch/pull/14) | – | done |
| T14 | Selector change (`content`/`exclude`/`title`) makes that source's stored pages due at once | merged (de5306f) | [#15](https://github.com/nqminhuit/msearch/pull/15) | – | done; check `outdated` in the next full crawl |
| T15 | GitHub Actions crawl in chained ~5.5 h jobs, index as rolling `index-latest` release asset, refresh every 6 h | merged (0375bdd); schedule gated on repo variable `CRAWL_SCHEDULE` (not yet on); state in Actions cache only; 10 min test passed; first full chain running (run 46864280276, from 10:44 UTC) | [#16](https://github.com/nqminhuit/msearch/pull/16) | – | minh: when `index-latest` is published, verify download + sha256 per README, then `CRAWL_SCHEDULE=on` |
| T16 | Actions: chain-limit stop ends green with a notice; each link publishes a partial index to `index-latest`; job-level concurrency so skipped cron runs never replace a queued link | merged (40553e6, merge commit) | [#17](https://github.com/nqminhuit/msearch/pull/17) | – | first live run 47290012612 passed: partial `index-latest` published (17,703 pages, 55 MB), next link 47291411433 dispatched | – | done; `CRAWL_SCHEDULE=on` set 2026-12-04, crawl continues every 6 h |
| T17 | Live sheet assets: extract each hymn page's PDF and image sheet links into `assets` (types `pdf`, `image`), per-rule `within` scope, asset-host allowlist (migration `0006`), Drive links rewritten to direct download, cap 8 per hymn; snapshot SchemaVersion 4 with `Metadata.SourceAssetHosts` | merged (bef10e1, merge commit); branch and worktree cleaned up | [#19](https://github.com/nqminhuit/msearch/pull/19) | – | done; after-refetch checks in T17.md; refetch running in the 5 s chain |
| T18 | `/search` for sheet-agent: `categories=images` returns one result per image asset (`img_src`), `categories=general` one per PDF asset; filler terms (`sheet`, `nhac`, `pdf`) dropped from matching | merged (282f9f2, merge commit); live acceptance passed on index fd5d029 | [#18](https://github.com/nqminhuit/msearch/pull/18) | – | done; sheet-agent session told how to deploy |
| T19 | Configurable crawl spacing: `hymncrawl -min-spacing` (default 5s, floor 1s, jitter 60% of spacing) and `crawl.yml` input `min_spacing` (`Ns`, 1–60, default 5s, passed along the chain) | merged (fd5d029); worktree and branch cleaned up | [#20](https://github.com/nqminhuit/msearch/pull/20) | – | done; 1s/5m test run 47325376781 saved 131 hymns and published the first SchemaVersion 4 `index-latest` (18,977 pages, 251 hymns with assets: 254 pdf, 62 image); chain restarted at 5s |
| T20 | `hymnserve` request logging (key=value to stderr, `/search` fields incl. capped/escaped `q`, health checks only on non-200) and skip "PDF"/"[PDF]" asset labels in `content` | merged (46f7e4d, merge commit); worktree and branch cleaned up | [#21](https://github.com/nqminhuit/msearch/pull/21) | – | done; `replace-searxng-sheet-agent-with-msearch` told (reaches the NUC with the next republished `index-latest`) |
| T21 | `hymnserve` `GET /about?format=json` index metadata (schema/builder/normalization version, built_at, content_id, document_count, source_counts/origins/asset_hosts; 503 JSON when no index); no build commit, no partial flag. Requested by sheet-agent `update-ux`, approved by minh 2026-12-05 | merged (6323dfc, merge commit); worktree and branch cleaned up | [#22](https://github.com/nqminhuit/msearch/pull/22) | – | done; `update-ux` told (URL, example). Reaches the NUC with the first `index-latest` built after 6323dfc: the link after the running one (~09:35 UTC), then the next updater run (12:30 or 18:30)
| T22 | New source thanhcaviet.com (about 29,000 posts, one-line opening + facts, same-origin sheet images; no lyrics, no /tai-sheet/ PDFs); approved by minh 2026-12-05, staged crawl | merged (e00d995, merge commit); worktree `~/worktrees/msearch/msearch-T22` and branch `feature/T22-thanhcaviet-source` (local+remote) still to remove: needs minh | [#23](https://github.com/nqminhuit/msearch/pull/23) (draft) | soft: T23/T24 share sources.json/README/extractor; adds per-source `max_pages` + optional `skip` regexp | ships enabled with `max_pages: 2000` (about 3.6 h); raise later in config/sources.json
| T23 | New source thanhca.id.vn (about 21,000 songs; full lyrics and sheet URLs only in JSON-LD, so an opt-in JSON-LD extractor option); approved by minh 2026-12-05, staged crawl | PR ready (CI green on 5d3a064; live trial 47/47 with PDF+webp assets, 0 failures; robots-parser fix for non-identifier User-agent); rebasing onto master (T22 merged) to use sitemap.xml + `max_pages: 2000`, then minh's OK | [#24](https://github.com/nqminhuit/msearch/pull/24) (draft) | – | soft: T22/T24; reuses T22's `max_pages` | plan the JSON-LD option, enable with a cap of about 2,000
| T24 | New source mthien.com/thanhca (425 songs, one table page, about 140 new, no lyrics); approved by minh 2026-12-05 | started | – | soft: T23 (config/sources.json, README, shared code) | worker plans and implements |

Merging: minh allows each worker to squash-merge its own PR once review and CI pass (rebase first if behind or conflicting).

GitHub: on this machine plain `gh` is logged in as nqminhuit and reaches `nqminhuit/msearch`; do not set `GH_CONFIG_DIR` (`~/.config/gh-personal` does not exist here). Never run `gh auth login/logout/switch`.

Overlaps (soft):
- T6 and T10 both edit `internal/search/search.go`. T6 owns the query and snippet columns; T10 owns the source filter and `Open`/metadata. Whichever merges second rebases.
- T3 and T2 (agreed): `follow` and `pages` are single `*regexp.Regexp` values, matched unanchored against the RequestURI (path + `?query`) after the same-origin check; `pages` wins when both match; nil matches nothing. T3 (`internal/sources/discover.go`) does not import config.
- T6 design (for T10, T8): `hymn_fts` becomes external-content over `documents` (new `authors`/`lyrics` display columns); snapshot SchemaVersion 1→2; bounded lyric snippet (≤24 tokens) shown, full lyrics never, metadata-only gets no snippet. `Result.Domain`, `Result.Snippet []SnippetPart{Text, Match}`, `Result.SnippetText()` (plain, for T8 `content`). T10 rebases on T6, takes SchemaVersion 3, and lets mode `text` get snippets; for `text`, `document.Lyrics` must be byte-identical to the string passed to `normalize.Text` for the FTS lyrics column, or highlights drift. T6 leaves T10's area alone (source filter, `SameOriginLink`, `Open`/`checkReady`/`Metadata`, provenance).
- T6 heads-ups: SchemaVersion 2 means `search.Open` rejects old `search.sqlite`, so rebuild the index before serving (T10 makes it SchemaVersion 3). `snippet()` likely runs for every matching row before `ORDER BY bm25 LIMIT`; T7's trial must time a common-word query, and if it nears the 1 s timeout, rank top-N rowids in a subquery first.
- T10 plan (for T8): snapshot SchemaVersion 3, `Metadata().SourceOrigins map[id]origin` replaces `SourceOrigin`; each result is checked against its own source's origin; `/about` lists all sources. Mode matrix: synthetic id → `.invalid` + synthetic/metadata-only; web ids → real HTTPS + metadata-only/text.
- T4 API (for T5a): `extract.Extract(r, src.Content, src.Exclude) (Page{Title, Text, Fallback}, error)`; `extract.Version` = `"generic-v1"` for ParserVersion; errors `ErrNoTitle`, `ErrTooLarge` (over 2 MiB); input must be UTF-8; `Fallback` means `content` matched nothing.
- T5a plan: `internal/crawl/live.go` `RunLive`; `-max-requests` (default 60), `-max-duration` (default 15m); per-host day cap = max(100, max-requests); robots policy with TTL < 1 h reused in memory for 1 h (reverses the no-store one-page assertion); XML cap 50 MiB in fetcher and T3 parser; non-UTF-8 bodies converted via `x/net/html/charset`; origin mismatch only warns; no migration. minh decided: spacing 5 s + up to 3 s jitter (~14–18 h for ~8k pages: one run with e.g. `-max-requests 20000 -max-duration 24h`; defaults are 60 requests and 15 min); robots TTL-0 reuse for 1 h approved.
- T5b plan (for T7): only hymn URLs are skipped (discovery stays unconditional); a due hymn is skipped with no request when extraction is current, the last fetch was success/304, the feed/sitemap hint is not newer than `last_success_at`, the hint was seen within 48 h, and the last success is under 180 d old; otherwise conditional GET with stored ETag/Last-Modified. ParserVersion = `extract.Version` + hash(content, exclude), so changing selectors forces a refetch. New counters NotModified, Unchanged.
- T7 findings: dieuca origin is `https://www.dieuca.net` (apex 301s); dieuca Atom entry `updated` is per post (1 entry sampled, recheck in trial); truongca `content` `.mb-3`, `exclude` `.col-md-4`, 0 fallbacks on 5 hymns; truongca sends no ETag and Last-Modified is mostly fetch time, so 304s are rare; liturgical listings (`thanh-vinh-N`, `chua-nhat-*`, `le-*`) are not followed (minh); snippet cost on 8k invented docs: common word ~20–30 ms, page 50 ~110 ms; re-time after the full crawl.
- dieuca: Atom `updated` and sitemap `lastmod` are per post; ETag is blog-wide (same on every post), so conditional GETs only return 304 while nothing on the blog changes.
- After the full crawl: truongca page count is unknown (pagination chain); re-time the common-word snippet query.
- T11 risk (for T7): a feed that stamps every entry with its generation time would make all that source's hymns due on every discovery fetch (capped only by `-max-requests`). T7 should confirm live that dieuca's Atom entry `updated` is per post, not the feed time.
- T2 API (for T4, T5a): `config.Selector{Kind, Name}`, `config.ParseSelector`, `Selector.Matches(*html.Node)`, `Source.Content`/`.Exclude []Selector`, `Source.Follow`/`.Pages *regexp.Regexp`, `Source.Seeds`, `Source.Sitemaps == config.SitemapsRobots`, `Source.UserAgent`.
- T5a: a robots response that still gets TTL 0 (`no-cache`, `max-age=0`, `Expires` ≤ `Date`) authorizes only one page per run (2nd fetch → "URL already attempted in this run"). Only truongca's `Age` header is known; other headers need a live check (minh's call).
- T3 notes for T5a: links are kept only when scheme+host equal the document URL (a feed with `http://`/`www.` variants gives empty `Pages` and high `Skipped`: origin mismatch, not an empty feed); XML results are not filtered by `LinkRules`, so apply `Classify` to sitemap/feed entries; the fetcher's `parseTarget` rejects some URLs `discoverLink` accepts (encoded delimiters, raw query chars) but never rewrites them.
- T2 caveat for T5a: `ParseHymn`, `LoadFixtures` and `hymncrawl` fixture mode reject non-synthetic sources; the live loop must bypass them (use T4's extractor) or relax them.
- T4 notes for T5a/T7: no `content` match falls back to body minus boilerplate with `Page.Fallback=true`; extractor is UTF-8 only (invalid bytes → U+FFFD), so T5a owns charset conversion; title is the first non-excluded `h1`, so dieuca config should exclude `header` (Blogger header h1 can be the site name); Blogger bodies are often `id="post-body-<digits>"`, so `#post-body` may miss: T7 checks live, `.post-body` may be safer; truongca has no known content container and uses the body path.
- T5a: Blogger `atom.xml?max-results=500` feeds carry full post content and may exceed the 5 MiB XML cap in the fetcher and T3 parser; T5a must handle that (e.g. smaller `max-results` or a raised cap for feeds).
- T9 and T8 both touch `cmd/hymnserve`. T8 adds routes in `internal/web`; T9 changes only the `-listen` check and adds the Containerfile.
- Migrations: `0004` is T10 (merged); `0006` is T17 (asset hosts in state).


## Sheet-agent integration (T17, T18)

minh chose option A on 2026-12-04: msearch returns direct sheet files (PDF and image URLs) so sheet-agent (homelab, nuc14ess session `replace-searxng-sheet-agent-with-msearch`) can use it in place of SearXNG unchanged. This reverses the v1 rule that results never link the full work: JSON results now link the sheet files themselves (still never the full lyrics as text). The HTML UI keeps its current behaviour; whether asset addresses become links there is the conductor's call with minh, and README must match.

How sheet-agent calls `/search` (its `internal/webui/search.go`, `searchfetch.go`): two GETs in parallel per search and per "More results" page (pageno 1–3), `Accept: application/json`:
- images: `q=<query> sheet nhạc&categories=images&format=json&language=vi&pageno=N`; keeps a result whenever `img_src` is non-empty (no extension check, per sheet-agent b27eadf); `url` is kept as the page link.
- general: `q=<query> pdf&categories=general&format=json&language=vi&pageno=N`; keeps a result only if `url`'s path ends in `.pdf`, or `title`/`content` contains "pdf" (case-insensitive); results are deduped by file URL.
- It reads only `results[].{url, img_src, title, content, engine}` in order, downloads up to 16 kept links per batch and checks magic bytes (JPG, PNG, WEBP, PDF). A non-200 fails that query; both failing shows an error.

Gaps on master (verified 2026-12-04): only the synthetic parser fills `assets`; `index/build.go` and `search.go` reject assets not on the source origin (`snapshot.SameOriginLink`); `matchExpression` ANDs every term, so the filler words zero out most queries; `/search` ignores `categories`. The local and published index (18,238 pages, sha256 2254…fe56d) has 0 assets.

Live check (one page each, 2026-12-04):
- truongca (`/nhac/19542-tu-chon-luyen-hinh`): same-origin PDF `https://truongca.com/images/sheet/pdf/<letter>/<slug>-truongca.com.pdf` (`application/pdf`); sheet image `https://truongca.com/images/sheet/thumb/<id>-<slug>/<id>-<slug>-<N>.jpg` (check if multi-page sheets have N > 0). A mirror on `pdf.thuvienvatly.com/download/...pdf` is also linked: skip it. `thumb-small` images and `logo-sheet.png` belong to the sidebar or site chrome, not this hymn: verify they are outside `.mb-3` or excluded by `.col-md-4`.
- dieuca (`/2026/12/thanh-vinh-97-i-xuan-thao.html`, `.post-body`): sheets are Google Drive files, as `<a href="https://drive.google.com/file/d/<id>/view?...">` and `<iframe src=".../file/d/<id>/preview">`. `https://drive.google.com/uc?export=download&id=<id>` returned `%PDF-1.4` with no confirm page. Body images seen were icons (`pdf_ikon.gif`, `Impr.png`) on `blogger.googleusercontent.com`; T17 samples more posts to see whether any carry sheet images there.

T17 plan outline (conductor refines with minh):
- Config: per source, asset rules: which elements/attributes inside `content` minus `exclude` (`a[href]`, `img[src]`, `iframe[src]`), a URL regexp per type (`pdf`, `image`), an explicit `asset_hosts` allowlist (origin is always allowed), and an optional Drive rewrite (`/file/d/<id>/(view|preview)` → `https://drive.google.com/uc?export=download&id=<id>`, type `pdf`). Dedupe, keep page order, cap per hymn (e.g. 8).
- The asset rules go into `extractionVersion`'s hash, so every stored hymn becomes outdated and is refetched (no recrawl of discovery). About 20k pages at 5–8 s ≈ 35–45 h, ~7–8 chained Actions links; each link republishes a partial index.
- Index: replace the same-origin asset check with origin ∪ `asset_hosts`; snapshot SchemaVersion 3 → 4 with per-source asset hosts in metadata so `hymnserve` re-validates each asset like `SourceOrigins`. A schema bump means old `search.sqlite` files get 503 from new `hymnserve`.
- Lyrics display rule unchanged (bounded snippet only).

T18 plan outline:
- `categories` (SearXNG param, comma list; distinct from the HTML filter `category`): `images` → one result per `image` asset, `url` = hymn page, `img_src` = asset URL; `general` → one result per `pdf` asset, `url` = PDF link, `content` mentions "PDF" (Drive URLs do not end in `.pdf`); hymns without a matching asset are omitted. No `categories` → today's page results (keeps the README SearXNG `json_engine` entry working).
- Paging is over asset rows (bm25 order, then asset order), `PageSize` 20, pageno 1–50.
- Drop the filler tokens `sheet`, `nhac`, `pdf` (after `normalize.Text`) when other tokens remain; never send an empty match expression.
- Keep the SearXNG JSON shape and HTML behaviour; update README (`/search` bullet, intro "never the full lyrics" line, "asset addresses are shown only as text").

Done 2026-12-04: `replace-searxng-sheet-agent-with-msearch` was told to build `hymnserve` from the `commit=` in `index-latest`'s notes (known good fd5d029); it deploys on its own loopback port (18084 stays SearXNG).

## Conductor handoff

- **State (2026-12-04):** T1–T21 are all merged into `master` (latest code merge `6323dfc`, T21: `/about?format=json`). T20's logging reaches the NUC with the first `index-latest` republished from a link dispatched after 46f7e4d (the running link 47326271385 is on 976139e, so the earliest is link 1's publish). Every worker session, branch and worktree is cleaned up; the set `msearch` holds only the conductor. T17–T20 went in as merge commits, not squashes. T20 also drops "PDF"/"[PDF]" asset labels from `content`.
- **Sheet-agent (T17, T18):** done and accepted. Live acceptance on the first SchemaVersion 4 `index-latest` (sha256 9449b7a9…, commit fd5d029) passed in session `msearch`: sheet-agent's two GETs return results that pass its filters, and the magic bytes are OK. `replace-searxng-sheet-agent-with-msearch` was told (minh's choice) not to hard-pin: on each index fetch, build `hymnserve` from the `commit=` in `index-latest`'s notes (known good: fd5d029). NUC state (2026-12-04, from that session): sheet-agent is live on msearch: sheet-ui uses `SHEET_AGENT_SEARXNG_URL=http://127.0.0.1:18091` (container `homelab-msearch`, image `msearch:fd5d029`, index 9449b7a9…); SearXNG stays on 18084 for Stacea only. Updater `nuc msearch-update` (nuc14ess #502–#505: download, double sha256 check, build from `commit=`, swap, restart, /readyz, rollback) runs at 06:30/12:30/18:30 (NUC sleeps 00:00–06:00); first scheduled refresh Sat 06:37.
- **Crawl:** a new chain at the default 5 s spacing started at 11:33 UTC (run 47326271385, link 0) from the cache of test run 47325376781. It refetches every hymn for assets (~35–45 h); each link republishes a partial `index-latest`; after link 8 it stops at the chain limit and the 6-hourly schedule (`CRAWL_SCHEDULE=on`) continues. Earlier links 47308497912 and 47322584189 were cancelled on minh's request (state saved each time). Asset coverage at fd5d029: 251 hymns (63 truongca, 188 dieuca), 254 pdf, 62 image.
- **T20 on the NUC:** confirmed 2026-12-05: `index-latest` from run 47382914134 (commit c770401, sha256 9d97bb7e…, 18,977 pages, 4,790 with assets: 4,941 pdf, 1,904 image) is deployed and request logs appear (e.g. `q="Nguyện sheet nhạc"` images and `q="Nguyện pdf"` general, 20 results each, 35 ms). The startup WARN about `0.0.0.0:8080` is inside the container; the host publishes only 127.0.0.1:18091.
- **Next for minh:**
  1. Watch the chain; when the refetch is through, check that truongca hymns carry a pdf plus nhac images and dieuca hymns Drive pdfs; watch `fallbacks` and hymns with zero assets (T17.md).
  2. Check truongca's page count and re-time a common-word search on a full index (offline estimate ~20–30 ms).
  3. When SearXNG is set up, fill in its podman network and alias in the README container example and test the `json_engine` entry (`!ms`).
- **Candidate tickets (not planned; propose to minh first):**
  - removing a host from a source's `asset_hosts` makes index builds fail until every hymn still linking that host is refetched (T17 note); drop or skip such assets instead;
  - dieuca has no image assets, so sheet-agent's images query returns nothing for dieuca hymns (coverage, not a bug);
  - IPv4-only bind for `0.0.0.0` (T9 note);
  - more sources through config, each with a short trial.
- **minh's decisions to keep:**
  - The index may be public (T15 release asset). `state.sqlite` stays in the Actions cache only, never published.
  - Default spacing 5 s with jitter up to 60% of the spacing (0–3 s); `min_spacing` (1–60 s) only for short tests (1 s for ≤ 5 min). A no-cache robots.txt is reused in memory for 1 h.
  - `hymnserve` logs each request with the raw `q` (cut to 200 runes, slog-quoted); health checks only on non-200; no client IP, no error text (T20).
  - JSON results link sheet files directly (option A); HTML shows asset addresses as text only; cap 8 assets per hymn.
  - Liturgical listings on truongca are not followed. `lyric_mode` is `text` for both sources.
- **Rules:**
  - Plain `gh` (logged in as nqminhuit on this machine); never `gh auth login/logout/switch`.
  - Workers merge only on minh's in-pane OK, and do their own cleanup.
  - The conductor commits worker handoffs together with the board, on `master`.
  - Cancelling a crawl run is safe: the state is saved by an `always()` step; check `Save crawl state: success` before dispatching the next one.
  - Fleet tool: `/opt/minh/linux-config/tools/fleet.sh` (also `fleet` in `~/.local/bin`).

## Task

msearch v1 is a personal, local SearXNG replacement for Vietnamese hymn searches. Owner: minh. No ticket.

## Done

- Already in `master`: FTS5 index and search, the HTML server, the fetcher (robots, pacing, budgets, revisit queue), synthetic fixtures. The fetcher isn't connected to any command-line tool yet.

## Context for continuing

- **Goal:** SearXNG's upstream engines rate-limit the owner. msearch crawls like a search engine: obeys robots.txt, one request per 5 s per host, no permission checks. Results are a title, URL and snippet linking to the original page. It stays personal. minh decided (2026-12-02) that publishing the index is OK: T15 publishes it as a public release asset.
- **Sources:** truongca.com (hymn categories only) and dieuca.net. More will be added through config. Extraction is generic first.
- **Real pages:**
  - dieuca: robots.txt lists 14 `atom.xml?redirect=false&start-index=N&max-results=500` sitemaps (7,926 posts). Each feed entry has `link rel=alternate`, `updated` and `category`. Posts have `h1.entry-title` ("TITLE – Composer") and `#post-body`. `/feeds/` and `/search` are disallowed.
  - truongca: robots.txt has no sitemap and disallows `/download/`, `/video/` and `/ask.php`. Listings are `/theloai/<cat>?p=N`; pages are `/nhac/<id>-<slug>`. Page markup: `h1 strong` holds the title, `i.author` the composer, and the lyrics follow the `h2` "Lời lyrics".
- **Robots freshness bug:** `robotsFreshness` (`internal/crawl/policy.go`) subtracts the CDN `Age` header (truongca sends `Age: 616345`) from the 24 h limit, so the policy counts as stale on arrival. This caused both earlier `policy-freshness` stops.
- **Synthetic-only pipeline:** `index/build.go` rejects non-`synthetic` sources and non-`.invalid` origins; `state/hymns.go` empties lyrics unless the mode is synthetic; `search.go` drops non-synthetic results; snapshot `Metadata` has a single `SourceOrigin`; migration `0002` restricts `lyric_mode` to `synthetic`/`metadata-only` with a CHECK. T10 removes these limits for configured HTTPS sources.
- **Kept:** the `state.sqlite` → read-only `search.sqlite` split. Generic text goes into the existing `title`/`lyrics` columns.

## Task specs

- **T1:** delete `internal/crawl/diagnostic*_test.go`. Make robots TTL count from our own receipt, ignoring `Age` and capped at 24 h. Add a test with a large `Age`.
- **T6:** results use FTS5 `snippet()` with highlights, show the domain, and link to the source.
- **T2:** source config v2.
  - Fields: `id`, real HTTPS `origin`, `user_agent` (`msearch/0.1`), `seeds`, `sitemaps: "robots"`, `follow` and `pages` regexes, and `content`/`exclude` selectors (`#id`, `.class` and `tag` only, parsed into a `config.Selector` type that T4 uses; x/net/html, no new dependency).
  - Synthetic mode stays.
- **T3:** discovery parsers with no network access: sitemap, sitemap index, Atom/RSS (link + `updated`), and HTML links filtered by `follow`/`pages`.
- **T10:** new `lyric_mode` `text` (config, migration `0004` rebuilding the CHECK, state, index build, search). Real HTTPS origins from config are allowed; snapshot metadata records every source and its origin; search links are checked against their own source's origin. Synthetic and metadata-only keep working.
- **T4:** generic extractor.
  - Title from `h1`, falling back to `<title>`.
  - Text from `content`, or else the body minus nav, header, footer, aside, script, style and form.
- **T5a:** `hymncrawl -config -state` live crawl loop on top of `Fetcher`, the revisit queue and `urls.kind`. Resumes after Ctrl-C and takes `-max-requests`/`-max-duration` caps. Fixture mode stays.
- **T5b:** skip unchanged pages using the feed's `updated` time or conditional GET.
- **T8:** SearXNG-compatible `GET`/`POST /search`.
  - Accepts `q`, `pageno` and `format=json`; other parameters are ignored.
  - JSON has `query`, `number_of_results`, and `results[]` with `url`, `title`, `content` (plain text), `engine` (= source id), `engines`, `score`, `category: "general"`, `parsed_url`, `positions` and `publishedDate: null`. `answers`, `corrections`, `infoboxes`, `suggestions` and `unresponsive_engines` are empty arrays.
  - With no `format`, it returns HTML.
- **T9:** Containerfile with the three binaries and a data volume. `-listen 0.0.0.0:8080` must be passed explicitly; the default stays loopback. SearXNG's podman network and alias come from minh.
- **T7:** write the real `sources.json` and update the README. Run a trial capped at about 50 requests and check the results. The owner then runs the full crawl, about half a day.

## Watch out

- Never commit real page HTML or lyrics, because the repo has a remote. Fixtures must be invented pages that copy each site's markup.
- Never fetch `/download/`, PDFs or audio; only link to them.
- `Fetcher` serializes every `Fetch` call, so two hosts don't speed up the crawl in v1.
- `hymnserve` currently refuses non-loopback addresses (for T9).
- Only `json` is confirmed. Add `rss`/`csv` only if an app needs them.
- SearXNG isn't visible in this user's `podman ps`.
- There is CI (`.github/workflows/test.yml`); chacea runs only targeted tests.

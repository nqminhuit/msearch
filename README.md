# msearch — personal Vietnamese hymn search

msearch is a personal, local live search engine for Vietnamese hymns, built to replace SearXNG's upstream engines for hymn searches. `hymncrawl` crawls the configured web sources (`config/sources.json`: truongca.com hymn categories, www.dieuca.net, thanhcaviet.com, thanhca.id.vn, www.mthien.com/thanhca and thanhnhactgphanoi.org) politely: robots.txt, at least 5 s (by default; `-min-spacing`, floor 1 s) plus up to 60% jitter per request, resumable. `hymnindex` builds a read-only SQLite FTS5 search snapshot, and `hymnserve` serves a small local HTML interface plus a SearXNG-compatible JSON `/search` endpoint. Results show the title, a short highlighted lyric snippet and a link to the original page, never the full lyrics. JSON results with `categories` may link sheet files (PDF/image) directly. msearch stays personal, but a GitHub Actions workflow publishes the built index as a public release asset (see GitHub Actions crawl below); crawl state is not released.

The fixture demo is the offline way to try it: it imports 14 invented Vietnamese hymn fixtures and needs no network. Try either `Đức Mẹ` or `duc me`: both find **Mảnh Trăng Dành Đức Mẹ**. The demo shows the original Vietnamese title, credits, opening line and a short highlighted lyric snippet. Each result links to its synthetic source page; asset addresses are shown only as text.

## Build and check offline

Use **Go 1.26.1**, Make, and a C toolchain for **CGO** (including a supported C compiler for `go test -race`). Make enables CGO and the `sqlite_fts5` Go build tag. Dependencies must already be in the local Go module cache. If they are not, provision them ahead of time from the Go module registry, not from any hymn site; for example, `GOTOOLCHAIN=local GOPROXY=https://proxy.golang.org go mod download` on a machine allowed to reach the Go module proxy and checksum service.

From the repository root:

```sh
export GOPROXY=off GOTOOLCHAIN=local
make fmt-check vet test test-race build
```

`make build` writes `bin/hymncrawl`, `bin/hymnindex`, `bin/hymnserve`, `bin/arcingest`, and `bin/arcindex`.

## Run the demo

In the first terminal, from the repository root, create a fresh workspace:

```sh
export GOPROXY=off GOTOOLCHAIN=local
demo=$(mktemp -d)
make crawl-dry-run WORKSPACE="$demo" &&
make index WORKSPACE="$demo" &&
make serve WORKSPACE="$demo"
```

`crawl-dry-run` is a local fixture import only: it writes `state.sqlite` in the selected workspace. `index` creates `search.sqlite` and will not replace an existing file. Use a new workspace for a fresh build. `serve` accepts `LISTEN=127.0.0.1:8081` or `LISTEN='[::1]:8080'` as an override; the address must be a literal IP and numeric port, and hostnames are rejected. The default is loopback; a non-loopback address such as `0.0.0.0:8080` is used only when passed explicitly (the server then logs a warning). For direct CLI use, run `./bin/hymnserve -index "$demo/search.sqlite" -listen 127.0.0.1:8080` in place of `make serve`.

In a second terminal, open `http://127.0.0.1:8080/` in a browser, or check the demo with a loopback-only client:

```sh
curl -q --noproxy '*' -fsS http://127.0.0.1:8080/healthz
curl -q --noproxy '*' -fsS http://127.0.0.1:8080/readyz
curl -q --noproxy '*' -fsS http://127.0.0.1:8080/about
curl -q --noproxy '*' -fsS 'http://127.0.0.1:8080/about?format=json'
curl -q --noproxy '*' -fsS 'http://127.0.0.1:8080/?q=duc+me' |
  grep -F 'Mảnh Trăng Dành Đức Mẹ'
curl -q --noproxy '*' -fsSG --data-urlencode 'q=Đức Mẹ' http://127.0.0.1:8080/ |
  grep -F 'Mảnh Trăng Dành Đức Mẹ'
```

`GET` or `POST /search?q=...&format=json` returns SearXNG-style JSON (`url`, `title`, `content`, `engine`); without `format` it returns the HTML page.

When done, stop the server with **Ctrl+C** in the first terminal, then remove that fresh workspace there:

```sh
rm -rf -- "${demo:?missing demo workspace}"
```

## Import fixtures in metadata-only mode

The example config uses `"lyric_mode": "synthetic"`. To keep titles, alternate titles, credits and categories but exclude opening lines, lyrics and asset links from both state and search, use `"metadata-only"`. This still uses the invented fixtures: `id` must be `synthetic` and `origin` a canonical HTTPS `.invalid` origin. The origin is an identifier, not a network destination for the importer.

From the repository root, after `make build`:

```sh
meta=$(mktemp -d)
cat > "$meta/sources.json" <<'EOF'
{
  "sources": [
    {"id": "synthetic", "origin": "https://synthetic.invalid", "lyric_mode": "metadata-only"}
  ]
}
EOF
./bin/hymncrawl -config "$meta/sources.json" -fixtures testdata/sources/synthetic -state "$meta/state.sqlite" &&
./bin/hymnindex -state "$meta/state.sqlite" -out "$meta/search.sqlite" &&
./bin/hymnserve -index "$meta/search.sqlite" -listen 127.0.0.1:8080
```

The mode is immutable for a source in an existing state database. Use a fresh state path and a new output path; creating a metadata-only snapshot does not redact or replace an older synthetic snapshot. Stop the server with **Ctrl+C** and remove the temporary workspace when done.

## Source config

`sources` is a non-empty array; ids and origins must be unique. A source is either the synthetic fixture source (`id` `synthetic`, a `.invalid` origin, none of the web fields) or a web source with these fields:

- `id`: lowercase letters, digits and `-`, starting with a letter, at most 32 characters.
- `origin`: canonical `https://` host name with no port, path or other URL parts.
- `lyric_mode`: `metadata-only` (titles and credits only) or `text` (lyrics are indexed; search shows only a short highlighted snippet, never full lyrics). Immutable per state database.
- `user_agent`: required, such as `msearch/0.1`. There is no default.
- `seeds`: optional list of canonical `https` URLs on the origin host.
- `sitemaps`: optional, `"robots"` to read the sitemaps listed in robots.txt. At least one of `seeds`, `sitemaps` or `sitemap_urls` is required.
- `sitemap_urls`: optional list of canonical `https` URLs on the origin host (sitemap, sitemap index, Atom or RSS), fetched as XML discovery, useful when robots.txt lists none or incomplete ones.
- `pages`: required regular expression selecting indexable pages.
- `follow`: optional regular expression selecting listing pages whose links are followed. Without it no listing pages are followed.
- `skip`: optional regular expression (same matching as `pages`); a link matching it is neither followed nor indexed, and it wins over `pages` and `follow`. Changing it does not change the parser version.
- `max_pages`: optional integer, 1 to 1000000, the cap on hymn URLs the source keeps in state. New hymn links beyond it are skipped and counted as `capped` in the run summary; known hymn URLs are still revisited normally. Listing chosen sitemap parts in `sitemap_urls` is another way to limit a sitemap source. Absent means no cap; changing it does not change the parser version.
- `content` and `exclude`: optional lists of `#id`, `.class` or `tag` selectors for the text to keep and the parts to drop.
- `title`: optional list of title selectors, each 1 to 4 `#id`/`.class`/`tag` selectors separated by single spaces (descendant match, e.g. `"h1 strong"`). They are tried in order; the first non-blank match is the title. Without a match the title is the first `h1`, then `<title>`.
- `assets`: optional list (at most 8) of rules that link PDF or image sheets from a hymn page; allowed only with `lyric_mode` `text`. Each rule has `type` (`pdf` or `image`), `tag` (`a`, `img` or `iframe`, read from `href` or `src`), optional `within` (title-style selector paths; an ancestor-or-self must match, default the whole page), `url` (required regular expression matched unanchored against the absolute https URL with the fragment removed) and optional `drive` (rewrites a Google Drive `/file/d/<id>/view` or `/preview` link to a direct download; needs type `pdf` and `https://drive.google.com` in `asset_hosts`). The first matching rule wins per element, links are deduplicated, and at most 8 are kept per hymn. Assets are only linked, never fetched. Labels are the link text or image `alt`.
- `json_ld`: optional boolean, allowed only with `lyric_mode` `text`. The page's `application/ld+json` `MusicComposition` node (top-level object, array element or `@graph` element) then supplies the indexed text (composers, then `lyrics.text` with `---` lines as paragraph breaks) when it has lyrics; otherwise `content` and `exclude` apply as usual. The title still comes from `title`, `h1` or `<title>`.
- `streamed_segments`: optional boolean. For Next.js streaming-SSR pages whose real content sits in `<div hidden id="S:n">` segments, it reads those segments as visible, so `content`, `title` and `assets` can match inside them. Other hidden elements (including hidden ones nested in a segment) and `aria-hidden` elements stay skipped.
- Asset tag `json-ld` (needs `json_ld: true`, no `within`): takes candidates from the composition's `hasPart[].url` (label `name`), then `image` (a URL string, or an object's `url` or `contentUrl`). They go through the same `url`, `drive` and allowlist checks as HTML links, are deduplicated with them (HTML assets first) and share the cap of 8.
- `asset_hosts`: optional list of extra `https://host[:port]` origins (no path; at most 8, none equal to `origin`) that asset links may point to. Assets on other hosts are dropped.

Both regular expressions are matched unanchored against a same-origin link's request URI (the escaped path plus `?query` when present, no scheme or host, with fragments and tracking parameters removed), for example `/theloai/thanh-ca?p=2`, so anchor them yourself with `^`. A link that matches both `pages` and `follow` is a page.

`config/sources.json` is the real config; for example, the dieuca entry:

```json
{
  "id": "dieuca",
  "origin": "https://www.dieuca.net",
  "lyric_mode": "text",
  "user_agent": "msearch/0.1",
  "sitemap_urls": ["https://www.dieuca.net/sitemap.xml"],
  "pages": "^/[0-9]{4}/[0-9]{2}/[^/?]+\\.html$",
  "content": [".post-body"],
  "exclude": ["header"]
}
```

`config/sources.example.json` stays synthetic-only for the demo and tests. Changing `content`, `exclude`, `title`, `assets` or `asset_hosts` changes the parser version: the next run makes every stored page of that source due at once and fetches it in full for re-extraction (no skip, no conditional GET), within `-max-requests`; a rerun with the same `-state` continues. Pages whose last fetch failed keep their retry schedule. Changing `seeds`/`follow`/`pages` does not.

The search index now uses SchemaVersion 4, which records each source's `asset_hosts`. A new `hymnserve` rejects older `search.sqlite` files, so rebuild the index with `hymnindex` or download a newly published one.

## Live crawl

Use a durable data directory, not /tmp:

```sh
data=~/.local/share/msearch; mkdir -p "$data"
```

Trial run (defaults: 60 requests, 15 min):

```sh
./bin/hymncrawl -config config/sources.json -state "$data/state.sqlite" -max-requests 50
```

Full crawl:

```sh
./bin/hymncrawl -config config/sources.json -state "$data/state.sqlite" -max-requests 20000 -max-duration 24h
```

`-min-spacing D` (default `5s`, at least `1s`) sets the minimum gap between requests to one host; jitter adds up to 60% of it, and a longer robots `Crawl-delay` still wins. Live mode only.

Sources are crawled in parallel, one request at a time per host, and each host is spaced separately (at about 6.5 s per request on average with the default spacing), so a crawl takes as long as its slowest source. dieuca has about 7,900 posts (from its sitemap index), and truongca's 7 categories add their own pages, so dieuca's first full crawl takes about 14 h. thanhcaviet and thanhca.id.vn each add up to 2,000 pages on top (see below), about 3.6 h each, and they run alongside it. Ctrl+C is safe; rerun the same command to resume.

thanhcaviet.com has about 29,000 posts, listed by its Rank Math sitemap index (145 post sitemaps). It has no `max_pages` cap, so the scheduled runs add the remaining posts over time; removing a cap refetches nothing, and the newly allowed posts are queued at the next sitemap refetch (within 24 h). The post pages carry no lyrics, only the opening line, author and genre, so snippets show the opening line. Sheets are indexed as page images; the site's PDF and Encore downloads are time-limited wait pages and are not indexed.

thanhca.id.vn has about 21,000 songs (22 song parts in its sitemap index), about 38 h and about 7 workflow links at the default spacing; it is uncapped too. Song pages carry the full lyrics and the sheet PDF and image links only in their JSON-LD, so the source sets `json_ld`. Its robots.txt `Crawl-delay: 2` is below our 5 s default, so the default wins.

mthien.com/thanhca has 425 song pages, found from its sitemap (other sitemap URLs are ignored), so no cap is needed (about 46 min at the default spacing). The pages carry no lyrics, only the title, author, key and genre: labels are dropped, but the values "PDF" and "Miễn phí" also land in every page's text. Each page's sheet PDF is same-origin and is indexed as a pdf asset.

thanhnhactgphanoi.org is the Ủy ban Thánh Nhạc TGP Hà Nội library. Its robots.txt allows the song pages, and its single sitemap lists 6,280 of them (thanhca 4,475, dapca 1,609, alleluia 196). The goiytc (weekly suggestion lists that repeat other songs' lyrics), post (news), tailieu (documents) and trongken (brass scores, no lyrics) sections are deliberately excluded. Pages carry the author, imprimatur and full lyrics plus a Google Drive sheet PDF; the content sits in streaming-SSR segments, so the source sets `streamed_segments`. A full crawl takes about 11 h at the default spacing (about 2–3 workflow links). The site is behind Cloudflare, so check the first CI crawl for `source stopped` lines.

Index and serve:

```sh
./bin/hymnindex -state "$data/state.sqlite" -out "$data/search-new.sqlite"
```

hymnindex never replaces an existing file, so build to a new name, stop the server, move it into place, and restart:

```sh
./bin/hymnserve -index "$data/search.sqlite"
```

`hymnserve` rejects a `search.sqlite` built before the current snapshot schema: it stays live, but `/readyz` and search return HTTP 503. After upgrading msearch, build a fresh index from the same `state.sqlite` (`hymncrawl` migrates the state database in place).

Later runs: sitemaps and listing pages are refetched every 24 h. A hymn is revisited after 30 days, or sooner when its sitemap `lastmod` moves. A hymn whose `lastmod` hasn't moved is skipped with no request; otherwise it gets a conditional GET. dieuca's ETag is blog-wide and truongca sends no ETag, so most revisits are full GETs. Pages never fetched before are crawled before any revisit, so newly discovered URLs are not delayed by a revisit backlog.

The summary line "crawl finished" reports fetched, saved, fallbacks (content selectors matched nothing: the site's layout may have changed), not_modified, unchanged, advanced and outdated (stored pages made due because selectors changed).

## GitHub Actions crawl

The `Crawl` workflow (`.github/workflows/crawl.yml`) crawls in chained jobs of up to 5.5 h (the job limit is 6 h). The crawl state lives in the Actions cache: each job restores it, resumes, saves it and re-dispatches itself until the crawl is done. Each link that ends on its time or request limit, and the link that hits the chain limit, builds the index from the saved state and uploads `search.sqlite` and `search.sqlite.sha256` to the rolling `index-latest` release; the final `done` run uploads the complete index. An index whose ContentID is unchanged is not re-uploaded. After the chain, the workflow runs every 6 h (discovery is due 24 h after its last fetch, so a daily cron could land just before and skip a day). Only one run goes at a time. A run that ends as `sources-stopped` after making requests (for example one site timing out three times in a row) is an expected partial outcome: the job publishes a partial index, succeeds with a warning annotation naming the stopped sources, and does not chain, so the schedule retries them; with 0 requests it fails, unless every stopped source is only waiting out a future retry time (for example a robots.txt backoff), in which case the run succeeds with a warning and publishes nothing. A source redirected to Google's bot challenge on at least half its responses (after 20 challenges) is stopped for the run the same way.

The release notes start with "Partial index" or "Complete index" and carry `index=partial|complete` and `pages=N`. "Partial" means the crawl pass had not finished when the index was built; a refresh run that hits its time limit also publishes a partial index, which can still contain everything from earlier passes. Read the marker with `gh release view index-latest -R nqminhuit/msearch`.

Start with `gh workflow run crawl.yml -f allow_empty_state=true` for the first crawl, then `gh variable set CRAWL_SCHEDULE --body on` to enable the schedule (`gh variable delete CRAWL_SCHEDULE` disables it; the schedule is off until the variable is set). For a manual refresh, run `gh workflow run crawl.yml`.

Dispatch inputs (the schedule uses the defaults):

- `max_duration`: time limit per link as `Nm`, 1 to 330 (default `330m`).
- `min_spacing`: minimum gap between requests to one host as `Ns`, 1 to 60 (default `5s`); jitter adds up to 60% of it. Both are passed along the chain.

For example, `gh workflow run crawl.yml -f min_spacing=1s -f max_duration=5m`.

Caveats:

- A run fails rather than recrawl from scratch when the state cache is missing (caches unused for 7 days are evicted). Rerun with `allow_empty_state=true` to start over; a full crawl takes most of a day.
- GitHub disables schedules in public repositories after 60 days without repository activity. Re-enable it with `gh workflow enable crawl.yml` within 7 days, before the state cache is evicted.
- A chain stops after 8 links. That stop ends green with a notice, after publishing a partial index; continue with `gh workflow run crawl.yml` or by turning the schedule on. A run with no progress, `sources-stopped` with 0 requests (unless every stopped source is only waiting out a future retry time) and errors still fail the run, and the next scheduled run retries.
- Workflows in pull requests can read this public repository's caches, so treat the crawl state as public too.

Download and serve the published index into a new directory, so a live file is never overwritten:

```sh
dir=$(mktemp -d ~/msearch-index.XXXXXX) && cd "$dir"
base=https://github.com/nqminhuit/msearch/releases/download/index-latest
curl -fLO "$base/search.sqlite" && curl -fLO "$base/search.sqlite.sha256"
sha256sum -c search.sqlite.sha256
```

Or fetch both with `gh release download index-latest -R nqminhuit/msearch -p 'search.sqlite*' -D "$dir"`. Then stop the server, move `search.sqlite` into place and restart. For the container, stop it, copy the file in and start it again:

```sh
podman stop msearch
podman cp search.sqlite msearch:/data/search.sqlite
podman start msearch
```

`hymnserve` must be built from a commit with the same snapshot schema; the release notes name the commit the index was built from.

## Offline crawl smoke test

Internal libraries provide robots policy checks, scope-checked HTTP fetching, durable request gates and a revisit queue. This smoke test uses an invented page on one pinned loopback listener and reopens SQLite between runs to verify conditional GET, parser failure backoff and resuming after a host pause:

```sh
GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/crawl -run '^TestLoopbackCrawlResumes$' -count=1
```

## Service behavior

- `GET /` takes `q` and optional exact `source` and `category` filters (for example, `synthetic` and `Đức Mẹ`). `page` defaults to 1. Up to 20 results are shown per page, up to page 50.
- `GET` or `POST /search` is the SearXNG-compatible endpoint. It takes `q`, `pageno` (1–50, default 1) and `categories` (JSON only); other parameters are ignored. `format=json` returns SearXNG-style JSON: `query`, `number_of_results`, and `results[]` with `url`, `title`, `content` (a plain-text snippet) and `engine` (the source id). With `categories` (a comma list; applies only to JSON, HTML ignores it), results are sheet files instead of pages: `images` returns one result per sheet image (`img_src` is the image, `url` the hymn page) and `general` one per sheet PDF (`url` links the file and `content` mentions PDF). A list gives the union in one ranked list, unknown names give no results, and without `categories` the endpoint returns today's page results. In this mode the filler words "sheet", "nhạc" and "pdf" are ignored when other words remain. Without `format`, or with `format=html`, it returns the HTML page; any other `format` gets HTTP 400, and so does a `pageno` outside 1–50. A `POST` body must be `application/x-www-form-urlencoded`, and its values override query-string values. Other methods get 405. The same limits apply as for `GET /`.
- The raw query string is limited to 4 KiB, and search terms to 200 characters and 12 normalized words. Malformed input gets a friendly HTTP 400. At most four searches are admitted at a time; overload returns 503 immediately. The one-second search deadline includes SQLite connection wait; a timeout returns 504. Each request is logged to stderr as one key=value line (method, path, status, duration_ms; for `/search` also format, categories, pageno, result count and the query, cut to 200 characters with control characters escaped); `/healthz` and `/readyz` are logged only when not 200; no client addresses or error details are logged.
- `GET /healthz` reports liveness. `GET /readyz` reports whether an index passed startup validation. With a missing or invalid snapshot, the server remains live, but readiness and search return HTTP 503. Supply a valid snapshot and restart; there is no per-request open or reload. Do not modify a snapshot while the server is using it.
- `GET /about` shows the snapshot build time (not source freshness), content ID, and document count when available. It lists every source and its origin.
- `GET /about?format=json` returns the same metadata as JSON with fields `schema_version`, `builder_version`, `normalization_version`, `built_at` (RFC3339 UTC), `content_id`, `document_count`, `source_counts`, `source_origins` and `source_asset_hosts` (objects, `{}` when empty). The field names are stable. With no valid index it returns HTTP 503 `{"error": ...}`; any other `format` value gets HTTP 400.

## Archive import

`arcingest import -config config/archive.example.json -dir "$archive" -source ID [-path DIR]` imports a local_html or local_markdown source into an existing archive directory and records the run. It prints one `source=... status=... archived=N unchanged=N ...` line, lists up to 20 issues on stderr, and exits 1 if the run did not complete or any file failed. Only one writer may use an archive directory at a time.

`arcingest status -dir "$archive"` is read-only: it prints per-source document counts and the last run and last success.

## Offline archive

The archive stores local documentation (HTML or Markdown, with its local images) as sanitized files, indexes it for search, and serves it from `hymnserve` under `/archive/`. Reading and searching never fetch anything from the network.

Setup: copy `config/archive.example.json` outside the repository, edit its sources (`root` is a local folder of documents, `version` is yours to choose), and create the archive directory, for example `archive=~/msearch-archive && mkdir -p "$archive"`.

Import: run `arcingest import -config "$cfg" -dir "$archive" -source ID` for each source, then `arcingest status -dir "$archive"` to see the counts. Rerunning an import changes nothing for unchanged files.

Index: `arcindex -dir "$archive"` writes `$archive/archive.sqlite` and never overwrites an existing file. To rebuild, write a new file with `arcindex -dir "$archive" -out "$archive/archive-new.sqlite"`, stop the server, `mv "$archive/archive-new.sqlite" "$archive/archive.sqlite"`, and start it again. The snapshot is mode 0600, so build it as the user that runs `hymnserve`.

Serve: `hymnserve -index "$data/search.sqlite" -archive-dir "$archive"`, with the hymn index from Live crawl above (add `-archive-index PATH` for an archive index elsewhere; it needs `-archive-dir`). Without these flags `/archive/` is a 404 and nothing else changes.

- `GET /archive/` searches with `q` plus the optional exact filters `collection`, `source` and `version` (and `page`, 1–50). Queries are limited to 500 characters and 32 words; 20 results per page.
- `GET /archive/doc/<id>` reads one document with its metadata (source, version, archived date, license, attribution) and a notice when the copy is partial. Links to archived documents of the same collection, source and version become local, links to the web are marked as external, and links to anything else are shown as unarchived.
- `GET /archive/asset/<sha256>` serves an archived image with a verified content type.
- With a missing or invalid `archive.sqlite`, or a missing archive directory, the server still starts and logs one warning; every `/archive/` route returns 503 until you fix the index and restart. `/readyz` and `/about` report the hymn index only.
- Archive pages use a stricter-than-usual policy: no scripts, and images and styles only from the same origin. At most two archive searches or reads run at a time; overload returns 503 with `Retry-After`.

Container: mount the archive directory as a second volume and pass the flag, for example `-v msearch-archive:/archive` and `-archive-dir /archive` after the default arguments.

Offline check with the invented fixtures (needs `make build`):

```sh
demo=$(mktemp -d ~/msearch-archive-demo.XXXXXX) && mkdir "$demo/archive"
jq --arg root "$PWD/testdata/archive/reader" '.sources = [.sources[0] | .root = $root | .version = "v1"]' config/archive.example.json > "$demo/archive.json"
./bin/arcingest import -config "$demo/archive.json" -dir "$demo/archive" -source local-example-docs &&
./bin/arcindex -dir "$demo/archive"
./bin/hymnserve -index "$demo/none.sqlite" -archive-dir "$demo/archive"
```

In a second terminal:

```sh
curl --noproxy '*' 'http://127.0.0.1:8080/archive/?q=harborlight'
```

The search result links to a reader page; fetch it with `curl --noproxy '*'`, and fetch the `/archive/asset/...` image link from it. Every page loads only its own stylesheet and archived images. For a stricter check, run the server and `curl` inside `unshare -rn`, which has no network.

Backup and restore: copy `archives/`, `assets/` and the archive config to a separate physical device while no `arcingest` is running. `archive-state.sqlite` is optional (losing it only means sources are checked again). `archive.sqlite` is not backed up; rebuild it with `arcindex` after a restore.

## Container

Build the image with `podman build -t msearch -f Containerfile .`. It holds `hymncrawl`, `hymnindex`, `hymnserve` and `arcingest`, runs as a non-root user, and keeps all data in the `/data` volume; no index or state is baked in. Use a named volume (`-v msearch-data:/data`). For a bind mount under rootless podman, use `-v "$PWD/data:/data:Z,U"`.

Crawl and index inside the volume by overriding the entrypoint. This example imports the synthetic fixtures, so it mounts a config and fixture directory:

```sh
podman run --rm -v msearch-data:/data \
  -v ./config/sources.example.json:/config/sources.json:ro,Z \
  -v ./testdata/sources/synthetic:/fixtures:ro,Z \
  --entrypoint hymncrawl msearch -config /config/sources.json -fixtures /fixtures -state /data/state.sqlite
podman run --rm -v msearch-data:/data --entrypoint hymnindex msearch -state /data/state.sqlite -out /data/search.sqlite
```

To crawl the real sources live instead:

```sh
podman run --rm -v msearch-data:/data -v ./config/sources.json:/config/sources.json:ro,Z --entrypoint hymncrawl msearch -config /config/sources.json -state /data/state.sqlite -max-requests 20000 -max-duration 24h
```

Serve on the host's loopback only. The container listens on `0.0.0.0:8080` inside its own network namespace; `-p 127.0.0.1:...` keeps it off the host's other interfaces:

```sh
podman run -d --name msearch -v msearch-data:/data -p 127.0.0.1:8080:8080 msearch
```

To serve SearXNG on a shared podman network instead, skip `-p` and join the network SearXNG's container uses (`<net>`):

```sh
podman run -d --name msearch -v msearch-data:/data --network <net> --network-alias msearch msearch
```

Sample SearXNG `settings.yml` engine entry:

```yaml
engines:
  - name: msearch
    engine: json_engine
    shortcut: ms
    categories: general
    paging: true
    search_url: http://msearch:8080/search?q={query}&pageno={pageno}&format=json
    results_query: results
    url_query: url
    title_query: title
    content_query: content
    timeout: 3.0
```

In this engine entry, `pageno` is 1–50, title and URL are required, and content is a plain-text snippet.

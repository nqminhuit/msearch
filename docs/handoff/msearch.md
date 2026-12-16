# msearch handoff

## Board

Set `msearch`, conductor `msearch-conductor`. Work: the offline knowledge archive, per [docs/TASKS.md](../TASKS.md) and the brief [docs/msearch-offline-knowledge-implementation.md](../msearch-offline-knowledge-implementation.md). "Merged" means merged into `master`. A1–A4 are merged and the archive is usable in the browser; no worker sessions are running.

| Ticket | Goal | State | PR | Blocker | Next |
|---|---|---|---|---|---|
| A1 | Archive config, file layout, `archive-state.sqlite` (`migrations/archive/`), run lock, disk checks | merged (4b070e2) | [#35](https://github.com/nqminhuit/msearch/pull/35) | – | done; API notes in `docs/handoff/A1.md` |
| A2a | `arcingest import`/`status`: local HTML and Markdown, extraction, sanitizing, path safety, idempotent, run reports (`0002`). Session `A2` | merged (dcee376) | [#36](https://github.com/nqminhuit/msearch/pull/36) | – | done; APIs and known limits in `docs/handoff/A2.md` |
| A2b | Local image assets: store method with limit checks, SHA-256 dedup, `src` rewrite to `/archive/asset/<sha256>`; `data:` images become assets (minh) | merged (96b2a3e) | [#38](https://github.com/nqminhuit/msearch/pull/38) | – | done; asset API and known limits (no asset GC) in `docs/handoff/A2b.md` |
| A3 | `arcindex` → `archive.sqlite`, archive search package, tokenizer chosen by tests | merged (fc9b0ac); 2,000 invented docs rebuild in ~0.6 s into 13.3 MiB, queries 2–9 ms | [#37](https://github.com/nqminhuit/msearch/pull/37) | – | done; search API in `docs/handoff/A3.md` |
| A4 | `hymnserve -archive-index/-archive-dir`, `/archive/` routes, reader, CSP, README "Offline archive"; local imports show "Tệp gốc: <path>" as text | merged (9af5866) | [#39](https://github.com/nqminhuit/msearch/pull/39) | – | done; notes and the 4 KiB raw-query limit in `docs/handoff/A4.md` |
| You: first real sources | Load SQLite, PostgreSQL, Git, JDK and Go docs; report doc count per source, `du` of the archive, homelab free disk, import time per source, `arcindex` time, `archive.sqlite` size, how search feels; decide B1 before or after A5/A6 | open; conductor gave minh a step-by-step walkthrough (start with SQLite, generic extraction first, then add `exclude` selectors) | – | – | minh |
| A5 | `arcingest archive <url>` via `internal/crawl`, opt-in images, conditional GET, read-time `canonical_url` link resolution (from A4; needs an index and a SchemaVersion bump) | waiting on your load step | – | hard: minh's load step done | start after minh reports the numbers |
| A6 | `arcingest crawl`: scoped discovery, resume, refresh policy, reader stale status (moved from A4) | waiting on A5 | – | hard: A5 merged | start when A5 merges |
| You: DevDocs data | Acquire DevDocs data, check licenses, give format or invented sample | open | – | – | minh, any time |
| B1 | DevDocs adapter for `arcingest import` | waiting on DevDocs data | – | hard: minh's DevDocs step; soft: A5/A6 (`cmd/arcingest`, config schema) | runs beside A5/A6 only if minh decides so |
| B2 | DevDocs README section | waiting on B1 | – | hard: B1 merged | start when B1 merges |
| C1, C2 | Stack Overflow importer and docs | not planned | – | everything above + minh's explicit go-ahead | ask minh after B |

Doc sources for the load step (checked 2026-12-16):
- SQLite: `sqlite-doc-*.zip` from sqlite.org/download.html, public domain.
- PostgreSQL: since v17 the source tarball has no built HTML; use the separate docs tarball in `ftp.postgresql.org/pub/source/vNN.x/` or the distro `postgresql-doc-NN` package. PostgreSQL License.
- Git: `git-htmldocs-*.tar.xz` from kernel.org or the distro `git-doc` package, GPL-2.0.
- JDK: OpenJDK API docs from the distro (`openjdk-21-doc`, Arch `openjdk21-doc`, Fedora `java-21-openjdk-javadoc`), GPL-2.0 with Classpath Exception; not Oracle's download, which has its own license.
- Go: no official HTML download of the standard library API; `$(go env GOROOT)/doc` has the spec and memory model; the API needs a local `pkgsite` mirrored with `wget` (optional, later).
- minh still has to confirm the NUC's distro and the exact PostgreSQL docs tarball name.

## Rules

- Order: a ticket starts only when the tickets it needs are merged; parallel only where minh agreed (A2b with A3; B1 with A5/A6 if he decides so). Oversized tickets are split before planning (A2 became A2a and A2b).
- Workers: brief in `docs/handoff/<KEY>.md` before start, pointing at the earlier tickets' API notes; read brief §2.1 and §2.2 first; branch off `origin/master`; worktrees under `~/worktrees/msearch/`; stacea → chacea → two review rounds, at most 3 rounds, then ask minh; `make fmt-check vet test test-race build` before merge; clean up worktree and branch after merge.
- Hymn behaviour stays unchanged: no edits to `migrations/state/`, hymn SchemaVersion, `crawl.yml`, `publish-index.sh`, `/`, `/search` or `/readyz`. Invented fixtures only. No new dependency beyond `bluemonday` (with its `aymerick/douceur` and `gorilla/css`) and `goldmark` without asking minh.
- Merging: a worker squash-merges its own PR after review and CI pass, only with minh's OK in that worker's pane. A PR that must not merge yet goes back to draft.
- Sessions: the conductor stops finished sessions without asking (minh). Workers leave `docs/handoff/<KEY>.md` uncommitted; the conductor commits them with the board and ticks `docs/TASKS.md`.
- GitHub: `GH_CONFIG_DIR=~/.config/gh-personal gh ...` (reaches `nqminhuit/msearch`). Never run `gh auth login/logout/switch`.

The hymn work (T1–T24) is all merged; its board is in git history.

## Conductor handoff

- Waiting on minh: the load step and its numbers, the B1-before-A5/A6 decision, and the DevDocs data step.
- Next starts: A5 when minh reports the numbers (its brief must include the `canonical_url` read-time lookup from `docs/handoff/A4.md`); B1 when the DevDocs data is in. A6 also takes the reader stale status.
- Small doc fix for the next ticket that touches the README: its Container section lists the image's binaries without `arcindex`, which the image does include.

# msearch handoff

## Board

Set `msearch`, conductor `msearch-conductor`. Work: the offline knowledge archive, per [docs/TASKS.md](../TASKS.md) and the brief [docs/msearch-offline-knowledge-implementation.md](../msearch-offline-knowledge-implementation.md). "Merged" means merged into `master`. Each ticket has its own branch off `master` and follows the stacea → chacea → two review rounds flow. The chain is strict: a ticket starts only when the tickets it needs are merged (minh, 2026-12-15). A2 was split into A2a and A2b; after A2a, A2b and A3 run in parallel (minh, 2026-12-15). The conductor stops finished sessions without asking (minh).

| Ticket | Goal | State | PR | Blocker | Next |
|---|---|---|---|---|---|
| A1 | Archive config, file layout, `archive-state.sqlite` (`migrations/archive/`), run lock, disk checks | merged (4b070e2) | [#35](https://github.com/nqminhuit/msearch/pull/35) | – | done; API notes in `docs/handoff/A1.md`; session stopped |
| A2a | `arcingest import`/`status`: local HTML and Markdown, extraction, sanitizing, path safety, idempotent, run reports (`0002`). Session `A2` | merged (dcee376) | [#36](https://github.com/nqminhuit/msearch/pull/36) | – | done; APIs in `docs/handoff/A2.md`; worktree and branch cleaned up; session stopped |
| A2b | Local image assets: store method with limit checks, SHA-256 dedup, `src` rewrite to `/archive/asset/<sha256>`, missing assets reported | merged (96b2a3e); `data:` images become assets (minh) | [#38](https://github.com/nqminhuit/msearch/pull/38) | – | done; asset API in `docs/handoff/A2b.md`; worktree and branch cleaned up; session stopped |
| A3 | `arcindex` → `archive.sqlite`, archive search package, tokenizer chosen by tests | merged (fc9b0ac); 2,000 docs rebuild ~0.6 s, 13.3 MiB snapshot, queries 2–9 ms | [#37](https://github.com/nqminhuit/msearch/pull/37) | – | done; A4 search API in `docs/handoff/A3.md`; worktree and branch cleaned up; session stopped |
| A4 | `hymnserve -archive-index/-archive-dir`, `/archive/` routes, reader, CSP, README | merged (9af5866); first usable release | [#39](https://github.com/nqminhuit/msearch/pull/39) | – | done; notes in `docs/handoff/A4.md`; worktree and branch cleaned up; session stopped |
| You: first real sources | Load Go, SQLite, PostgreSQL, Git, JDK docs; record numbers (doc count, disk, import and rebuild time, search feel, homelab free disk); decide B1 before or after A5/A6 | open (README "Offline archive" has the steps) | – | – | minh |
| A5 | `arcingest archive <url>` via `internal/crawl`, opt-in images, conditional GET, read-time `canonical_url` link resolution (from A4; index + SchemaVersion bump) | waiting on your load step | – | hard: minh's load step done | start after minh reports the numbers |
| A6 | `arcingest crawl`: scoped discovery, resume, refresh policy, reader stale status (moved from A4) | waiting on A5 | – | hard: A5 merged | start when A5 merges |
| You: DevDocs data | Acquire DevDocs data, check licenses, give format or invented sample | open | – | – | minh |
| B1 | DevDocs adapter for `arcingest import` | waiting on A4 + DevDocs data | – | hard: A4 merged and minh's DevDocs step; soft: A5/A6 (`cmd/arcingest`, config schema) | may run beside A5/A6 if minh decides so |
| B2 | DevDocs README section | waiting on B1 | – | hard: B1 merged | start when B1 merges |
| C1, C2 | Stack Overflow importer and docs | not planned | – | everything above + minh's explicit go-ahead | ask minh after B |

Rules for every worker: read brief §2.1 and §2.2 first; no edits to `migrations/state/`, hymn SchemaVersion, `crawl.yml`, `publish-index.sh`, `/` or `/search`; invented fixtures only; no new dependency beyond `bluemonday` and `goldmark` without asking minh; `make fmt-check vet test test-race build` before merge; worktrees under `~/worktrees/msearch/`.

Merging: a worker may squash-merge its own PR after review and CI pass, but only with minh's OK in that worker's pane.

GitHub: on this machine use `GH_CONFIG_DIR=~/.config/gh-personal gh ...` (reaches `nqminhuit/msearch`). Never run `gh auth login/logout/switch`.

Handoff files: workers leave their `docs/handoff/<KEY>.md` edits uncommitted; the conductor commits them with the board.

The hymn work (T1–T24) is all merged; its board is in git history before this commit.

## Conductor handoff

- State (2026-12-16): A1–A4 merged (#35–#39); no worker sessions running. Milestone A is usable after A4.
- Waiting on minh: the "load the first real sources" step (README "Offline archive"), the numbers it produces, and the B1-before-A5/A6 decision. Also the DevDocs data step for B1, any time.
- Next starts: A5 after minh's load step (brief must include the `canonical_url` read-time link lookup from `docs/handoff/A4.md`); B1 after A4 + DevDocs data, in parallel with A5/A6 only if minh says so (soft overlap: `cmd/arcingest`, config schema). A6 also takes the reader stale status.
- Per-ticket APIs and limits: `docs/handoff/A1.md`, `A2.md`, `A2b.md`, `A3.md`, `A4.md`. Brief every new worker in `docs/handoff/<KEY>.md` and point it at the relevant ones.
- minh's standing rules: strict chain except agreed parallel pairs; stop finished sessions without asking; merges only with minh's OK in the worker pane; max 3 review rounds, then ask minh.

# msearch handoff

## Board

Set `msearch`, conductor `msearch-conductor`. Work: the offline knowledge archive, per [docs/TASKS.md](../TASKS.md) and the brief [docs/msearch-offline-knowledge-implementation.md](../msearch-offline-knowledge-implementation.md). "Merged" means merged into `master`. Each ticket has its own branch off `master` and follows the stacea → chacea → two review rounds flow. The chain is strict: a ticket starts only when the one before it is merged (minh, 2026-12-15).

| Ticket | Goal | State | PR | Blocker | Next |
|---|---|---|---|---|---|
| A1 | Archive config, file layout, `archive-state.sqlite` (`migrations/archive/`), run lock, disk checks | ready for review; 2 rounds done; local make green; CI running | [#35](https://github.com/nqminhuit/msearch/pull/35) | needs minh: merge OK in A1 pane after CI is green | merge; then start A2 (API for A2 in `docs/handoff/A1.md`) |
| A2 | `arcingest import`/`status`: local HTML and Markdown, sanitizing, assets, path safety, idempotent | waiting on A1 | – | hard: A1 merged into `master` | start when A1 merges; worker checks size first and splits (e.g. A2b assets/path safety) if over about a week |
| A3 | `arcindex` → `archive.sqlite`, archive search package, tokenizer chosen by tests | waiting on A2 | – | hard: A2 merged | start when A2 merges |
| A4 | `hymnserve -archive-index/-archive-dir`, `/archive/` routes, reader, CSP, README | waiting on A3 | – | hard: A3 merged | start when A3 merges |
| You: first real sources | Load Go, SQLite, PostgreSQL, Git, JDK docs; record numbers; decide B1 before or after A5/A6 | waiting on A4 | – | A4 merged | minh |
| A5 | `arcingest archive <url>` via `internal/crawl`, opt-in images, conditional GET | waiting on A4 + your load step | – | hard: A4 merged | start after minh's load step |
| A6 | `arcingest crawl`: scoped discovery, resume, refresh policy | waiting on A5 | – | hard: A5 merged | start when A5 merges |
| You: DevDocs data | Acquire DevDocs data, check licenses, give format or invented sample | open | – | – | minh |
| B1 | DevDocs adapter for `arcingest import` | waiting on A4 + DevDocs data | – | hard: A4 merged and minh's DevDocs step; soft: A5/A6 (`cmd/arcingest`, config schema) | may run beside A5/A6 if minh decides so |
| B2 | DevDocs README section | waiting on B1 | – | hard: B1 merged | start when B1 merges |
| C1, C2 | Stack Overflow importer and docs | not planned | – | everything above + minh's explicit go-ahead | ask minh after B |

Rules for every worker: read brief §2.1 and §2.2 first; no edits to `migrations/state/`, hymn SchemaVersion, `crawl.yml`, `publish-index.sh`, `/` or `/search`; invented fixtures only; no new dependency beyond `bluemonday` and `goldmark` without asking minh; `make fmt-check vet test test-race build` before merge; worktrees under `~/worktrees/msearch/`.

Merging: a worker may squash-merge its own PR after review and CI pass, but only with minh's OK in that worker's pane.

GitHub: on this machine use `GH_CONFIG_DIR=~/.config/gh-personal gh ...` (reaches `nqminhuit/msearch`). Never run `gh auth login/logout/switch`.

Handoff files: workers leave their `docs/handoff/<KEY>.md` edits uncommitted; the conductor commits them with the board.

The hymn work (T1–T24) is all merged; its board is in git history before this commit.

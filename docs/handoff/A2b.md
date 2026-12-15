# A2b handoff

## Conductor brief

- Conductor: `msearch-conductor`, set `msearch`. Report progress to it as `STATUS A2b: <state> | next | blocked | needs user`.
- Ticket: A2b in `docs/TASKS.md` (local image assets), branch `feat/archive-assets` off `master`. Read brief §2.1, §2.2, §4.3, §5, §6.2 first, then `docs/handoff/A2.md` "API for A2b" and `docs/handoff/A1.md`.
- Why now: A2a merged (#36, dcee376). You run in parallel with A3 (session `A3`); A4 needs both.
- Decided: asset writes go through a new store method with the same limit checks (`max_asset_bytes`); rewrite kept relative `src` to `/archive/asset/<sha256>` (A4's route); migration `0003` if needed, never edit `0001`/`0002`. No remote fetching (that is A5).
- Ask minh in your plan: should `data:` images become assets, or stay dropped as partial?
- Overlap with A3 (soft): you own `internal/arcdoc`, `internal/arcimport` and store writes in `internal/archive`; A3 owns `cmd/arcindex`, the archive search package, Makefile/Containerfile. If either needs the other's area (e.g. `arcdoc.PlainText`), message the other session and copy me. Whoever merges second rebases.
- Flow: plan → minh approves here → stacea → chacea → two review rounds → `make fmt-check vet test test-race build`. Merge only with minh's OK in this pane. Clean up your worktree and branch after merge.
- gh: `GH_CONFIG_DIR=~/.config/gh-personal gh ...`. Worktree under `~/worktrees/msearch/`. Leave this file uncommitted; record what A4 needs here.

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

## Task

A2b, local image assets (`docs/TASKS.md`). Done: merged as [#38](https://github.com/nqminhuit/msearch/pull/38), ticked in TASKS.md by the conductor (uncommitted). Plan: `~/worktrees/msearch/A2b-plan.md` (approved by minh; `data:` images become assets).

## Done

- PR #38 merged into `master` as 96b2a3e with minh's OK in this pane. CI green; `make fmt-check vet test test-race build` passed on head 71fc321 after rebasing onto A3's merge (fc9b0ac).
- Commits: fe2a943 production; d2cbc2b tests; f0306df, 38fba6f review test fixes; e048975 round-3 fixes (a remote image behind a `data:` placeholder now warns and marks partial; image warning labels are quoted when non-printable and capped at 200 bytes); 71fc321 their tests.
- Three review rounds done. Mutations of the key checks (outside root, hidden, symlink, quota stop, resolve after validation, Status v2 gating, reconcile, usage, srcset, `data:` pre-decode bound) each fail a test.
- Cleanup: worktree `~/worktrees/msearch/msearch-a2b-assets` and local branch removed; remote branch deleted on merge.

## Gaps

- None. Working tree has only conductor-owned uncommitted edits (`docs/TASKS.md`, this file).

## Context for continuing (API for A4)

- Stored documents reference images only as `src="/archive/asset/<sha256>"` (`archive.AssetURLPrefix`, lowercase hex). Remote images are dropped (A5). A failed image is dropped with a warning like `image missing: images/x.png` and the document is `partial`.
- Serve `/archive/asset/<sha>` via `archive.AssetFile(dir, sha) (path, contentType, error)`: validates `^[0-9a-f]{64}$`, wraps `ErrNotFound` for invalid or missing, requires a regular file (Lstat), takes no lock. Types: `image/png`, `image/jpeg`, `image/gif`, `image/webp`, sniffed at write time. Serve with that type and `X-Content-Type-Options: nosniff`.
- Layout `assets/<sha[:2]>/<sha>.<png|jpg|gif|webp>`; `Reconcile` removes staged `.<sha>.<ext>.new` files.
- Writers: `Store.PutAsset(ctx, data) (AssetResult, error)`; errors `ErrAssetTooLarge`, `ErrUnsupportedAsset`, `ErrQuotaExceeded`, `ErrLowDiskSpace`. Importer resolution is in `internal/arcimport/asset.go`; image candidate choice (`data-src`, `src`, best `srcset`, then `data:`) in `internal/arcdoc/images.go`.
- `arcdoc.Rules.Images` nil keeps A2a behaviour; `arcdoc.PlainText` ignores images.
- State DB schema v3 (migration 0003): `import_runs` gains `assets_stored`, `assets_reused`, `asset_bytes_stored`, `assets_failed`; `archive.Status` reads v2 DBs with them as zero. `arcingest` prints them.

## Next steps

1. Start A4 (`feat/archive-reader` off `origin/master`) from `docs/TASKS.md` A4; read this section and A3's search API in `docs/handoff/A3.md`.
2. For the asset route, use `archive.AssetFile` and add `img-src 'self'` to the archive CSP only.

## Watch out

- Known limits: no asset GC (a changed image orphans the old asset); a quota hit on a later image of a document leaves its earlier images orphaned; assets are trusted by name and size, not re-hashed; a file swapped for a FIFO between Lstat and open could hang an import (same window as A2a, needs write access to the import root).
- An authored `src="/archive/asset/..."` in a source page is resolved as a root path, so it ends up `missing`, never passed through.
- Merging needs minh's OK in the worker pane.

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

## State (2026-12-15)

- Plan approved by minh (`~/worktrees/msearch/A2b-plan.md`); `data:` images become assets (minh).
- PR #38 on `feat/archive-assets`, rebased onto master fc9b0ac (after A3/#37), head 71fc321, marked ready after review round 3. CI green; `make fmt-check vet test test-race build` passes locally on 71fc321.
- Commits: fe2a943 production (stacea); d2cbc2b tests, f0306df and 38fba6f review-round test fixes (chacea); e048975 round-3 fixes (remote image behind a `data:` placeholder now warns and marks partial; image warning labels quoted when non-printable and capped at 200 bytes) and 71fc321 their tests.
- Reviews: rounds 1–3 done (3 is the last under CLAUDE.md). Mutations of the outside-root, hidden, symlink, quota-stop, resolve-after-validation, Status v2 gating, reconcile, usage, srcset and data pre-decode checks are each caught by a test; round-3 tests were red-checked against 38fba6f.
- Waiting for minh's merge OK in this pane. After merge: remove worktree `~/worktrees/msearch/msearch-a2b-assets` and branch `feat/archive-assets`.

## Known limits

- No asset GC: a changed image leaves the old asset orphaned (counted in usage).
- If a document has several images and the quota is hit on a later one, the earlier ones stay as orphans; the document is not written and the run stops.
- An asset path checked by Lstat could be swapped for a FIFO before the open (same window as A2a's document reads); needs write access to the import root.
- Existing assets are trusted by name and size only (not re-hashed).

## API for A4 (reader)

- Stored documents reference images only as `src="/archive/asset/<sha256>"` (`archive.AssetURLPrefix`), lowercase hex SHA-256. Remote images are dropped (A5); failed images are dropped with a document warning and the document is `partial`.
- Serve `/archive/asset/<sha>` with `archive.AssetFile(dir, sha) (path, contentType, error)`: validates `^[0-9a-f]{64}$`, returns `ErrNotFound` (wrapped) for invalid or missing, Lstat-checks a regular file, takes no lock. Types: `image/png`, `image/jpeg`, `image/gif`, `image/webp` (sniffed at write time). Serve with that content type and `X-Content-Type-Options: nosniff`; re-sniffing on serve is optional.
- Layout: `assets/<sha[:2]>/<sha>.<png|jpg|gif|webp>`; staged `.<sha>.<ext>.new` files are removed by `Reconcile`.
- Writers: `Store.PutAsset(ctx, data) (AssetResult, error)`; errors `ErrAssetTooLarge`, `ErrUnsupportedAsset`, plus `ErrQuotaExceeded`/`ErrLowDiskSpace`.
- `arcdoc.Rules.Images` (an `ImageFunc`) is nil-safe: nil keeps A2a behaviour; `arcdoc.PlainText` ignores images.
- State DB schema v3 (migration 0003): `import_runs` gains `assets_stored`, `assets_reused`, `asset_bytes_stored`, `assets_failed`. `archive.Status` reads v2 DBs with these as zero.

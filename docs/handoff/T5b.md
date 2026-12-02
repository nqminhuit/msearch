# T5b

## Conductor brief

Conductor: `msearch-conductor`, set `msearch`. Spec and notes: `docs/handoff/msearch.md`; T5a's API, schedule and decisions: `docs/handoff/T5a.md`. Branch off `master`; stacea → chacea → review → draft PR. Every `gh` call: `GH_CONFIG_DIR=~/.config/gh-personal gh ...`; never `gh auth login/logout/switch`. Merge (squash) only after review, green CI and minh's confirmation in your pane. Leave handoff edits uncommitted for the conductor. Send `STATUS T5b: <state> | next | blocked | needs user` to `msearch-conductor` at plan done, PR, merge, and when blocked.

- **Why now:** T5a (live loop) is merged; the full crawl (~14–18 h) should not refetch unchanged pages on later runs.
- **Decided:** skip pages whose feed/sitemap `updated` is not newer than our last fetch; otherwise conditional GET (`If-None-Match`/`If-Modified-Since`), treating 304 as unchanged. Next free migration is `0005`. Tests use `httptest` only.
- **Coordination:** ask `T5a` about its API; T7 runs the trial after you.

## Task

T5b, skip unchanged pages (feed `updated` time, conditional GET), msearch (no ticket; owner minh). Status: **done**, merged (squash) as 37703d3 via [#10](https://github.com/nqminhuit/msearch/pull/10).

## Done

- Production cebbd60 (stacea); tests e2355df, a2bcba0 (chacea); squashed into `master` as 37703d3. Two review rounds; CI green on a2bcba0; merged by minh.
- Branch `t5b-skip-unchanged` (local and remote) and worktree `~/worktrees/msearch/msearch-t5b` removed.

## Gaps

- `msearch.md` Overlaps still says "T5a takes `0005` if it needs one; T5b takes the next free number". `0005` is now T5b's (`0005_listed_updated.sql`); the next free migration is `0006`. The board is the conductor's to fix.

## Context for continuing

- **Files:** `migrations/state/0005_listed_updated.sql`; `internal/state/revisit.go` (`URLSeed`/`URLState` `ListedUpdatedAt`/`ListedSeenAt`, `QueueURL` keeps the newest of each, `DeferURL` moves only `next_fetch_at`); `internal/crawl/live.go` (`extractionVersion`, XML-first `nextDue`, `queue(..., updated)`, `hintUnchanged`, skip/conditional GET/304 in `process`).
- **Skip rule (hymns only):** no request when the extraction is current (same `ParserVersion`, stored hash, a past success), the last fetch was success/304, the feed/sitemap hint is not newer than `last_success_at`, the hint was seen within 48 h, and the last success is under 180 d old. Otherwise a conditional GET with the stored ETag/Last-Modified (only when the extraction is current); 304 → `not-modified`, +30 d. Discovery URLs stay unconditional.
- **ParserVersion** = `extract.Version + "+" + 12 hex of sha256(content, exclude)`: a selector change refetches every hymn of that source; seed/follow/pages changes don't.
- **Ordering:** due sitemap/feed URLs run before other kinds; listings are not prioritized.
- Hints more than 1 h in the future are ignored; hints are rounded up to the second.
- `LiveSummary.NotModified` / `.Unchanged` and log keys `not_modified` / `unchanged`.
- **Verified:** `make fmt-check vet test` (needs `-tags sqlite_fts5`; plain `go test ./...` fails in `internal/web` with "no such module: fts5"). Mutation checks: removing any skip guard (`current`, `lastOK`, freshness, 180-d cap, future-hint filter, XML-first, 304 case, validators) fails a test in `internal/crawl/live_test.go`.

## Next steps

1. T7 (`docs/handoff/T7.md`): in the ~50-request trial, check the `not_modified`/`unchanged` counts and whether truongca/dieuca send `ETag`/`Last-Modified` (without them a revisit is a full GET).
2. Optional follow-up: let a newer feed hint pull a hymn's revisit forward; today a changed page still waits for its 30-day revisit. If done, avoid pulling a URL already attempted in the run (it would fail with `ErrAlreadyAttempted`).

## Watch out

- Hints that never move (Atom `published` fallback, RSS `pubDate`, date-only `lastmod` parsed as midnight UTC) are trusted for up to 180 d; edits to such pages can stay unseen that long. dieuca's Atom `updated` is fine; truongca has no feed.
- Skips need the feed seen within 48 h; XML-first ordering refreshes feeds at the start of each run, so infrequent runs still skip.
- A post deleted from the feed loses hint freshness after 48 h, so its next revisit is a real request that sees the 404.
- The first run after this merge refetches every stored hymn once (the ParserVersion format changed). No full crawl had run yet.

# T5b

## Conductor brief

Conductor: `msearch-conductor`, set `msearch`. Spec and notes: `docs/handoff/msearch.md`; T5a's API, schedule and decisions: `docs/handoff/T5a.md`. Branch off `master`; stacea → chacea → review → draft PR. Every `gh` call: `GH_CONFIG_DIR=~/.config/gh-personal gh ...`; never `gh auth login/logout/switch`. Merge (squash) only after review, green CI and minh's confirmation in your pane. Leave handoff edits uncommitted for the conductor. Send `STATUS T5b: <state> | next | blocked | needs user` to `msearch-conductor` at plan done, PR, merge, and when blocked.

- **Why now:** T5a (live loop) is merged; the full crawl (~14–18 h) should not refetch unchanged pages on later runs.
- **Decided:** skip pages whose feed/sitemap `updated` is not newer than our last fetch; otherwise conditional GET (`If-None-Match`/`If-Modified-Since`), treating 304 as unchanged. Next free migration is `0005`. Tests use `httptest` only.
- **Coordination:** ask `T5a` about its API; T7 runs the trial after you.

## State

PR [#10](https://github.com/nqminhuit/msearch/pull/10), branch `t5b-skip-unchanged` (worktree `~/worktrees/msearch/msearch-t5b`). Production cebbd60 (stacea); tests e2355df, a2bcba0 (chacea). Two review rounds passed: round 2 mutation checks found three untested guards (`lastOK`, extraction `current` before skip, 180-day cap); a2bcba0 pins each (verified red under mutation). CI green on a2bcba0; marked ready. Merge (squash) waits for minh in this pane.

## API (for T7)

- Migration `0005_listed_updated.sql`: `urls.listed_updated_at` (newest feed/sitemap `updated`/`lastmod` for a hymn) and `urls.listed_seen_at` (when a discovery fetch last reported it). `state.URLSeed`/`URLState` gain `ListedUpdatedAt`, `ListedSeenAt`; `QueueURL` keeps the newest of each on rediscovery. New `Store.DeferURL(ctx, id, next)` moves only `next_fetch_at`.
- `LiveSummary` gains `NotModified` (hymn 304s) and `Unchanged` (hymns skipped with no request); both are in the "crawl finished" log line.
- Hymn `ParserVersion` is now `extract.Version + "+" + 12 hex of sha256(content, exclude)` (`extractionVersion`). A selector change forces an unconditional refetch of every hymn of that source; seeds/follow/pages changes don't.

## Decisions

- Hymn URLs only; discovery (sitemap/feed/listing) stays unconditional so hints and links refresh.
- A due hymn is skipped (no request, history untouched, rescheduled +30 d) only when: extraction is current (same `ParserVersion`, stored hash, a past success), last fetch was success/304, the hint is not newer than `last_success_at`, the hint was seen within 48 h, and the last success is under 180 days old. Otherwise a conditional GET with the stored ETag/Last-Modified when the extraction is current (an invalid validator is dropped individually); 304 → `not-modified`, +30 d.
- Due sitemap/feed URLs are processed before any other kind so hints are fresh before hymns are judged. Listings are not prioritized (keeps the T7 trial from spending its budget on truongca listings).
- Hints more than 1 h in the future are ignored; hints are rounded up to the second.
- A newer hint does not pull a hymn's revisit forward; a changed page still waits for its 30-day revisit (then a conditional GET). Possible follow-up.

## Notes for T7

- 180-day cap: hints that never move (Atom entries without `updated` fall back to `published`; RSS `pubDate`; date-only sitemap `lastmod` parsed as midnight UTC) would otherwise skip edits forever; with the cap such pages are revalidated at least every ~180 days. dieuca's Atom `updated` is fine; truongca has no feed (conditional GET only). Check live whether truongca/dieuca send `ETag`/`Last-Modified` at all; without them a revisit is a full GET.
- Hint freshness assumes runs at least every ~48 h for skips to apply; with less frequent runs feeds are refetched first in each run anyway (XML-first), so hints are fresh again before hymns are judged.
- A deleted post drops out of the feed: its hint goes stale after 48 h, so the next revisit is a real request and sees the 404.

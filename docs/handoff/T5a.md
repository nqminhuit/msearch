# T5a

## Conductor brief

Conductor: `msearch-conductor`, set `msearch`. Spec, API notes and risks: `docs/handoff/msearch.md`. Branch off `master`; stacea → chacea → review → draft PR. Every `gh` call: `GH_CONFIG_DIR=~/.config/gh-personal gh ...`; never `gh auth login/logout/switch`. Merge (squash) only after review, green CI and minh's confirmation in your pane. Leave handoff edits uncommitted for the conductor. Send `STATUS T5a: <state> | next | blocked | needs user` to `msearch-conductor` at plan done, PR, merge, and when blocked.

- **Why now:** T1, T2, T3, T4 and T10 are merged; this wires them into a live crawl.
- **Decided:** use T3 parsers, `extract.Extract`, mode `text`; bypass the fixture-only guards; fixture mode stays. Handle every T5a note on the board (charset, Blogger feed size, TTL-0 robots, origin mismatch). Tests use `httptest` only: no real-site fetches (T7, with minh).
- **Coordination:** T5b (skip unchanged pages) follows you; don't build conditional GET. If you need a migration take `0005`.

## State

PR [#8](https://github.com/nqminhuit/msearch/pull/8), branch `t5a-live-crawl` (worktree `~/worktrees/msearch/msearch-t5a`). Production commits: 5d47278 (loop), fba0b91 (wait out robots expiry), 50dbc48 (`minSpacing` 5 s, minh), e19d2d5 (never reschedule inside the run). Tests: 4dbd3aa, 0d5c3e8 (reschedule fix). Two review rounds passed; CI green on 0d5c3e8; PR is ready. Squash-merge needs minh's confirmation in this pane.

## API (for T5b, T7)

- `crawl.RunLive(ctx, store, crawl.LiveConfig{UserAgent, MaxRequests, MaxDuration, ConfigHash, Sources []LiveSource}, logger) (LiveSummary, error)`. `LiveSource{ID, Origin, LyricMode, ConfigHash, Seeds, RobotsSitemaps, Rules sources.LinkRules, Content, Exclude}`. `LiveSummary{RunID, Outcome, Fetched, Saved, ParserFailures, Fallbacks, Queued, Skipped}`.
- `RunLive` checks provenance, upserts sources, starts and always finishes the `crawl_runs` row. Outcomes: `done`, `interrupted`, `max-duration`, `max-requests`, `sources-stopped`, `error`.
- CLI: `hymncrawl -config C -state S [-max-requests N (60)] [-max-duration D (15m)]`. A config with only the synthetic source is fixture mode (unchanged); otherwise every source must be a web source with the same `user_agent`. Rerun with the same `-state` to resume.
- `crawl.Config.MaxRequests` sets the per-run and per-host-per-run caps; the per-host daily cap is `max(100, MaxRequests)`. `MaxDuration` replaces the 15 min run timeout. New `Fetcher.InScope`, `Fetcher.Sitemaps`, `Fetcher.Deadline`, `Result.ContentType`, `state.ErrURLConflict`.
- Schedule: hymn 30 d, discovery (sitemap, feed, listing) 24 h, 404/410 7 d, robots-disallowed or out of scope 30 d, failures `1 h << failures` (up to 7 d). Every `NextFetchAt` is clamped to at least the run end, because a URL can be attempted only once per run.
- For T5b: ETag and Last-Modified are stored on success but never sent. Feed `updated` times are parsed by T3 but not stored or used.

## Decisions

- Robots: a policy with TTL < 1 h (`no-cache`, `max-age=0`, `Expires` ≤ `Date`, `no-store`) is reused in memory for 1 h within a run and never persisted (minh approved). robots.txt may be refetched in the same run after expiry. When pacing would run past expiry, the fetcher waits for the expiry and refetches robots.
- `minSpacing` 5 s plus ≤ 3 s jitter (minh). About 8k pages take 14–18 h; use e.g. `-max-requests 20000 -max-duration 24h`.
- XML cap 50 MiB (sitemap protocol limit) in both the fetcher and the T3 parser, for Blogger `max-results=500` feeds.
- HTML that is valid UTF-8 is used as is; otherwise `x/net/html/charset` converts it using Content-Type and `<meta>`. Non-UTF-8 XML is a parser failure.
- Origin mismatch is detected, not rescued: a WARN when a feed keeps no entries but skipped some, or when every robots `Sitemap:` hint is off-origin. XML entries are classified with `follow`/`pages`.

## Notes for T7

- A redirected hymn is stored under its final URL and the original is marked failed for 30 d. If the original already had a stored hymn, that copy stays in the index as a duplicate.
- The 20 s request timeout may be short for multi-MB Blogger feeds; check it live.
- `max-duration` is also the outcome when a long `Crawl-delay` or a persisted spacing gate passes the run end.
- A page whose `content` selectors match nothing is stored from the body fallback with a WARN "template drift?"; watch the `fallbacks` count in the summary log.

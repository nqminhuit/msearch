# T5a

## Task

T5a: `hymncrawl` live crawl loop, resume, caps. Set `msearch`, conductor `msearch-conductor`, owner minh, no ticket. Status: done, merged. PR [#8](https://github.com/nqminhuit/msearch/pull/8).

## Done

- Merged (squash) into `master` as 5b4ce34 after two review rounds, green CI and minh's confirmation. The branch `t5a-live-crawl` and its worktree are deleted locally and on GitHub.
- `internal/crawl/live.go`: `RunLive` loop; `cmd/hymncrawl` live mode with `-max-requests`/`-max-duration`. Fixture mode is unchanged.
- Fetcher: config caps, `InScope`, `Sitemaps`, `Deadline`, `Result.ContentType`; robots reuse within a run; waits for robots expiry; `minSpacing` 5 s.
- XML cap 50 MiB in `crawl` and `sources`; `state.ErrURLConflict`.

## Gaps

None.

## Context for continuing

- API: `crawl.RunLive(ctx, store, LiveConfig{UserAgent, MaxRequests, MaxDuration, ConfigHash, Sources []LiveSource}, logger) (LiveSummary, error)`. `RunLive` checks provenance, upserts sources, and starts and always finishes the `crawl_runs` row. Outcomes: `done`, `interrupted`, `max-duration`, `max-requests`, `sources-stopped`, `error`.
- CLI: `hymncrawl -config C -state S [-max-requests N (60)] [-max-duration D (15m)]`. Every web source must share one `user_agent`. Rerun with the same `-state` to resume.
- Caps: `MaxRequests` sets the per-run and per-host-per-run caps; the per-host daily cap is `max(100, MaxRequests)`.
- Schedule:
  - hymn 30 d, discovery (sitemap, feed, listing) 24 h, 404/410 7 d;
  - robots-disallowed or out of scope 30 d;
  - failures `1 h << failures`, up to 7 d.

  Every `NextFetchAt` is clamped to at least the run end, because a content URL can be attempted only once per run.
- For T5b: ETag and Last-Modified are stored but never sent. Feed `updated` times are parsed by T3 but not stored.
- Robots: a policy with TTL < 1 h (`no-cache`, `max-age=0`, `no-store`) is reused in memory for 1 h within a run and never persisted (minh approved). robots.txt can be refetched after expiry.
- HTML that is valid UTF-8 is used as is; otherwise `x/net/html/charset` converts it. Non-UTF-8 XML is a parser failure.
- Off-origin feed entries and robots `Sitemap:` hints get a WARN; they are not rewritten.
- How it was verified:
  - `internal/crawl/live_test.go`: 27 cases, `httptest` only, fake clock via `runLive(..., fetchOptions)`.
  - CLI tests stub the `runLive` seam.
  - Mutation checks confirmed the key behaviours are caught.

## Next steps

1. T5b (skip unchanged pages) is in progress in `~/worktrees/msearch/msearch-t5b`, branch `t5b-skip-unchanged`, draft PR #10.
2. T7: write the real `sources.json`. Run the ~50-request trial with `-max-requests 50`, then the full crawl with e.g. `-max-requests 20000 -max-duration 24h`; at 5 s plus up to 3 s jitter, about 8k pages take 14–18 h.

## Watch out

- A redirected hymn is stored under its final URL. If the original URL already had a stored hymn, that copy stays as a duplicate.
- The 20 s request timeout may be too short for multi-MB Blogger feeds; check it live in T7.
- `max-duration` is also reported when a long `Crawl-delay` or a persisted spacing gate passes the run end.
- Watch the `fallbacks` count and the "template drift?" WARN. They mean the `content` selectors matched nothing; dieuca should probably use `.post-body`.
- A store validation error in `SaveHymnFetch` aborts the whole run, not just the page.
- Merges and branch deletions need minh's confirmation in the worker pane; a conductor relay is not enough.

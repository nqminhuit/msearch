# T5b

## Conductor brief

Conductor: `msearch-conductor`, set `msearch`. Spec and notes: `docs/handoff/msearch.md`; T5a's API, schedule and decisions: `docs/handoff/T5a.md`. Branch off `master`; stacea → chacea → review → draft PR. Every `gh` call: `GH_CONFIG_DIR=~/.config/gh-personal gh ...`; never `gh auth login/logout/switch`. Merge (squash) only after review, green CI and minh's confirmation in your pane. Leave handoff edits uncommitted for the conductor. Send `STATUS T5b: <state> | next | blocked | needs user` to `msearch-conductor` at plan done, PR, merge, and when blocked.

- **Why now:** T5a (live loop) is merged; the full crawl (~14–18 h) should not refetch unchanged pages on later runs.
- **Decided:** skip pages whose feed/sitemap `updated` is not newer than our last fetch; otherwise conditional GET (`If-None-Match`/`If-Modified-Since`), treating 304 as unchanged. Next free migration is `0005`. Tests use `httptest` only.
- **Coordination:** ask `T5a` about its API; T7 runs the trial after you.

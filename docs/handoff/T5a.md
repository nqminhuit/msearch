# T5a

## Conductor brief

Conductor: `msearch-conductor`, set `msearch`. Spec, API notes and risks: `docs/handoff/msearch.md`. Branch off `master`; stacea → chacea → review → draft PR. Every `gh` call: `GH_CONFIG_DIR=~/.config/gh-personal gh ...`; never `gh auth login/logout/switch`. Merge (squash) only after review, green CI and minh's confirmation in your pane. Leave handoff edits uncommitted for the conductor. Send `STATUS T5a: <state> | next | blocked | needs user` to `msearch-conductor` at plan done, PR, merge, and when blocked.

- **Why now:** T1, T2, T3, T4 and T10 are merged; this wires them into a live crawl.
- **Decided:** use T3 parsers, `extract.Extract`, mode `text`; bypass the fixture-only guards; fixture mode stays. Handle every T5a note on the board (charset, Blogger feed size, TTL-0 robots, origin mismatch). Tests use `httptest` only: no real-site fetches (T7, with minh).
- **Coordination:** T5b (skip unchanged pages) follows you; don't build conditional GET. If you need a migration take `0005`.

# Decisions and open items

Status as of **2026-12-01 UTC**, tracked against [PLAN.md §15](../PLAN.md#15-decisions-to-record-before-starting). See [Phase 0 source review](sources.md) for evidence and per-source dispositions. Examples and defaults in `PLAN.md` are not final project choices.

| Decision | Status / next input |
|---|---|
| Public project name and Go module path | **Deferred.** The project owner needs to confirm the public name and canonical repository/module path. `msearch` is a local working name only. |
| Initial approved site and content-use permissions | **Deferred; none approved.** The manual policy review found copyright restrictions and public operator/removal routes for both candidates. Neither site's notices document permission for the intended crawl or content use, including metadata-only use. Obtain source- and rights-holder-specific clearance before selecting or enabling a live source. |
| Real crawler user-agent and contact | **Deferred; required before any live trial.** Choose a descriptive identity and supply a real, monitored project contact URL or email. None was supplied; the candidate sites' contact pages are not the crawler's contact. |
| Object-store provider, expected monthly cost, and credential method | **Deferred.** Confirm provider, billable usage and budget, and least-privilege authentication. No provisioning or publication for the offline milestone. |
| Production OS/architecture and CPU/RAM/disk budget | **Deferred.** Verify the host and agree on limits that protect existing workloads before deployment. |
| Whether lyrics may be stored and displayed per source | **Deferred.** Both sites point to third-party rights. For each, private storage/indexing and public display (snippets or full text) are separately unverified and not approved. Keep real lyrics out of all project artifacts until the applicable use is cleared. |
| Whether version 1 needs a JSON API | **Deferred.** The planned offline HTML demo does not settle whether production needs a JSON API. |
| Alert destination and person responsible for source-owner requests | **Deferred.** The project owner needs to supply a monitored alert destination and name who will handle attribution, corrections, and removal requests. |

**Milestone A boundary:** The offline demo may use only locally authored synthetic fixtures, without outbound requests or enabling either candidate. This does not satisfy the real-fixture or live-source acceptance criteria. Milestone B's authorized 3–5-request trial remains blocked on permission, source/fixture review, a real crawler contact, and the fetcher safety gates in [PLAN.md §14](../PLAN.md#14-implementation-order-and-completion-gates).

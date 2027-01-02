# GitHub mergeability after a base-only change — January 2, 2027

**No improvement observed.** GraphQL and REST both failed to produce a result for the new PR base in
the 12-minute window. All 432 polling observations and all 12 control observations named the old PR
base. The results are censored: neither API settled in this run, so it does not establish which would
settle first over a longer window.

This is the follow-up to the [October live acceptance](github_mergeability_live_acceptance_20261028.md) for
`GITHUB_MERGEABILITY_FRESHNESS`. The runner is
[in `x/mergeability_freshness`](../x/mergeability_freshness/README.md).

Run `4f4c889e9d` used 18 draft PRs in `agentydragon-agent/ducktape`: three trials per arm per case.
Every fixture had separate branches and an orphan history with only synthetic text files.
Before the push, each of the six REST and six GraphQL fixtures showed a positive with verified parents,
through its assigned API only. The six control PRs received no read probes before or during polling.

The runner advanced 18 base refs in one atomic push from 02:29:02.149 to 02:29:04.769 UTC, leaving
all 18 heads unchanged. The window was 720 seconds from push return, with an interleaved poll of each
active fixture every 20 seconds. Control probes started at the end, alternating which API went first.
The second control probe is not independent of the first. Timings below are from push return to
observation completion, not to the provider's internal calculation.

For either API, a qualifying result requires the **PR's** base SHA to name the pushed base. A positive
also requires exactly the pushed base and unchanged head as test-merge parents. A negative with current
PR refs would remain GitHub-reported. GraphQL's `baseRef.target.oid` is recorded separately from
`baseRefOid`; it does not identify what GitHub evaluated.

## Observations

The 12 polling fixtures each got 36 reads. For the conflict case, both APIs first said
`CONFLICTING` at 21.785–40.546 seconds across trials. Each API then returned 104 such results with
the old PR base over the window, plus three `UNKNOWN` and one stale positive. These are
GitHub-reported conflicts, not proof of the evaluated base and head. For the still-mergeable case,
each API returned 105 positives with the old base and unchanged head as parents, and three
`UNKNOWN`. GraphQL's branch target named the pushed base on all 222 post-push reads, but
`baseRefOid` remained old. All 444 post-push responses named the unchanged head.

End-of-window controls ran from 720.388 to 724.520 seconds. REST returned five `UNKNOWN` and one
positive whose parents included the old base. GraphQL returned six `UNKNOWN`. None met the
freshness condition. Control order (first API): GraphQL on #31, #40 and #43; REST on #34, #37 and #46.

“First expected verdict” below is a raw API response regardless of base; every such response in
the table named the old base. “—” means no observation of that kind. Counts exclude setup and
cleanup. A REST read counts its conditional parent lookup separately; GraphQL includes parents in
the single query.

| Case      | Trial | Arm     |                                                Fork PR number | API     |                                                         Polls |                                                 HTTP requests |                                                  GraphQL cost | First expected verdict (s) | First qualifying result (s) | Last poll (s) |
| --------- | ----: | ------- | ------------------------------------------------------------: | ------- | ------------------------------------------------------------: | ------------------------------------------------------------: | ------------------------------------------------------------: | -------------------------: | --------------------------: | ------------: |
| conflict  |     1 | control | [#31](https://github.com/agentydragon-agent/ducktape/pull/31) | rest    |                                                             1 |                                                             1 |                                                             — |                          — |                           — |       720.643 |
| conflict  |     1 | control | [#31](https://github.com/agentydragon-agent/ducktape/pull/31) | graphql |                                                             1 |                                                             1 |                                                             1 |                          — |                           — |       720.388 |
| conflict  |     1 | graphql | [#30](https://github.com/agentydragon-agent/ducktape/pull/30) | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                     40.546 |                           — |       700.629 |
| conflict  |     1 | rest    | [#29](https://github.com/agentydragon-agent/ducktape/pull/29) | rest    | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) | [#37](https://github.com/agentydragon-agent/ducktape/pull/37) |                                                             — |                     40.250 |                           — |       700.309 |
| conflict  |     2 | control | [#37](https://github.com/agentydragon-agent/ducktape/pull/37) | rest    |                                                             1 |                                                             1 |                                                             — |                          — |                           — |       721.440 |
| conflict  |     2 | control | [#37](https://github.com/agentydragon-agent/ducktape/pull/37) | graphql |                                                             1 |                                                             1 |                                                             1 |                          — |                           — |       721.982 |
| conflict  |     2 | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                     22.057 |                           — |       702.190 |
| conflict  |     2 | rest    | [#35](https://github.com/agentydragon-agent/ducktape/pull/35) | rest    | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 |                                                             — |                     21.785 |                           — |       701.806 |
| conflict  |     3 | control | [#43](https://github.com/agentydragon-agent/ducktape/pull/43) | rest    |                                                             1 |                                                             1 |                                                             — |                          — |                           — |       723.647 |
| conflict  |     3 | control | [#43](https://github.com/agentydragon-agent/ducktape/pull/43) | graphql |                                                             1 |                                                             1 |                                                             1 |                          — |                           — |       723.398 |
| conflict  |     3 | graphql | [#42](https://github.com/agentydragon-agent/ducktape/pull/42) | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                     23.387 |                           — |       703.947 |
| conflict  |     3 | rest    | [#41](https://github.com/agentydragon-agent/ducktape/pull/41) | rest    | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 |                                                             — |                     23.092 |                           — |       703.600 |
| mergeable |     1 | control | [#34](https://github.com/agentydragon-agent/ducktape/pull/34) | rest    |                                                             1 |                                                             1 |                                                             — |                          — |                           — |       720.882 |
| mergeable |     1 | control | [#34](https://github.com/agentydragon-agent/ducktape/pull/34) | graphql |                                                             1 |                                                             1 |                                                             1 |                          — |                           — |       721.165 |
| mergeable |     1 | graphql | [#33](https://github.com/agentydragon-agent/ducktape/pull/33) | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                     21.594 |                           — |       701.499 |
| mergeable |     1 | rest    | [#32](https://github.com/agentydragon-agent/ducktape/pull/32) | rest    | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            71 |                                                             — |                     21.234 |                           — |       701.127 |
| mergeable |     2 | control | [#40](https://github.com/agentydragon-agent/ducktape/pull/40) | rest    |                                                             1 |                                                             2 |                                                             — |                    722.991 |                           — |       722.991 |
| mergeable |     2 | control | [#40](https://github.com/agentydragon-agent/ducktape/pull/40) | graphql |                                                             1 |                                                             1 |                                                             1 |                          — |                           — |       722.302 |
| mergeable |     2 | graphql | [#39](https://github.com/agentydragon-agent/ducktape/pull/39) | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                     22.909 |                           — |       703.255 |
| mergeable |     2 | rest    | [#38](https://github.com/agentydragon-agent/ducktape/pull/38) | rest    | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            71 |                                                             — |                     22.521 |                           — |       702.938 |
| mergeable |     3 | control | [#46](https://github.com/agentydragon-agent/ducktape/pull/46) | rest    |                                                             1 |                                                             1 |                                                             — |                          — |                           — |       724.122 |
| mergeable |     3 | control | [#46](https://github.com/agentydragon-agent/ducktape/pull/46) | graphql |                                                             1 |                                                             1 |                                                             1 |                          — |                           — |       724.520 |
| mergeable |     3 | graphql | [#45](https://github.com/agentydragon-agent/ducktape/pull/45) | graphql | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            36 | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                     24.174 |                           — |       705.482 |
| mergeable |     3 | rest    | [#44](https://github.com/agentydragon-agent/ducktape/pull/44) | rest    | [#36](https://github.com/agentydragon-agent/ducktape/pull/36) |                                                            71 |                                                             — |                     23.868 |                           — |       704.901 |

REST made **329 HTTP requests** for 222 post-push observations, including 107 parent lookups.
GraphQL made **222 HTTP requests** for 222 post-push observations. Each GraphQL query cost one
point, for **222 points** total; the API reported 4,996 remaining after the first post-push read and
4,834 after the last. Baseline establishment added 12 REST requests and six GraphQL requests
(six points). There were no API errors during the comparison. The rate-limit balance is shared
and can refill; the sum uses each response's reported cost.

There is no freshness basis here for switching the Observer to GraphQL. GraphQL can return the
current branch target and merge parents in fewer requests, but the current target alone does not
validate either a stale positive or a reported negative.

## Cleanup and workflow isolation

All 18 fork PRs closed unmerged. The individual leased deletions hit intermittent proxy failures;
four refs remained on the first verification. A fresh remote listing confirmed that all four still
had the recorded SHAs. One atomic deletion with those four exact leases succeeded, and
`git ls-remote --heads` returned no refs under the run prefix. The runner now batches its leased
deletions into one atomic push.

There were zero workflow records during the comparison. GitHub created 18 `Cancel CI for closed PR`
records on closure (`pull_request_target`) from the fork's default branch, despite the orphan
fixtures containing no workflows. All 18 ended in `startup_failure`. The jobs API showed **zero jobs**
across those records. Future runs require Actions to be disabled on the scratch fork before the
runner creates anything; it checks the repository setting without changing it.

# iron-proxy reuse experiment

Executable comparisons against the current [central proxy](../../README.md).
[Findings and remaining gaps](findings.md) are the decision document.

```bash
bbr test //agentplane/egress/x/iron_proxy/... //agentplane/egress/internal/proxy:proxy_test
```

- `comparison_test` imports the pinned Iron packages and characterizes the original transport.
- `patched_comparison_test` runs the same sources with only the response-flush patch, requiring
  initial metadata and an interactive response frame before request EOF.

Known stock limitations are asserted explicitly. Passing these tests does not establish that Iron
can replace the deployed gateway.

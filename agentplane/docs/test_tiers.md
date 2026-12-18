# Test tiers

Decided by the operator, 2026-10-21. A test runs in the cheapest tier that has the real thing it depends on.

| Tier      | What is real                                                                                                                                                       | What it tests                                                                                                         |
| --------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------- |
| Unit      | the code, in process                                                                                                                                               | pure logic                                                                                                            |
| Component | one service, PostgreSQL in Docker, an envtest API server ([`kubernetes_apiserver.py`](../testing/kubernetes_apiserver.py) mints Pod-bound tokens), real neighbours | RBAC, watches, admission, token review, a service's API and storage; a neighbour is faked only to inject a fault      |
| Harness   | the Go runner, Claude Code and Codex, a scripted model                                                                                                             | harness protocols, Codex code mode included                                                                           |
| System    | the [k3s stack](../system_tests/deployment/README.md) with the scripted model                                                                                      | behavior requiring Kubernetes, such as Pod replacement, PVCs, deployed network policy or workload identity; CI on PRs |
| Live      | a deployment with real models                                                                                                                                      | only where the model's behavior is under test ([system tests README](../system_tests/README.md))                      |

Use host processes for multi-service tests unless the behavior requires Kubernetes. A test that
only needs the API server can use envtest. Reserve k3s for cases that need a running cluster,
and keep assertions about protocol behavior in the cheaper tier.

The System tier's k3s fixtures stay single-replica; a two-replica nested k3s roll and the associated RBE kernel change are waived.

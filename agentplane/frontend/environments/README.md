# Environment frontend

The Environment list (`list.tsx`) and detail pages live here, along with creation, lifecycle,
runtime Session diagnostics, console, status, policy, Environment API calls, and live Environment views and their tests. The Egress decision log and credential metadata watch live in [`../egress/`](../egress/README.md). The Environment Session list and creation form live in `../sessions/`. Shared HTTP transport lives in `../transport/`; Session status and its indicator are owned by `../sessions/`. Shared binding presentation and readiness logic live in [`../policy/`](../policy/README.md), used here to show Identity bindings and by Connections for caller grants. Binding and PolicySet API types are generated from the PolicyService protobufs.

The Bazel targets live in `BUILD.bazel`. Import icons through [the shared UI module](../ui/icons.tsx).

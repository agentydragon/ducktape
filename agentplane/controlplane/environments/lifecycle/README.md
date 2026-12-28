# Environment lifecycle manager

For who may resume an Environment, see the [authority contract](SPEC.md#authority).
For stale tokens, conflicts, uncertain writes or a wake accepted before the Environment is ready,
see [concurrency and outcomes](SPEC.md#concurrency-and-outcomes).

Trace a request through these packages.

- The [Dispatcher](../../session_dispatcher/dispatcher/wake/manager.go) charges automatic wake in the guarded
  write transaction, or reserves before the RPC on separate stores. [Its tests](../../session_dispatcher/dispatcher/wake/manager_test.go)
  cover requester keys, reservation order and RPC failures.
- [Environments](../internal/resume/manager.go) handles both RPCs. Explicit resume bypasses
  the budget. Automatic wake carries the generation the Dispatcher expects to advance.
- This package supplies [resume tokens](types.go) and [policy](policy.go) inside Environments.
  Both paths use the same guarded write loop. Check the
  [service tests](../internal/service/lifecycle_test.go) for live Identity checks, authorization
  after conflicts, concurrent wake requests and lost write replies.

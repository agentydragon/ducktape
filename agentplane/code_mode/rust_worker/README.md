# The owned Code Mode worker

The Go supervisor launches one Linux x86-64 GNU worker for a cell, with an empty environment,
a private inherited Unix socket and bounded pipes for process logs. The supervisor records at most
`max_worker_log_bytes` from both streams as a structured field. The launcher requests a kernel
death signal so the worker dies with the supervisor.

The worker creates its current-thread Tokio reactor and installs `no_new_privs` and seccomp.
The filter denies new sockets of every family, socketpairs, io_uring, exec, and cross-process
memory and descriptor access. The worker initializes the single-threaded V8 platform and checks
that no other threads exist, then enters an empty Landlock ruleset before it connects or starts
any threads. Landlock ABI 6 is required for filesystem denial and signal scoping; startup fails
if it cannot confine the worker. Every subsequent thread inherits the restrictions.

Bazel verifies the V8 152.2.0 archive and binding digests from the Codex 0.171.0 release, compiles
the Rust wrapper, and links the prebuilt archive. The only C++ we compile is the embedder's
ArrayBuffer quota wrapper; that wrapper uses headers pinned to the V8 source revision in the
release. The runtime asserts that V8 was built with its sandbox enabled before running JavaScript.
The isolate's V8 heap limit leaves room to unwind when the near-limit callback terminates the cell.
The fixed ArrayBuffer allocator charges live backing stores against the cell's external byte limit
while delegating allocation to V8's sandbox allocator. This worker does not expose WebAssembly or
resizable and growable buffers, which take a separate allocation path through V8's page allocator.

The worker runs an async module and waits for output, yield, notify, and pending stores to commit.
Earlier output commits before a later yield or tool call is sent. Unawaited results and timers
cannot keep the cell alive; a tool that already started may still have effects. The supervisor
stops callbacks when the cell is cancelled, and its launcher reports the result after process exit
and callback cleanup. The required worker reap timeout bounds the wait after a forced kill.
The cancellation budget separately controls when a stop request escalates to a kill.

See the [gRPC transport](../../sampler/docs/code_mode_worker_pipe.md) and
[isolation plan](../../sampler/plans/code_mode_isolates.md). Publishing the worker does not configure
or activate it; deployment must run it unprivileged with restricted filesystem access and a Pod
memory backstop.

# Code Mode worker gRPC transport

The supervisor creates a Linux `AF_UNIX` socketpair for one worker process. It wraps its end with
`net.FileConn` and serves grpc-go on a listener that can accept exactly that one connection. The
launcher passes the other end by inherited file descriptor. The Rust worker wraps that descriptor
in a Tokio Unix stream and supplies it to Tonic as the only connection. Both peers generate their
bindings from [worker.proto](../../code_mode/worker.proto). There is no listening socket, address,
TLS handshake, second framing layer, or request-ID protocol; possession of the inherited descriptor
authorizes the cell-local RPCs. Standard output and error remain available for process logs.

The worker opens `Commands` once, after setup. The supervisor sends one `WorkerStart` and can later
send `WorkerStop`. Each unary callback has its own gRPC stream. The supervisor binds callbacks to
the claimed cell and its lease; the worker sends no Session or lease identifiers. The worker closes
out its callbacks before `Complete`, and the launcher waits for process exit before reporting the
result. The supervisor assigns cancellation and interruption.

`WorkerStart.session_id` exposes the claimed cell's public Session ID to JavaScript as the
read-only string `sessionId`. Callback authority stays with the supervisor's socket and lease.

`WorkerStart.tools_json` preserves the exact UTF-8 JSON array that Code Mode uses for `ALL_TOOLS`
and the tool wrappers. It combines built-in Go tool definitions and Action Service catalog entries
transformed to the JavaScript-facing JSON schema. It is not a serialization of an existing
protobuf catalog. Sending it verbatim also keeps it consistent with the stored catalog digest.

- `Store` resolves after its transaction commits. `Load` distinguishes missing bytes (JavaScript
  `undefined`) from present JSON `null`. `CallTool` waits for the Sampler's durable answer.
- `Output` returns credit only after a successful database commit. The supervisor can combine
  concurrent output and flush it with a call or yield. The worker waits for earlier output credits
  before sending a later call or yield; gRPC does not order independent RPCs. An ambiguous commit
  stops callbacks rather than retrying the write. When the unread-output limit blocks a flush,
  advancing the Sampler's read cursor releases capacity without notifying the worker. The required
  `output_flush_interval` bounds how long the supervisor waits before retrying, apart from time
  spent in the database.
- Protovalidate checks unary and streaming requests. The required supervisor message size applies
  to both gRPC directions and the launcher supplies the same size to the worker before it connects.
  An oversized RPC returns `RESOURCE_EXHAUSTED` without closing the connection. Before launch the
  supervisor checks the encoded start command (including its catalog), the saved-value limit plus
  its protobuf envelope, and the serialized call result limit. The worker also gets a separate bound
  on the number of concurrent callbacks.
- The supervisor stops accepting callbacks when it cancels the cell, while the command stream
  remains available to send `WorkerStop`. The process launcher handles termination and reaping.

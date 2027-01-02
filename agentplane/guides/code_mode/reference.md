# Code Mode reference

In Code Mode, read this page with `await tools.docs__GetGuide({arguments: {path: "/code_mode/reference.md"}})`.
Pass the page path without a fragment, then find the section you need.

## Cells and tools

Each cell runs an async JavaScript module in a fresh V8 isolate. Use top-level `await` for
tool calls; `sessionId` is the read-only Sampler Session ID shared by its cells. There are no
Node APIs, module imports, direct filesystem or network access, or `console`. Use nested tools for
external work and `text()` for output.

Filter `ALL_TOOLS` rather than printing the whole catalog, for example
`text(ALL_TOOLS.filter(({name}) => name.startsWith("processes__")))`. Entries give the callable
`name`, underlying `tool_name`, and a `description` with argument and result types when available.
For a selected Action, read `action.input_schema` for the full JSON Schema, `action.direct` for
whether it can invoke the service directly, and `action.input_schema_validation` for whether the
Action Service enforces the schema. Any additional help is in `action.help`. Action results are MCP `CallToolResult`s:
inspect `content`, `structuredContent`, and `isError`. Action execution failures can carry a typed
`ExecutionError` in `structuredContent.error`; direct RPC errors use `structuredContent.rpc_error`.

Use `new ArrayBuffer(n)` or `new SharedArrayBuffer(n)` for fixed-size buffers. Supplying
`maxByteLength` for resizable or growable buffers throws. WebAssembly is unavailable.

## Output and timing

`text(value)` appends a text item. Strings pass through; other values use `JSON.stringify`, or
`String` if JSON produces no value. Serialization errors propagate.

| Helper                  | Input and behavior                                                                                                                                                                                                                                                                                                               |
| ----------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `image(value, detail?)` | Inline base64 `data:image/...` URL, an object with `image_url`, or a block with `mimeType` and base64 `data`. Pass one MCP image block at a time. A non-null second argument overrides the block’s `detail`. Valid hints: `"auto"`, `"low"`, `"high"`, `"original"`, or `""` (unspecified, the default). An invalid hint throws. |
| `audio(value)`          | Inline base64 `data:audio/...` URL, an object with `audio_url`, or a block with `mimeType` and base64 `data`. Pass one MCP audio block at a time.                                                                                                                                                                                |
| `generatedImage(value)` | Same inline image inputs as `image()`, with optional string `output_hint` on an object. It appends an item; it does not generate an image.                                                                                                                                                                                       |

`setTimeout(callback, millis = 0)` returns a timer ID; `clearTimeout(id)` cancels it. An unawaited
timer does not keep the cell alive. To wait for it, await a Promise resolved by the callback.
The supervisor's `max_timers` setting limits pending timers per cell, separately from callback slots.
When that limit is reached, cancel a pending timer or let it fire before scheduling another.
Await the tools and timers you need. Cell completion waits for output, `yield_control()`, and pending
`store()` and `notify()` calls. It does not order them against other operations in the cell.
`exit()` stops JavaScript. Required callbacks still finish and can fail the cell.

`await notify(value)` queues a message for the current turn without interrupting it or starting
another turn. Acknowledgement means queued, not displayed. Blank text does nothing; nonblank text
requires an active turn. Values are converted as in `text()`.

## Advanced cell controls

For a raw JavaScript `exec`, put optional controls in a first-line pragma, for example
`// @exec: {"yield_time_ms": 10000, "max_output_tokens": 1000}`. Send raw source without quotes or
Markdown fences. With JSON `exec`, send nonempty `code` and any controls as fields of the same
object. `yield_time_ms` bounds the wait for output, not the cell’s runtime: a new cell defaults to
30,000 ms and a continuation to 10,000 ms. The server can cap the wait. `max_output_tokens`
sets an approximate result budget; the Session’s configured default applies when omitted.

`yield_control()` asks the Sampler to return available output while the cell can keep running.
On `Script running with cell ID ...`, use `wait` with `cell_id` to fetch unread output and status.
Use `max_tokens` on `wait` to set the output budget and `terminate: true` to request a stop.
JSON `exec` also accepts `cell_id` instead of `code` to continue, with `max_output_tokens` and
optional `terminate: true`. Submit exactly one of `code` or `cell_id`. If the cell is still running,
pass the same ID again.

## Storage limits

`await store(key, value)` saves a JSON-serializable value under a string key for later cells in the
same Session. `await load(key)` returns the saved value, or `undefined` if the key is missing.
Always await both. Cells share saved values; a `load()` followed by `store()` is not an atomic update.

The runtime limits bytes per JSON value, keys per Session, and total saved bytes per Session. If a
write exceeds its limit, filter or paginate before storing. Keep identifiers, cursors, or selected
fields instead of whole tool replies. When iterating over pages, keep the latest cursor under the
same key rather than storing every page.

## Processes

When the cell exposes the direct Process RPCs, use
`await processes.run(command, {environmentUid, cwd, deadline})`. `command` can be a shell string or
an argv array. Use a plain absolute `cwd`. `deadline` is Unix time in milliseconds, for example
`Date.now() + 5000`. It bounds the wait requested from the executor; RPC transport takes additional
time. The helper reads settings once per Environment per cell, uses that executor’s wait limit,
and defaults the optional `idleTimeout` (a ProtoJSON duration) to the executor’s maximum.

- `await processes.start(command, options)` returns `{handle, output}` for the first page. Set
  `pipeStdin: true` at start to write later. `await processes.poll(handle)` reads one page without
  waiting. `await processes.collect(handle, {deadline})` reads until `output.closed && !output.more`
  or the deadline.
- Each result has separate `output.stdout` and `output.stderr` fields. Use the latest returned
  handle; the original does not advance. It is JSON-serializable and includes `environment_uid`,
  `process_id`, and `offset`. `offset` and `output.next_offset` are decimal strings counting original
  bytes across both streams, not characters. `output.skipped_bytes` reports evicted bytes.
- `run` includes the first page, releases a fully drained process, and returns `handle: null`.
  If the deadline arrives first it returns partial output and a handle to resume, including when
  the process exited with unread pages. `start`, `poll`, and `collect` leave release to you. Use the
  raw RPCs to signal, terminate, or release a process; pass the handle’s `environment_uid` and
  `process_id`. If collection or release throws, `error.processResult` contains the latest handle
  and output collected so far.
- `await processes.write(handle, input, {closeStdin: true})` sends text to a process started with
  `pipeStdin: true`, then closes stdin. Include a newline to submit a line; omit `closeStdin` to
  write again. Never replay an uncertain start or write.

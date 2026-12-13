# Claude RemoteIO

Agentplane runs Claude Code over `stream-json`. Claude also has a version-specific `--sdk-url`
transport called RemoteIO. The worker receives commands over an authenticated SSE stream and
uploads output, transcript rows and delivery reports over HTTP. This is a reference for a possible
future transport choice; no switch or experiment is scheduled.

One reason to revisit it is access to Claude's own transcript, particularly what context survives
compaction and resume. That benefit is not unique to RemoteIO: an [older stream-json capture](../native/docs/claude_source_findings.md#auto-compaction-frames-live-capture-of-21233)
also contained a summary. The [2.1.292 loopback spike](../native/claude/x/remote_io/README.md#acceptance)
records what was actually observed for command delivery, reconnect, and crash resume. Start there
if a concrete need arises, and check the behavior against the Claude version then in use.

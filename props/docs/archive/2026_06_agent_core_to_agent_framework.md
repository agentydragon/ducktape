# Agent framework choice

Props agents use Microsoft Agent Framework (MAF) in [`props/agents/af/`](../../agents/af/).
The June 2026 choice replaced the bespoke `agent_core` loop: MAF chat middleware
runs once per model call, and function middleware can terminate after a terminal
tool returns while preserving thread history across calls. Those hooks matched
Props' reminder and completion behavior.

OpenAI Agents SDK, Pydantic AI and a raw SDK loop were considered but not selected.
Revisit the choice if MAF changes those middleware or thread semantics.

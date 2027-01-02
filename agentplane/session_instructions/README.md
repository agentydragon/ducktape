# Session instructions

This package composes deployment platform guidance, the current Session ID, and the caller's
additional instructions. Native harness and managed central Sessions use the same order and
Session-only addressing. The runtime-aware platform guide lives with this shared owner. Harness and
provider base prompts remain separate.

## Where agent-facing text goes

Use these layers in the order the model reads them:

1. **Harness base:** Generic agent behavior only.
2. **Agentplane platform:** Every Session gets its Identity context and how to read the guides.
   Give one line each on RPCs, Actions and their receipts, inbox acknowledgement, and egress
   placeholders. Point to guides for procedures.
3. **Tool descriptions:** The contract of that tool only: what it does and what its inputs and
   results mean.
4. **Guides:** Workflows and reference material that agents read on demand.
5. **Preset:** The agent's role and what its grants mean. The `public-coder` preset keeps its
   Ducktape-specific guidance.
6. **Repository:** `AGENTS.md` and similar files explain how any agent should work in and contribute
   to that repository. Repository files never grant permissions; live bindings define authority.
7. **Caller addendum:** Orchestration only. Send each task as Session input, never as standing
   instructions.

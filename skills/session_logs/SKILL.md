---
name: session_logs
description: Recover the current Agentplane, Claude Code or Codex CLI conversation across context resets.
---

# Session transcript recovery

Use this skill when a task depends on what the user said earlier, when `/followups`
needs to find loose threads, or when the in-context conversation may have been
compacted. The harness transcript is the durable source for the conversation.

## Agentplane

If `AGENTPLANE_SESSION_ID` is set and the `agentplane` CLI is available, use this procedure
for `/backtrace` and `/followups` instead of looking for a local CLI transcript. The sampler
may run outside the workspace.

1. For an authored conversation, use `threads__read_thread` with the **Thread ID from
   launch instructions**. Page backward with `before_position`, read in chronological
   order and check `after_change` from the saved `thread.last_change` for edits. This is
   where the operator's requests and the replies they actually saw live.
2. Combine that with this Session's History for direct inputs, assistant updates and
   turn outcomes. Start with `after=0`. Run this page read locally inside your filter:

   ```bash
   jq -n --arg id "$AGENTPLANE_SESSION_ID" --arg after "$after" '{
     sessionId: $id, afterCursor: $after, limit: 1000,
     kinds: ["EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED", "EVENT_KIND_TURN_COMPLETED",
             "EVENT_KIND_ITEM_STARTED", "EVENT_KIND_ITEM_COMPLETED"]
   }' | agentplane rpc history ReadSessionEvents -
   ```

   Freeze the first page's `lastCursor` as the snapshot end. Ignore newer entries.
   Advance `after` to the last **entry** cursor, not the page's `lastCursor`. Stop when
   you reach or pass the snapshot end or get fewer than 1000 entries (including an
   absent `entries` field). Filtered cursors can skip numbers. Report `removed` ranges,
   stalled pagination or access failures as gaps.

3. Filter **before** sending text to the model. Keep `event.harnessUserMessageConfirmed.text`
   (skip routine inbox notices), `turnCompleted` status and assistant text. Match
   `itemStarted.kind == ITEM_KIND_ASSISTANT_TEXT` to `itemCompleted.text` by `itemId`
   across pages. For an incomplete assistant message, request `EVENT_KIND_TEXT_DELTA`
   after its start. Join only deltas for that item ID through the snapshot end. Skip tool calls,
   arguments, outputs and raw boundary records by default. Inspect individual calls only
   when needed to resolve a specific question.
4. Read the combined conversation, distinguishing proposed work from decisions. Report
   Session and Thread coverage and any gaps. Local transcript counters are inapplicable;
   do not infer zero compactions from absent markers. For later followups, resume from
   the saved History cursor and Thread change while earlier context is still available.

## Local CLI transcripts

Read every user turn together with the two preceding assistant messages, including
turns before compaction.

The packaged skill contains three Python helpers. Invoke them with `python3`:

```bash
python3 find_current_session.py [claude|codex]
python3 analyze_session.py [claude|codex|TRANSCRIPT.jsonl]
python3 conversation.py [--max-display-text-length N] [--no-strip-agents-md]
               [--no-strip-environment-context] [--no-strip-skill-instructions]
               [claude|codex] [TRANSCRIPT.jsonl]
```

`conversation.py` prints every user window in chronological order. Each window
contains up to two preceding assistant messages. Each user or assistant message
is capped at 1,000 characters by default; longer text is cut in the middle and
marked with an instruction for requesting a larger display. Pass
`--max-display-text-length N` for a different cap (`N` must be at least 100).
The transcript is still scanned in full, and compaction markers are still
preserved. Do not pipe it through `head`, `tail`, or a truncating pager when
doing the recovery pass. For a large transcript, read the output in sequential
chunks and verify the final user message number.

For `/followups`, reuse a full recovery or clean zero-compaction analysis
already in this context unless a newer compaction occurred. Otherwise run
`analyze_session.py` first and follow its `Followups replay guidance` line
(skip `conversation.py`, replay it, or report that malformed records may hide
compactions). Keep the default Codex filtering: no `--no-strip-*`.

For Codex transcripts, harness-injected AGENTS.md instructions, environment
context, and selected skill instructions are omitted by default using
`internal_chat_message_metadata_passthrough.content_item_kinds`. Ordinary user
text is retained. Pass `--no-strip-agents-md`,
`--no-strip-environment-context`, or `--no-strip-skill-instructions` to include
one of those categories. These options do not change Claude transcript output.

When running from a checkout rather than an installed package, use
`skills/session_logs` in place of the installed skill directory below.

### Claude Code 2.1.260

Validated on this machine with Claude Code `2.1.260`:

```bash
CLAUDE_SESSION=$(python3 ~/.claude/skills/session_logs/find_current_session.py claude)
python3 ~/.claude/skills/session_logs/analyze_session.py "$CLAUDE_SESSION"
python3 ~/.claude/skills/session_logs/conversation.py claude "$CLAUDE_SESSION"
```

Claude stores project transcripts as JSONL under
`~/.claude/projects/<pwd-with-slashes-replaced-by-dashes>/`. Root session files
are the conversation; `subagents/` files are separate agent conversations and
must not be substituted for the current session. In Claude Code 2.1.260,
human text is in `type: "user"` entries whose content is a string or text block;
`tool_result` entries, task notifications, and system reminders are harness
traffic rather than user turns. Compaction is recorded as
`type: "system", subtype: "compact_boundary"` in the same JSONL file.

### Codex CLI

To inspect a Codex CLI transcript on this machine:

```bash
CODEX_SESSION=$(python3 ~/.codex/skills/session_logs/find_current_session.py codex)
python3 ~/.codex/skills/session_logs/analyze_session.py "$CODEX_SESSION"
python3 ~/.codex/skills/session_logs/conversation.py codex "$CODEX_SESSION"
```

Codex stores transcripts as
`~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`. The current CLI exports
`CODEX_THREAD_ID` (also accepted: `CODEX_SESSION_ID`); the canonical parent
filename ends in that id. Approval flows can create a smaller paired JSONL file
with the same session id, so the helper selects the larger parent transcript.
Codex user turns are `response_item` records with
`payload.type: "message", payload.role: "user"`; do not also read
`event_msg` `user_message` records because they duplicate those turns. Codex
compaction is recorded as a top-level `type: "compacted"` entry in current
transcripts; older transcripts use `event_msg.payload.type: "context_compacted"`.
The `content_item_kinds` metadata parallels `payload.content` and identifies
harness-injected blocks so the conversation helper can omit them by default.

If the session-id environment variable is missing or the helper reports an
ambiguous candidate, inspect `analyze_session.py` output and choose the file
whose session id, working directory, and activity match this agent. Never guess
from a post-compaction summary alone.

## Using the recovered conversation

After running `conversation.py`:

1. Read all emitted user windows, including the first one and everything after
   every compaction marker.
2. Use the two preceding agent messages to understand what each user turn was
   responding to. Treat an absent preceding message at the beginning as normal.
3. Reconstruct the original problem, pivots, explicit requests, unanswered
   questions, promises, and work that was discussed but not completed.
4. Use that reconstruction as an input to loose-thread and followup analysis.
   Do not silently discard a thread just because the current context no longer
   contains it.

## Other queries

`analyze_session.py` alone gives a compact inventory (user turns, agent
messages, tool calls, compactions) without raw `grep` counts. Pass an explicit
transcript path to either helper when reviewing an older session.

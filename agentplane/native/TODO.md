# TODO — Agentplane native harness drivers

Claude Code protocol claims that disagree, or that no test settles, recorded when
`haku/cli_protocol/` was folded into these docs and deleted. `haku/cli_protocol/…` citations are
to that tree at `a9c368d72f`. Either side may be wrong: agentplane's tests may simply never
exercise what the older claim needs. Agentplane pins 2.1.252. Questions black-box probing cannot
settle can go to the operator's separate white-box Claude CLI reverse-engineering project
(`agentydragon/gaffer-private`).

## Scripted compaction test

[Auto-compaction frames](docs/claude_source_findings.md#auto-compaction-frames-live-capture-of-21233)
were measured live on 2.1.233 only. Extend the existing `native/claude/test_compaction.py`
with a check against the pinned binary, asserting what the deleted capture test held against a
recording:

- nothing is retracted: frames before `compact_boundary` include `assistant` and `result`, and no
  inbound `uuid` repeats;
- `compact_metadata.trigger == "auto"`, `pre_tokens > post_tokens`,
  `cumulative_dropped_tokens == pre_tokens - post_tokens`, no `message` on the boundary, and no
  `preserved_segment`;
- the next frame is a `user` frame with `isSynthetic: true` and one `text` block containing
  "ran out of context", text the client never sent;
- `logical_parent_uuid` names no frame in the stream;
- exactly one `PreCompact` `hook_callback`, before the boundary, with `trigger: "auto"`; the only
  `SessionStart` callbacks carry `source: "compact"`;
- every inbound control request was answered;
- `autocompact_state.threshold` predicts the trip point and `get_context_usage.autoCompactThreshold`
  does not, under `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE`.

The live run forced compaction with `--autocompact 100000` and a driver-hosted filler tool growing
the context. **Unverified**: whether a scripted endpoint can force it — the trip is the CLI's own
token accounting (inflated `usage` in scripted responses may or may not count), and the
summarisation request must then be recognised and answered by the script.

## `UserFrame` does not know the synthetic compaction summary

`native/claude/wire.py:236-237` describes `UserFrame` as "the replay echo of an input, and tool
results" (2.1.252). On 2.1.233 compaction also emits a non-replay text `user` frame marked
`isSynthetic: true` (`haku/cli_protocol/protocol.md:383-388`), a field `UserFrame` does not model.
By reading, `env/runtime/internal/harnesses/claude/adapter.go` derives nothing from a text-only non-replay frame, so the
summary would reach only the `Native` log. Settle with the scripted compaction test above.

## How long does an unanswered control request wait?

- `haku/cli_protocol/protocol.md:91-94` (2.1.220): an unanswered `can_use_tool` produced no
  `result` within 60 s, read as "waited on indefinitely".
- `docs/hooks.md:31-33` (2.1.252, static reading): `hook_callback` budget is 600 s (30 s for
  `UserPromptSubmit`), and a timed-out `PreToolUse` skips the tool.
- [Source findings](docs/claude_source_findings.md#interactive-control-identity-static-inspection-of-21252):
  unanswered human requests can stay parked across shutdown.

A 60 s observation cannot tell "indefinite" from any budget above 60 s, and `can_use_tool` is not a
hook. Experiment: a scripted test leaving one `can_use_tool` and one `PreToolUse` `hook_callback`
unanswered, recording time to `result` or timeout notice with a ceiling above 600 s.

## Harness-neutral compaction boundaries

Claude emits `compact_boundary` (with a synthetic summary user frame); Codex emits
`thread/compacted`. Surface both as one harness-neutral compaction boundary event in
the runner/native protocol, while retaining the provider-specific metadata in native
evidence. Test ordering against the summary and the first ordinary post-compaction
model request, including resume. Do not mistake the synthetic summary for an operator
message or treat a completed RPC as proof of a completed compaction.

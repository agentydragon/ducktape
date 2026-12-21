# Sampler continuation storage

## Transcript and compaction

The transcript gives each original record a one-based sequence within its conversation.
`sampler_transcript_record.context_id` identifies the immutable prefix ending at that
occurrence. The node points to native content or a wrapper carrying its source. Equal
content can occur repeatedly. Separate conversations can share an entire prefix.

The [0055 migration](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/sampler/migrations/schema/0055_transcript.sql) indexes existing heads
under the conversation table lock. Both binary versions publish new heads with the same
owner-fenced update. The trigger walks only the appended nodes back to the previous head.
An inconsistent parent, count or API aborts the transaction. This also covers recovery
notices appended directly to settled heads.

Cold restore reads an ordered range from the settled boundary through the captured head.
It verifies the boundary's hash and parent count without loading archived payloads, then
checks each successive hash, parent, ordinal and the final head. Explicit transcript
inspection starts at sequence one and stops at the caller's snapshot even after later
appends. Active replacements, projected requests and other branches still use immutable
heads. Appending a record never copies prefix membership into each frozen request.

A successful compaction commits its result, evidence, settled calls, heads and adoption in
the same transaction. The adoption identifies the actual provider attempt and the active
head it summarized. Its replacement and transcript boundary include the environment and
notifications incorporated during settlement. To inspect the current provenance for a
conversation, use the following query with authorized database access.

```sql
SELECT a.intent_id, a.source_context_id, a.replacement_context_id,
       a.transcript_sequence, a.transcript_context_id, a.turn_complete
FROM sampler_conversation c
JOIN sampler_compaction_adoption a
  ON (a.conversation_id, a.intent_id) = (c.id, c.current_adoption_id)
WHERE c.id = $1;
```

A legacy checkpoint can establish a settled prefix without proving which attempt produced
the replacement. Its pointer stays null. From [0063](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/sampler/migrations/schema/0063_canonical_provider_control.sql),
every supported writer records the producing attempt on success, even for identical replacement
bytes. Previous adoptions remain inspectable by conversation and intent. An empty
transcript has sequence zero and no head. A later settled write can establish its first
nonempty checkpoint. Retries and rejected attempts create no adoption until a replacement
commits.

## Tool provenance across versions

[0058](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/sampler/migrations/schema/0058_canonical_tool_calls.sql) verifies that every archived call
has the same encoding and transcript source in `sampler_tool_call`. It replaces the duplicate
archive table and insert trigger with a writable view for rolling upgrades and rollback.
[0060](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/sampler/migrations/schema/0060_provider_request_recipes.sql) removes that view once all
supported writers insert directly into `sampler_tool_call` when accepting
the provider result. Multiple calls can share the same source record. An old writer first
indexes calls at compaction. When a new owner encounters a pending call accepted by an old
writer, it verifies the call against the locked transcript before recording the dispatch.

Each new result or notification in `sampler_tool_output` points to its own transcript
sequence. The `sampler_tool_execution` view joins the creating dispatch to nested effects by
conversation, generation and cell handle. Wait and terminate calls can reference the same
cell without taking ownership of its delegates. A delegate that arrives before the cell
start acknowledgement retains its handle. Its call ID stays null until the acknowledgement
commits. If that acknowledgement is lost, the link remains unresolved.

Older writers leave no separate output or execution links. Inspect the native transcript
and retained evidence for those intervals. A missing link never grants permission to retry.
The original notification queue still uses its existing text representation during the roll.

## Retention design

This schema retains all continuation records. Any future reclamation needs an explicit
retention decision for each of these roots.

- **Conversation and history.** Keep every original occurrence, current heads and controls,
  all retained adoptions and their source, replacement and boundary heads. Include legacy
  checkpoints without a producing attempt.
- **Unfinished work.** Follow accepted commands, current and retryable intents, predecessor
  chains, partial streams, tool calls and every output, pending notifications, nested effects,
  cells and process handles. Preserve unresolved outcomes across owner changes.
- **Replay.** Keep every retained attempt's recipe, profile, projected and native source
  heads, controls, request-only prefix and suffix references, and all legacy intent and
  request copies readable by supported binaries. Include superseded attempts and retired
  routes needed for inspection.
- **Evidence.** Protect the journal, packed blocks, referenced HTTP bodies, source links,
  started items and inspection data under their respective retention contracts. A History
  receipt only supports the separate journal protection and reclamation protocol.

Trace each context through its parents and each typed content reference through the
[store resolver](../internal/sessionstore/contentdb.go) and
[provider resolvers](../internal/providerrequest/content.go). Include source objects,
environment updates, execution snapshots, profile instructions, tools, signed blocks,
images and opaque reasoning. Track reachability across all conversations because IDs are
content-addressed. Unknown kinds, missing edges or mismatched hashes must stop reclamation.

Before any deletion, a future implementation must protect readers holding old snapshots,
account for concurrent publication and recheck reachability under a writer fence. Require
a dry-run inventory and replay, recovery and rollback tests over the retained graph.

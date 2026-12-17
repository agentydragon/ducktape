# Sampler SQL schema review

Design notes against the [baseline](../migrations/schema/0047_baseline.sql) and migrations through 0053. The [sampler specification](../SPEC.md#implementation-and-database-ownership) describes current
behavior. The tables and keys proposed below are candidates for later migrations.

The main question is how much of a conversation the sampler must read to do one operation.
Restoring the next turn should cost roughly the size of the active context and the new transcript
tail. Resolving a late tool output should require one indexed lookup. Keep exact historical replay
available as an explicit operation.

## What the sampler owns

| Domain concept                  | Current representation                                                                                                                                                                   | Operations and assessment                                                                                                                                                        |
| ------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Session and conversation        | A unique conversation per session. Session holds launch identity, configuration, commands and journal cursor. Conversation holds API, context heads, lease, executor and pending intent. | Preserve the conversation lock and generation fence. Splitting out runtime state would need a demonstrated contention benefit and a lock order.                                  |
| Command and turn                | Commands keyed by session and command ID, an admission-ordered partial queue index, active turn and command pointers, journal events                                                     | Idempotent admission and pickup fit well. An input starts a turn. A command can execute within one. Add a turn relation only if we need independent turn queries or constraints. |
| Model step and provider attempt | Step ID, predecessor, attempt number, budget, lease and retry fields on the generic effect intent                                                                                        | Preserve the retry lineage and uniqueness constraints. The step owns the budget. The attempt owns its deadline, outcome and evidence.                                            |
| Frozen request                  | Intent JSON and a model request row keyed by intent ID                                                                                                                                   | Give the immutable recipe a single authority and share it across ordinary retries.                                                                                               |
| Record and context              | Typed content, optional source wrapper and an immutable parent chain                                                                                                                     | Excellent prefix sharing. Common range reads and point lookups have no direct ordinal index.                                                                                     |
| Compaction                      | A provider intent and a change of active head                                                                                                                                            | Record the relationship between the source, the adopted replacement and the transcript boundary.                                                                                 |
| Tool call and output            | Native records, cell intent payloads and notification queue                                                                                                                              | Persist call identity across compactions. A call may have a first answer and later output.                                                                                       |
| Cell, nested effect and process | Cell status by conversation, generation and ID, effect intents and process handles with output buffers                                                                                   | Preserve uncertain outcomes and handle ownership. Make the originating call discoverable without parsing evidence.                                                               |
| Evidence and replication        | Events, packed blocks, export checkpoints and journal protection                                                                                                                         | Keep the ordered journal independent of continuation. Preserve verified receipt and reclamation watermarks.                                                                      |

## One model step usually needs one frozen request

Today [request preparation](../internal/sessionstore/intents.go) serializes the recipe in the
intent. [Request storage](../internal/sessionstore/content_request.go) also writes the profile,
context roots, projection key and prefix/suffix references into `sampler_model_request`.
Historical rendering reads the JSON. [Projection reuse](../internal/sessionstore/request_plan.go)
reads the relational copy. Even when the content is shared, each retry gets another request row.

Separate the logical operation, reproducible input and actual dispatch. For example, a sampling
step with a budget of three could have these attempts.

| Step | Attempt | Intent | Predecessor | Frozen recipe | Reason                                                     |
| ---- | ------: | ------ | ----------- | ------------- | ---------------------------------------------------------- |
| S    |       1 | I1     | —           | R1            | Initial dispatch                                           |
| S    |       2 | I2     | I1          | R1            | Retry after a transient provider failure                   |
| S    |       3 | I3     | I2          | R2            | JavaScript host loss required a model-visible reset notice |

[Ordinary retries](../internal/sessionstore/provider_attempt.go) validate the source and controls
and reuse the original recipe. [Host-loss recovery](../internal/sessionstore/provider_recovery.go)
prepares a fresh request under the same step and remaining budget. The
[recovery tests](../internal/sessionstore/provider_attempt_test.go) cover this for both sampling
and compaction. The conversation's API stays pinned throughout. A future change in API shape
would also require a new recipe and an explicit compatibility policy.

Proposed keys, with one row per distinct preparation within a step:

- `model_step(step_id, conversation_id, command_id, kind, budget)`
- `request_recipe(step_id, recipe_id, profile_id, source_head, source_control, projected_head, …)`
- `provider_attempt(intent_id, step_id, attempt_no, recipe_id, predecessor_id, …)`

Use a composite foreign key from attempt to recipe on `(step_id, recipe_id)`. Keep one successor
per predecessor and one attempt per `(step_id, attempt_no)`. Preserve the per-attempt request ID
used by evidence and operator inspection. Resolve it to a recipe through the attempt, checking
session ownership. Two steps with equal prompts can still share immutable content. There is no
need to compare or hash complete rendered HTTP requests to identify retries.

Store the route, request options, native controls and compaction policy needed to reproduce the
request. Keep mutable lease and retry state on the attempt. Keep generic effect settlement and
[partial-stream recovery](../SPEC.md#sampling-recovery) transactional with journal evidence.

## A context is an ordered sequence of record occurrences

Content is the immutable native payload. A record associates that content with its origin.
A position belongs to a particular context. Equal payloads can have different origins, and a
record can occur in multiple contexts or more than once in one context.

| Record | Content | Origin                                       | Transcript sequence | Active position after compaction |
| ------ | ------- | -------------------------------------------- | ------------------: | -------------------------------: |
| R1     | P1      | User command C1                              |                   1 |                                — |
| R2     | P2      | Provider result I1                           |                   2 |                                — |
| R3     | P3      | Compaction summary                           |                   — |                                1 |
| R4     | P4      | Retained user command C2                     |                   3 |                                2 |
| R5     | P1      | New user command C3 with the same text as C1 |                   4 |                                3 |

Here the original transcript is R1, R2, R4, R5. The compacted context is R3, R4, R5.
A provider request can also project these records and add request-only content.
Never infer original sequence from active position, or deduplicate occurrences by content ID.

Today [contentdb](../internal/sessionstore/internal/contentdb/store.go) follows parent IDs
recursively and loads content in batches. Each immutable node represents both an occurrence and
the prefix ending there. Even with an item count on each node, many branches have the same depth.
An index on depth alone cannot identify record 42 of a given conversation.

For the append-only original transcript, consider a primary key on
`transcript_record(conversation_id, sequence)` with a reference to the source-bearing record.
This makes both point reads and the common suffix read ordinary index operations.

```sql
SELECT sequence, record_id
FROM transcript_record
WHERE conversation_id = $1 AND sequence > $2
ORDER BY sequence
LIMIT $3;
```

For active contexts, the logical relation is `(context_id, position, record_id)`. Preserve cheap
snapshots. Copying every membership row on each provider request would turn repeated appends into
quadratic writes. First keep the existing immutable heads for frozen views. If traversal still
dominates, compare ordered ranges of shared immutable records with the current chains. Measure
both reads and WAL before adding a second physical representation. Preserve provider-native bytes,
signed blocks, opaque reasoning and source identity.

## Compaction and tool calls

[Bounded restores](https://github.com/agentydragon/ducktape/pull/26082) can ship independently
using a settled transcript checkpoint and an index of archived calls. Evaluate these longer-term
changes after measuring that implementation.

**Compaction.** Give each adoption an immutable row with conversation, producing attempt, original
transcript sequence and head, source active head, replacement head and turn state. Keep a current
pointer on the conversation. Commit adoption with the owner and source checks, settled calls and
new heads. A failed attempt produces no adoption. For [background compaction](background_compaction.md),
also identify the precise prefix summarized and preserve later appends exactly once. A checkpoint
created from an existing conversation cannot establish the original compaction's provenance by itself.

**Tool call.** Key by conversation and provider call ID. Store the absolute source sequence,
encoding and a link to the originating record. Several calls can occur in one assistant message.
Record execution and subsequent outputs separately so a yielded cell can report progress after its
first answer. An output for a known call omitted from the active context becomes a contextual notice.
An unknown ID must fail validation. A repeated output cannot authorize another execution.

Compare inserting call rows when accepting provider results with batching them at compaction.
The first gives immediate uniqueness and direct lookup. The second moves writes off the common
turn path. Test both with parallel calls, duplicate IDs, rollback, restart and late notifications
on Responses, Anthropic Messages and Chat Completions. Keep opaque IDs in byte-safe storage.

## Order of work and checks

1. **Bound restores first.** Compare cold reads before and after repeated compaction with equal
   active contexts and increasing archived history. Count rows and payload bytes fetched, lock
   duration and WAL. Check empty tails, damaged boundaries, retries, restart and historical replay.
2. **Remove avoidable reads independently.** [Execution inventory](../internal/sessionstore/processes.go)
   selects buffered output even when [handle snapshots](../internal/sessionstore/execution_context.go)
   need only metadata. Include exited handles with unread output. Check the query plan before
   adding an index because the blocking-process index excludes those handles.
   [Model changes](../internal/rpc/service.go) enumerate past request JSON under the admission
   lock to discover distinct routes. Consider a typed set of routes used per conversation, including
   removed routes and projection keys. Verify identical admission decisions.
3. **Choose the relational keys.** Prioritize compaction provenance, tool identity and indexed
   transcript reads. Separately consolidate request recipes and evaluate moving provider-specific
   columns out of generic intents. Test byte-identical ordinary retries and changed host-loss requests
   with unchanged ancestry, including a roll between attempts.
4. **Define retention before deleting anything.** Enumerate roots from transcripts, adopted contexts,
   pending work, frozen requests, profiles, request-only references and retained inspection data.
   Follow nested content references. A History acknowledgement protects journal reclamation only.
   See the [storage review](../../plans/storage_representations.md) and
   [journal retention plan](../../plans/sampler_journal_retention.md).

Use new [Goose migrations](../../postgres/migrate/README.md) for chosen changes. Specify how old
and new writers coexist or how the writer cutover works. Verify existing user-authored records,
rollback behavior and recovery under an ownership change before retiring a representation.

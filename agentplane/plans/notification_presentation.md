# Notification presentation and input metadata

**Proposed** (operator preference, 2026-10-12 and 2026-11-04).
Distinguish Dispatcher notices from human input without changing what the agent receives.
[Dispatch order](task_dag.md#2-service-owned-command-admission-and-later-notification-presentation)

## Goal and boundaries

Carry typed annotations along the [durable command path](../controlplane/session_dispatcher/dispatcher/README.md).
Dispatcher owns the mailbox and creates the notice. The native Runner would journal the annotations.
For central Sessions, the sampler would forward them to History even without an Environment.
Keep each owner's admission and confirmation evidence. No metadata reaches the model or harness.

Keep the app a client of authorized History. Leave pacing, acknowledgement, wake and native
subsessions outside this change.

## Metadata content

Metadata is a typed, bounded schema, never an arbitrary dictionary, and valid only on
`submit_input`; controls take none. Plain human input needs no notification attachment. Define the
notice identity and cursor fields from the existing persisted delivery record; do not mint another
identity if the command ID already uniquely identifies that notice. A notice may cover multiple
sources. Start with stable inbox/range references; add only bounded source descriptors needed for
presentation, not full provider payloads or a single misleading source label for a batch.

## Trusted provenance

Dispatcher can identify its own notice command when scheduling it. Only that path should attach
the mailbox reference; an ordinary submitter cannot mark input as a trusted notice. Providers
continue to authenticate when delivering matched observations. Provider text remains untrusted even
when its containing notice is genuine. Never infer provenance from text prefixes. Metadata is excluded from model input, but is not thereby secret:
read APIs must enforce session access and return only authorized fields.

## History and read path

The echoed metadata is retained with the canonical input in History, so it survives replay, inbox
expiry and subscription cancellation without cross-service joins or a live inbox. A repeated command ID with
different metadata must conflict, not overwrite.

The Thread fold joins annotations to messages through
`HarnessUserMessageConfirmed.origin_command_ids`, including pending or failed inputs where no
confirmed message exists yet. An enriched view is not a new canonical execution Event.

Coalesced inputs may mix human text and notices. Preserve metadata per originating command. Origin
IDs do not prove substring boundaries: do not collapse a whole mixed message or attempt to extract
human text using prefix heuristics. Initially render mixed messages normally with annotations.

## Frontend behavior

- Compact notification-only messages by default, with accessible expansion to full retained text.
- Use verified provenance, never text matching, to select notification presentation.
- Missing or unknown metadata falls back to ordinary text rendering.
- Provider titles/descriptions remain untrusted content and must be rendered safely.
- Keep mixed-origin messages readable; never hide human input.
- Rendering, expansion and reading metadata do not acknowledge an inbox.

## Implementation sequence and acceptance

Implement native carriage first. Read and producer work can then proceed independently.
Central passthrough also needs Environment-free Sessions. Rendering requires both reads and production.

Tests cover ordinary input, restricted provenance, destination authorization, identical/conflicting
retries (including concurrent requests), pending/rejected inputs, replay and mixed-origin
coalescing. Cover native and central owner paths when each is implemented, including central Sessions
without an Environment. Keep metadata out of what the harness receives; keep historical annotations after inbox
expiry. Exercise backend integration without the app. Add frontend visual coverage and one bounded
real-notice demonstration with unchanged agent-facing text. No provider-outage injection or repeated
harness matrix is needed; rendering must not acknowledge the inbox.

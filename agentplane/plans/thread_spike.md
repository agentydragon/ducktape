# Authored Thread trial

Can the operator follow real work through [authored messages](../thread_service/README.md) alone? Decide per harness, starting with central Sampler. Keep standalone Sessions usable with Threads absent. [Task and ownership review](task_dag.md#agent_authored_conversations_design--conversations-agents-act-on-through-tools) · [Terminology](../docs/adr_journal_and_thread.md)

## Evaluate the messenger

Compare launches with and without [the attachment](../app/frontend/SPEC.md#authored-threads). Record missed posts, missed or misapplied edits, interventions and reasons for opening History in the [feedback log](../x/feedback/thread_feedback.md). Include the Session, harness, model and [launch guidance](../app/frontend/sandboxes/sandbox_page.tsx).

- Reproduce the [CLI reset and correction cases](../debug/authored_conversation/README.md#publication-and-yield). Edit a request during a tool call. Verify both participants see the same revisions, the correction gets a new reply, and reconnect preserves order. Count missing final answers even after progress posts. Never substitute unposted model output.
- Trace post → notice → wake → reread → reply with the app down. After a Dispatcher interruption, check whether the agent catches up and answers the right revision. [Thread replay](../thread_service/internal/delivery/provider_test.go) covers a lost delivery reply and [Dispatcher retries](../controlplane/session_dispatcher/dispatcher/provider_integration_test.go) cover duplicate mailbox delivery. A receipt alone cannot show which revision the agent read.
- [Subscription setup](../controlplane/session_dispatcher/dispatcher/subscriptions_integration_test.go) already retries against the same Thread and Session. Check the whole launch flow after partial setup, including whether the UI preserves both IDs and avoids a duplicate Session.
- Keep activity, stale delivery and interrupt controls distinct from posts. Check stale edits preserve drafts. Verify independent messenger access without loading History. To roll back exposure, hide new attachments and retain existing links and reads.

## Decisions after the trial

- **[Delivery gap after close](../x/feedback/thread_feedback.md#2026-12-22--open-bug-a-follow-up-went-unnoticed-after-session-closure).** Decide who creates and renews [subscriptions](../controlplane/session_dispatcher/README.md#subscription-management). Compare agent resubscription guidance with restoring delivery on resume. Include expiry, archive and posts during the gap. Keep [direct inbox delivery](task_dag.md#thread_direct_inbox_delivery--deliver-thread-changes-directly-to-session-inboxes) a separate decision.
- **[Navigation and attachments](../x/feedback/thread_feedback.md#2026-12-23--open-find-a-thread-independently-of-its-sessions).** Review independent names and navigation with zero, one or several links in either direction. Separate author Identity from the responding Session. Warn at launch that every Session sharing the Identity can read and edit its posts.
- **Authorization.** Check membership, author-only edits and revocation on direct and delegated calls, including a recreated Identity with the same name. Require separate Identities or verified Session attribution if shared authorship proves unacceptable. Review approval scope for routine replies.
- **Tools and ownership.** Compare [Actions](../action_service/threads/executor.go) with harness-specific tools and MCP access for third-party harnesses. Weigh independent service availability against atomic attachment and delivery with Sessions. Keep [Session deletion](service_and_storage_boundaries.md#delete-one-session-by-id) independent of the authored record.

Try Claude Code after the Sampler trial identifies useful tools and guidance. Defer replacing or attaching existing Sessions, multiple agent Identities, Threads without a human participant, uploads, partial streaming, message deletion and [cross-Thread coordination](../debug/authored_conversation/prior_art.md#this-projects-coordinator-chat).

## History while Threads mature

1. Distinguish opening **Inspect Session** to find an answer or check progress from opening it to inspect a model call or failure. Use the first two as messenger gaps. For a missed reply after an edit, identify which revision the agent read, the tools it ran and whether it tried to post.
2. Keep History reads, projections and sync during the trial. Before retiring a projection, inventory readers, including standalone Sessions and command reconciliation. Test authorized ordered reads, harness-specific views and provider trace links against the same missed reply.
3. Review [Journal representation](task_dag.md#journal_representation_design--history-as-stored-journals) separately. Preserve acknowledgements, [protected evidence](../history_service/README.md#protect-original-sampler-journal-entries) and continuation independently of the UI.

## Proposals from prior art

[Survey](../debug/authored_conversation/prior_art.md#agent-messaging-elsewhere) · Optional comparisons

- After a missing reply, try one reminder and an explicit `no_reply`. Count interventions and actual posts separately. Requiring a tool call cannot guarantee publication.
- Compare participant read cursors for catch-up and transient agent status for progress updates.

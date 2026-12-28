# Session frontend

`thread_index.tsx` renders the Thread list and `authored.tsx` the messenger.
`thread_index_provider.tsx` shares the attachment watches and preview budget.
Session pages use `thread_links.tsx` for navigation without loading the messenger.

`home.tsx` owns the Sessions landing page, and `session_list.tsx` owns the grouped
Session list used there and in the sidebar. `sandbox_threads.tsx` and `new_thread_form.tsx`
own the Session list and creation form on a Sandbox. `thread_groups.ts`, the status indicator,
and the Thread tab favicon belong with that navigation.
Dispatcher mailbox watches and their Thread-facing badge and hook live in `../notifications`.

`page.tsx` resolves the selected Session and its live availability. `conversation.tsx`
connects synchronization with command delivery; `composer.tsx` owns the draft, keyboard handling,
and send/interrupt controls; `history_row_views.tsx` renders history rows,
and `virtualized_history.tsx` adapts Thread rows to the shared `util/frontend/transcript` viewport.
The shared [`history_geometry.ts`](../../../util/frontend/transcript/history_geometry.ts) owns height evidence and row positions;
[`history_viewport.ts`](../../../util/frontend/transcript/history_viewport.ts) verifies committed DOM geometry and owns reader intent and scroll writes.
`util/frontend/transcript/history_recorder.ts` owns bounded opt-in diagnostic recording and its
generic recording format. `thread_view_recorder.ts` configures the page-wide recorder, including
the User Timing prefix consumed by browser tests; `../shell/sidebar.tsx` supplies the
Agentplane label, download prefix, and sidebar menu position. `command_delivery.ts`
owns retained command submission, receipts, and retries; `thread_commands.tsx` renders command
outcomes. `thread_sync.ts`
defines the view-facing contract, and `history_sync/sync.tsx` implements it over History's Events,
which `fold/thread_fold.ts` folds into rows in the browser as History's Go fold does. `thread_cards.tsx` renders bodies and cards, while `thread_evidence.tsx`
owns their lazy evidence paging. History rows, local commands, Thread
status, title, chronological debug, Thread API calls, and the shell's shared Session listing stream belong to this feature. The Session create/get/rejection and identity inventory helpers live in `session_client.ts`; the harness behavior and model catalog helpers live alongside the Thread UI because that UI owns their consumers. The sidebar shell lives in `../shell/`; HTTP transport lives in `../transport/`, and the Sandbox status model lives in `../sandboxes/sandbox_status.ts`. Generic transcript rendering lives in `util/frontend/transcript`.

The Bazel targets live in `BUILD.bazel`. Import icons through [the shared UI module](../ui/icons.tsx).
See the [scrolling guarantees](../SPEC.md#thread-history-scrolling),
[verification guide](scrolling_verification.md) and [sync design](../../docs/thread_view_sync.md).

## Disclosure layout ownership

The shared primitives live in `util/frontend/disclosure.tsx` and `disclosure.css`:

- `DisclosureCard` owns the outer frame. Its context selects outer/nested variants;
  consumers do not remove ancestor borders with descendant selectors.
- `Disclosure` computes a section inset once from the shared gutter, depth, and
  indent-step tokens. Its label and `DisclosureBody` consume that same inset.
  A body wraps terminal content; nested disclosures stay outside it so frames
  remain full-width. Independent bodies represent independent content sections.
- Interactive and static headings share a CSS grid. The accordion button spans
  the whole row; its label and chevron use subgrid tracks shared with the separate
  action slot. Intrinsic action width determines the tracks without measurements,
  absolute offsets, or compensating label padding.
- CSS owns row-height policy. Runs select the shared compact collapsed-height
  token. JavaScript measures actual heading height only to add ancestor heights
  into sticky offsets, including wrapped headings. Hidden clamp headings are an
  explicit `Disclosure` state, not an ancestor CSS override.
- `CodeBlock` owns its framed/plain surface policy, shared by its placeholder
  and editor. Plain code receives its gutter from `DisclosureBody`; callers do
  not undo editor borders or padding. Label/muted code remain text presentations.
- `EvidenceToggle` explicitly selects inline, overlay, or bubble placement.
  Heading geometry belongs to the shared grid, while evidence owns visibility.

Gutter and hierarchy design changes belong in the shared policy tokens. Keep
browser checks for actual text/heading alignment, full-row hit areas, action and
chevron separation, stable clamp expansion, and nested sticky collapse behavior.

## Rollout visual fixture provenance

`../testing/realistic_rollout.json` and `../testing/reported_rollout.json` are layout fixtures
based on staging metadata: event kinds and order, completion/failure state, and text size and line
count. Their prose, command arguments, and outputs are newly authored safe stand-ins, not copied
transcripts or evidence of realistic command semantics. The reported excerpt shows completed items
even though its source thread had an active feed, so it does not reproduce that active state.

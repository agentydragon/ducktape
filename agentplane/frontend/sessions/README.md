# Session frontend

[Threads](../threads/README.md) owns authored conversations. Sessions uses
[`thread_sessions/links.tsx`](../thread_sessions/links.tsx) for navigation.

`home.tsx` owns the Sessions landing page, and `session_list.tsx` owns the grouped
Session list used there and in the sidebar. `environment_sessions.tsx` and `new_session_form.tsx`
own the Session list and creation form on an Environment. `session_groups.ts`, the status indicator,
and the Session tab favicon belong with that navigation.
Dispatcher mailbox watches and their Session-facing badge and hook live in `../notifications`.

`page.tsx` resolves the selected Session and its live availability. `conversation.tsx`
connects synchronization with command delivery; `../composer/composer.tsx` owns the draft, keyboard handling,
and send/interrupt controls; `history/row_views.tsx` renders history rows,
and `history/virtualized_history.tsx` adapts Session rows to the shared `util/frontend/transcript` viewport.
The shared [`history_geometry.ts`](../../../util/frontend/transcript/history_geometry.ts) owns height evidence and row positions;
[`history_viewport.ts`](../../../util/frontend/transcript/history_viewport.ts) verifies committed DOM geometry and owns reader intent and scroll writes.
`util/frontend/transcript/history_recorder.ts` owns bounded opt-in diagnostic recording and its
generic recording format. `history/view_recorder.ts` configures the page-wide recorder, including
the User Timing prefix consumed by browser tests; `../shell/sidebar.tsx` supplies the
Agentplane label, download prefix, and sidebar menu position. `commands/command_delivery.ts`
owns retained command submission, receipts, and retries; `commands/outcomes.tsx` renders command
outcomes. `history/sync_context.ts`
defines the view-facing contract, and `history_sync/sync.tsx` implements it over History's Events,
which `fold/session_fold.ts` folds into rows in the browser as History's Go fold does. `history/cards.tsx` renders bodies and cards, while `history/evidence.tsx`
owns their lazy evidence paging. History rows, local commands, Session
status, title, chronological debug, Session API calls, and the shell's shared Session listing stream belong to this feature.

RPC adapters follow the service that owns the operation: `app_client.ts` for creation and metadata,
`history_client.ts` for summaries, observations, and evidence, and `dispatcher_client.ts` for live Sessions,
commands, and archival. `inventory.ts` joins the projections for listings and detail views.
The harness behavior and model catalog helpers live alongside the Session UI because that UI owns their consumers. The sidebar shell lives in `../shell/`; HTTP transport lives in `../transport/`, and the Environment status model lives in `../environments/environment_status.ts`. Generic transcript rendering lives in `util/frontend/transcript`.

The Bazel targets live in `BUILD.bazel`. Import icons through [the shared UI module](../ui/icons.tsx).
See the [scrolling guarantees](../SPEC.md#session-history-scrolling),
[verification guide](scrolling_verification.md) and [sync design](../../docs/session_view_sync.md).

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
even though its source Session had an active feed, so it does not reproduce that active state.

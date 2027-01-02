Frontend contract: [`SPEC.md`](SPEC.md); update it when it changes.

## UI principles

Check every UI change against these. Where another section or file holds the detail, follow it. Action cards and
the notifications that offer Approve and Deny also follow the
[compact card guarantee](actions/AGENTS.md#action-presentation-conventions).

- **Every element adds information.** Never repeat a label, target or kind word that the screen or an icon already
  shows. Drop chips and headings that never change, and never show two tables of the same records. A minor state is
  an icon with hover text, not a badge; help text that would always show sits behind an info icon with hover text. No
  disclosure that opens to nothing.
- **One concept, one shared piece.** Before building, find the component that already shows the concept
  (`references/links.tsx`, `policy/effective_sets.tsx`, `ui/back_button.tsx`, the [icon index](ui/README.md), the
  pieces in [Loading and progress](#loading-and-progress)) and use it. Where two screens show one thing differently,
  extract the piece and convert both in the same change. The same kind of content gets the same, compact spacing.
- **Sizes follow the text and the theme.** Icons take no size prop: `ui/icon_size.css` sizes them in `em`.
  Placeholders come from the element they replace ([Live status and reconnects](#live-status-and-reconnects)), and
  links take their `size` prop ([Naming](#naming-environments-identities-and-sessions)). Tooltips use the page's own
  color scheme (`shell/theme.css`). Never a pixel size someone must keep in step by hand; follow the library's own
  pattern where it has one.
- **State is precise and steady.** See [Loading and progress](#loading-and-progress) and the two sections after it.
  An update changes only what changed: no layout jumps, re-mounted trees or blank frames.
- **The backend owns the rules.** Disable a control or refuse an action only for a reason its service also enforces,
  and show that service's reason. A rule the UI needs goes into the owning service first: the service refuses the
  call and, where the UI gates a control on it, reports the blocker in the record the UI watches. The UI adds only
  what no service can know: whether its own view is current ([Live status and reconnects](#live-status-and-reconnects)).
- **The phone is a first-class screen.** Check every screen at phone width. What does not fit moves to a menu or a
  new line; narrow side columns never squeeze the main content; no panel covers the work in progress. Hover-only
  controls take no space until shown, and stay visible on touchscreens.
- **Presentation is typed and hand-written.** One renderer per Action
  ([Native RPC renderers](actions/AGENTS.md#native-rpc-renderers)); objects by UID through the shared links. Prefer
  an enum's raw value name to words derived from it. Never write parsers for shell or SQL command lines, or decoders
  for encoded payloads, to prettify what is shown. Never put deployment constants (repository owners or names) in
  source.
- **Show the change before it lands.** One PR per coherent UI change, with before and after images in its
  description ([root `AGENTS.md` § Testing](../../AGENTS.md#testing)).

## Verifying a visual change

Visual tests (`--test_tag_filters=visual`) have no pixel baselines; passing only means every scene
mounted without an uncaught error. Before calling a component/stylesheet change done, look at a
rendered PNG of every state you touched, via either:

- CI's `pr-visuals` PR comment (before/after/diff for every visual scenario), or
- `bbr test //agentplane/frontend/sessions/visual:visual_session_history_test --nocache_test_results`,
  then inspect the PNGs from `bbapi artifact list <invocation-id>` and
  `bbapi artifact download <invocation-id> "<name>.png"`. For a failing shard, use
  `bbapi target log <invocation-id> //agentplane/frontend/sessions/visual:visual_session_history_test --failed`.

Run the app interactively only when a static screenshot cannot show the change (motion itself;
visual tests disable animations).

## Adding a visual test

Put production-facing Playwright specs, browser entries and Bazel test targets in the feature's `visual/` package.
Reserve `testing/` for shared fixtures, helpers and tests of that infrastructure.

- For an Action renderer example, add data to the provider's existing spec, e.g.
  [environments](actions/visual/environments.test.ts). The shared [gallery runner](actions/visual/presentation_cases.ts)
  handles rendering and capture.
- For a dedicated suite, `agentplane_ts_visual_test(suite = "mcp_servers", ...)` pairs
  [mcp_servers.fixture.tsx](actions/visual/mcp_servers.fixture.tsx) (or `.ts`) with
  [mcp_servers.test.ts](actions/visual/mcp_servers.test.ts). The fixture runs in Chromium.
  Declare the suite's Window property alongside its assignment. In the Node spec, use
  `import type {} from "./mcp_servers.fixture"` to load the declaration and
  `page.evaluate(() => window.mcp.open("stale"))` to run the browser code.

Run a single target or use `--test_tag_filters=visual` on `//agentplane/frontend/...`.

- The browser entry exposes typed fixture builders and component mounts. Keep recorded payloads as
  data, not route or flag catalogs.
- Mount the page or component itself, with `registerRoutes` for only the services it calls; an
  unmatched request fails the test and names the missing route. Mock services live with their feature
  in `<feature>/testing/*_routes.ts`, each with typed flags for its states.
  - [`page_frame.tsx`](testing/page_frame.tsx) supplies the topbar and content column (`mountPage`) or
    the Settings dialog (`mountSettingsTab`).
    [Session](sessions/testing/session_screen.tsx), [Environment](environments/testing/environment_screens.tsx)
    and [Identity](identities/testing/identity_screens.tsx) screens add their providers and routes.
  - The fixture's first import is `@mantine/core/styles.css`; later, it would override component styles.
  - [`visual_app.tsx`](testing/visual_app.tsx) mounts the whole app, and any screen's change reruns its
    suites. Use it only when the scenario is about the sidebar or moving between screens.
- The Vitest spec owns readiness, clicks, scrolls, assertions and captures. Pass the viewport to
  `visual` and crop with `await capture({ target: locator })`. Use a distinct `checkpoint` for
  each additional capture. Case IDs and checkpoints never select behavior.
- See [the transcript message suite](sessions/visual/messages.test.ts) and
  [the session inventory suite](sessions/visual/session_inventory.test.ts) for examples.

## Scrolling review scenes

- Do not center a sticky heading with `scrollIntoView()` (its pinned position makes the result
  depend on the starting offset). Position ordinary content, then assert its heading and content are
  visible before capture.
- After setup clicks, place the pointer explicitly: scrolling can move a different hover target
  under a stationary pointer. Hover containers mounted under the pointer may miss `pointerenter`;
  move outside, then hover deliberately.
- `data-layout-settled=true` covers mounted rows only; off-screen rows may keep loading-height
  estimates. For repeatable scrolled screenshots, establish the same measured content before scene
  interactions. Cover unmeasured-row and delayed-content behavior separately; never hide scroll
  drift by masking screenshots or weakening reader-position assertions.

## Loading and progress

Everything the user waits on follows one convention. The two sections below give its rules and pieces; `SPEC.md`
§ Mutation progress and errors and § Waiting and stale content say what the user sees. Keep to it:

- Show work at the element that represents it: the item's own control, row or panel, on every view of the item.
  Shared connection trouble is reported once, by the topbar spinner.
- Every indicator names what it waits for on hover, tap and focus: the stream for a placeholder or stale content, the
  operation and item for a change. When the spinning control is the item's own (its Suspend button), its label is
  enough.
- Use the pieces below. Never add another kind of indicator (an ad hoc spinner, a “Loading X…” line, a reconnect
  banner, a busy flag): extend the closest shared piece and its rule here in the same change.
- A change to the convention updates this section, the two below and `SPEC.md` together.

## Changes in progress

Follow react-query's mutation model and the records the services already watch; never hand-roll a tracker.

- A change the user starts is a `useMutation` on the app's one `QueryClient` (`shell/app.tsx`; tests and visual
  harnesses supply their own). Spread `itemMutation(<resource>, <item id>, <operation>, <label>)` (`transport/query.ts`)
  into it for its key, scope and label: changes to one item run in order, changes to different items run at once. The
  label names the operation and the item as the reader knows them ("Suspend environment-a"); a change with no item names
  itself with `meta: { label }`.
- Read progress and failure with `useMutationProgress` (by that key, or `[<resource>, <item id>]` for every change to
  the item) and show them at the item's own control (`loading` on its Button or ActionIcon, the error beside it), on
  every view of the item. The theme (`shell/theme.css`) starts those spinners at 200 ms, like a `PendingMark`; never
  delay `loading` itself, which also disables the control. A control that cannot spin (a checkbox, a switch, a text
  field) gets a `PendingMark` (`ui/pending_mark.tsx`) in its right section or beside it, which names the change and its
  age. Pass `shownBy` as that control's `ref`: while one is on screen the topbar leaves the change out, and once a
  change has run 1 s with none on screen, the topbar's spinner lists it by its label (`transport/change_views.ts`). No
  component-level busy flags (`useState<string | null>` of the id in flight) or page-wide error slots: they track one
  change at a time and lose the others. Example: `useActionDecision` in `actions/requests.tsx`.
- Work that outlives its RPC (an Environment starting or suspending, a Session closing) shows the item's watched status from
  its record or operation record, not the request's pending state. Where the backend has no status to watch, add one to
  the owning service instead of tracking the work in the browser.
- Composer commands are the exception: `sessions/commands/local_commands.ts` keeps them in IndexedDB across reloads (`SPEC.md`
  § Command delivery updates). Do not move them into react-query.

## Live status and reconnects

Keep the observed value separate from whether its source is current. In every live status UI:

- Before the first observation, use a neutral placeholder: `Placeholder` (`ui/placeholder.tsx`), shaped like the
  content and named for its stream as `useStreamStatus` reports it, never a “Loading X…” line or an inline error. A
  current source explicitly reporting an unknown state is a different fact and may warrant an item-level warning.
  Build it from what replaces it, never from typed pixel sizes: an item is the loaded row's or card's own frame (its
  class, its `Paper`) and a table row the loaded row's cells, with `SkeletonText` at each text's `size` and
  `SkeletonOf` around an empty copy of each control (a `Checkbox`, a `Badge`, a subtle `Button`), so Mantine sizes
  both alike. A name inside a line of text is `shape="word"`.
  A table keeps its real header and search, with `shape="table"` in place of its body.
  A `Suspense` fallback is a `SuspensePlaceholder` named for the code it waits for; a routed screen is a
  `lazyScreen(<name>, …)`, which brings its own. A stand-in that stays in place until its content is asked for (a
  history's earlier messages, through `VirtualizedHistory`'s `earlier.placeholder`) passes `since={null}` until then.
- On disconnect or partial replay, retain the last complete observation for the same identity and
  target. Wrap it in `LastSeen` (`ui/last_seen.tsx`) with the stream's `StreamStatus`: it dims it, stops activity
  animations, and labels it “Last seen” in accessible text and details, once the topbar's grace has passed. Around a
  scroller that fills a flex column, pass `fill`; around content its stream has not confirmed yet (rows read from a
  cache), pass `undated`, since the outage does not date it. No hand-set opacity, reconnect banners or Alerts. Report shared
  connection trouble once through the topbar stream registry.
- Apply replacements, removals, and recoveries only on an authoritative read or the watch's
  checkpoint. A socket opening and the indicator's grace period are not evidence of freshness.
  Never reuse prior data across caller or target changes.
- Gate controls on current evidence, independently of what is retained for display. Test the
  disconnect → partial replay → caught-up transition, including an actual change while offline.
- Both pieces measure their thresholds on `streamRegistry.now`: specs drive it with fake timers, visual scenes with
  `app.age_outage`.

## Naming Environments, Identities and Sessions

Name one with `EnvironmentLink`, `IdentityLink` or `SessionLink` (`references/links.tsx`), given its UID, never its
name; the link resolves the name through `ReferenceDirectoryProvider`. A caller decides only that there is no object
to name. Size it with its `size` prop, never a wrapping `Text`; inside a line of text, give none and it takes that
text's size. Build a route from a name with `references/paths.ts`. Name a volume by UID with `VolumeLabel`, sized the
same way.

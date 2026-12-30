Frontend contract: [`SPEC.md`](SPEC.md); update it when it changes.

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
§ Changes in progress and § Waiting and stale content say what the user sees. Keep to it:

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

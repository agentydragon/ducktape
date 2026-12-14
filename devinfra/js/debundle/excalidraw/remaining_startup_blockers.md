# What keeps 970 Excalidraw startup units in the entry chunks?

The production split at `27c5124e6a` moves 1,282 of 1,781 executable units from the editor chunk and 1,149 of 1,620 from main (2,431 of 3,401, or 71.5%). All 130 executable units in the seven other named startup chunks have moved. That leaves **499 editor and 471 main units**, including generated declarations and top-level statements. The 67 chunks loaded through dynamic import are outside this count. All seven integration checks passed on the merged PR head, including the Chromium startup, drawing and undo replay. The checker reports an `up-to-stop` guarantee for this bundle. [Accepted placements](../lean/integration/excalidraw/operations_accepted_placements.json) · [Merged split](https://github.com/agentydragon/ducktape/pull/22782) · [Integration run](https://app.buildbuddy.io/invocation/e6986c8f-18a2-45cf-a478-f615169c5d36)

**The first proof rule worth investigating is exception order for linked initializer calls.** Moving one unit at a time, 492 first refusals concern an initializer that could throw earlier. All 179 remaining editor units from `components/icons.tsx` fall in this category. **The first search feature worth adding is a checked group proposal driven by the refusal.** Moving private dependencies with their consumers clears the export mismatch in all 277 affected trials and reveals which proof obligation to work on next.

## Rechecking the 437 remaining editor units at `7301e6e803`

The nine-chunk production layout now places 1,344 of the editor's 1,781 executable units. The remaining 437 have 54 upstream TypeScript or TSX homes. For 417 units that module already exists. Starting from the accepted production ownership, the checker refused all 765 distinct layouts that added whole units to their upstream homes. The unchanged control passed. The proposals included each unit alone, its transitive private producers, same-file groups, contiguous groups, and two insertion orders for new owners. The trial used the two production host promises and disabled member renaming to isolate placement. These results cover the layouts tested. [Per-unit proposals and first refusals](editor_source_placement_trials.tsv) · [Full diagnostics](https://app.buildbuddy.io/invocation/58c6876d-37bf-4e45-addb-b0a39464a8ec)

| First refusal                                 | Unit alone | With private producers |
| --------------------------------------------- | ---------: | ---------------------: |
| Initializer could throw earlier               |        229 |                    263 |
| Entry would gain exports                      |        115 |                      0 |
| Reader can reach the moved region             |         71 |                    131 |
| Read crosses a possible write                 |         10 |                      4 |
| Write would assign to an import               |          4 |                      2 |
| Linked state already exposes the region       |          3 |                     21 |
| Initializer needs a different allocation rule |          2 |                      5 |
| Declared imports omit a dependency            |          2 |                      2 |
| Original module URL or referrer is needed     |          1 |                      9 |
| **Total**                                     |    **437** |                **437** |

Including private producers clears all 115 extra-export refusals. Of those groups, 63 then reach a reader, 31 reach an earlier possible exception, 15 reach an already exposed region, four need an allocation rule and two use the original module's referrer. A placement planner can use this second witness when presenting a group. For example, the `getArrowheadShapes` group and `getArrowheadPoints` on its own both reach the same capture between editor 1242 and 1261. An exchange proof for that case needs to establish when the capturing function can first run. [Upstream shape implementation](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/scene/Shape.ts) · [Upstream bounds implementation](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/element/bounds.ts)

The two missing-import diagnostics are `Store` (1473) and `Snapshot` (1474). A second run tried the derived import list and explicit lists covering the upstream dependencies, including the request back to the editor for unplaced bindings. Twelve of 13 import-list controls passed. All 65 proposals that added a declaration were refused. With the required imports present, moving `Snapshot` ahead of `Store` reaches the constructor's reference to `Snapshot.empty()`. This gives a candidate proof and an early-construction negative control. [Store source](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/store.ts) · [Import-order trials](https://app.buildbuddy.io/invocation/4189bb4e-ac6d-4a65-89b4-fd7ab0afeadc)

## What the checker refused

Each row counts the first reported obstacle when proposing one additional unit. A unit can have further obstacles, and a reported pivot can be a different unit whose evaluation the move advances. Source ordinals below are local to the named chunk. [Per-unit inventory](remaining_startup_blockers.tsv) · [Singleton and group trials](https://app.buildbuddy.io/invocation/32df3c96-9535-462b-877d-14127ca1c57c)

| Singleton refusal   |  Editor |    Main | What the proposed move changes or needs to prove                                                                   |
| ------------------- | ------: | ------: | ------------------------------------------------------------------------------------------------------------------ |
| `throw`             |     229 |     263 | An initializer could throw before code that originally preceded it.                                                |
| `exports`           |     106 |     171 | Importing a private binding back from the entry adds a public export.                                              |
| `reader`            |     143 |      12 | A crossed or already evaluated unit can access the moved region. A closure capture counts as access in this check. |
| `import-write`      |       6 |      19 | A writer would assign to an ESM import.                                                                            |
| `intervening-write` |      10 |       1 | Reordering a read crosses code that could change its binding.                                                      |
| `exposed`           |       3 |       1 | The linked state already contains a path to the protected region.                                                  |
| `location`          |       1 |       2 | Module URL or dynamic import resolution depends on the original referrer.                                          |
| `allocation`        |       1 |       1 | The initializer falls outside the checker's local-allocation rule.                                                 |
| `tdz`               |       0 |       1 | A read can precede initialization. Main 1239 builds the LockButton icon table from two bindings.                   |
| **Total**           | **499** | **471** |                                                                                                                    |

The survey started with the 2,431 accepted editor and main ordinals. It supplied numeric placements for those two chunks, with renames off. The production spec also places the seven shared chunks. Use the counts to prioritize experiments and recheck any candidate in the full authored layout. The 1,658 distinct proposals included each singleton, its transitive private producers, and groups with a common proposed owner. Two further searches tried 18,193 placements with readers or producers in alternative homes and 1,510 groups with crossed units or writers. All three runs refused every proposal they tried. Other group memberships and evaluation orders remain possible. [Alternative homes](https://app.buildbuddy.io/invocation/209b4441-0a91-4f8e-b5a4-c90a95ef147b) · [Crossed-unit and writer groups](https://app.buildbuddy.io/invocation/b37fcb77-8cb2-4c98-8b89-851849396cd6)

The inventory records both trials for each ordinal. `proposed_owner` is the tested destination. `private_dependencies` lists direct, still-unplaced producers in the same chunk referenced by eager reads, deferred bodies or assignments. Follow those ordinals recursively to recover the group. `closure_units` includes the seed. Identical proposals share a trial ID. The [older inventory](deferred_placements.md#remaining-source-mapped-units-in-the-expanded-placement) used a smaller split and counted only source-mapped first-party units.

## Which features would change the outcome?

### 1. Suggest a checked group and a home from the refusal

Of the 277 singleton export refusals, adding the transitive private producers changed the first refusal to `throw` for 188 seeds, `reader` for 69, `exposed` for nine, `location` for five, `allocation` for five and `tdz` for one. For example, editor 675 installs static fields on `ShapeCache`. Moving it alone adds two entry exports. Its direct private producers are 1206 and 1243. Moving the nine-unit closure clears both exports but advances a potentially throwing initializer. Editor 873 illustrates why a producer walk alone is insufficient. It defines `shouldUseWorkers`, has no private prerequisites, and still needs its writer in 874 to avoid assignment to an import. [Trial inventory](remaining_startup_blockers.tsv)

Use the existing `missingDependencies` and `scheduleFailure` witnesses to propose the smallest next experiment. Try a private producer first, then a batch with its consumer. For a write, try co-locating storage and writer. For an order refusal, try the named crossed unit or a change in module evaluation order. Rank existing producer and consumer homes, including homes for generated helpers with no upstream TypeScript file. Deduplicate equivalent proposals, bound the search and return the exact batch the checker accepted or the next witness. [Operations diagnostics and batch interface](../lean/operations/README.md)

Two landed moves give regression tests for the planner. Editor 1746, `getNonDeletedElements`, moved into `data/restore` with its consumer `restoreLibraryItem`. Separately, the 81-unit sidebar and 18-unit locale/startup proposals each failed the exception-order check, while their joint 99-unit proposal passed. A planner should recover these moves from their parent layouts and report the outstanding order witness for the nine-unit `ShapeCache` group. [Consumer-home move](https://github.com/agentydragon/ducktape/pull/22764) · [Joint sidebar move](https://github.com/agentydragon/ducktape/pull/22778)

### 2. Prove the effects of recurrent initializer calls

The nine-chunk authored layout passed. Adding any one of the 179 remaining icon units to its owner failed the exception-order check. Moving all 179 together failed first at 682. [All icon placement trials](https://app.buildbuddy.io/invocation/2ce2ca99-c65e-4bfa-8f4c-99de7590b1ba)

Adding editor 682, `PlusPromoIcon`, to the icons owner puts it before editor 675, which constructs the Rough.js generator for `ShapeCache.rg`. Their linked schedule positions change from 675 at 800 and 682 at 807 to 682 at 808 and 675 at 1413. [Full authored proposal](https://app.buildbuddy.io/invocation/967d4359-c966-4c16-aaca-86011b4a8a6c)

Before evaluating any children, 682 reads `jsxs` from the esbuild namespace created in 332. Its getter forwards to the CommonJS exports object. React assigned `exports.jsxs` in 16. An inherited setter can install an own getter at that assignment. With ordinary exports, the first child calls the unbound `jsx` factory with `"path"`, a fresh object with own `stroke`, `d` and `fill` properties, and no third argument. The factory reads `props.key`, which can also call an inherited getter. [Pinned production slice](../lean/integration/excalidraw/icon_exception_order_test.mjs)

The slice produces the same SVG in either order on an ordinary host. With an inherited read-only `defaultOptions`, the Rough.js constructor's strict assignment throws `TypeError`. Advancing the icon makes the namespace getter's `SyntaxError` or the child getter's `RangeError` observable first. Both hosts satisfy the production promises. A callee summary would have to establish the actual descriptors on both lookup paths. A source-order placement could instead prove that the recovered module's `var` cell starts as `undefined` and its initializer runs at the original position, preserving the first abrupt completion. [Executable exception-order check](https://app.buildbuddy.io/invocation/36157f72-cee5-468e-afcd-e273c9428f4a)

Main 835, `ToolButton`, gives a second test. Its singleton trial names its own initializer. Moving its hook (1547) and context (1534) as well shifts the possible throw to the context's `createContext` call. Reporting the innermost unresolved operation would tell us which summary to implement first. [Trial inventory](remaining_startup_blockers.tsv)

Validate each rule against a positive corpus slice and a crossed effect that observes a different first exception. The bounds-cache control already demonstrates the danger. Advancing editor 1250 across a field installation lets a callback reach a throwing getter. The original throws `TypeError` and the reordered program throws `RangeError`. Keep this refusal and measure how many of the 179 icon placements pass the full checker after each rule. [Executable counterexample](../lean/integration/excalidraw/bounds_cache_write_test.mjs)

#### Icon factory and ShapeCache in the nine-chunk layout

At `78e5390a38`, advancing editor 682 (`PlusPromoIcon`) into the existing
icons module puts its initializer before editor 675. That earlier unit installs
the ShapeCache static fields. In the Operations refusal they appear as linked
units 2351 and 2344 respectively. The [pinned runtime test at #24032](https://github.com/agentydragon/ducktape/blob/727936ec0e50e7b4647a15a515b94aabb5474293/devinfra/js/debundle/lean/integration/excalidraw/icon_jsx_footprint_test.mjs)
executed both orders with the original field installer, RoughJS constructor,
React JSX namespace, clsx, icon factory and all five SVG children.

In an ordinary realm both orders produce the same SVG. If a host supplies an
inherited `rg` and wraps `Object.defineProperty`, ShapeCache's field installer
can add `Object.prototype.mirror` during unit 675. In source order the icon
then has class `rtl-mirror`. Advancing the icon yields the empty class.
Checking just JSX's `key` and `ref` cannot justify this move. The wrapper reads
`mirror` when destructuring its options. Even within JSX, `{ key: undefined }`
takes the props-copy branch and `{}` reuses its input in an ordinary realm.

That run covered the entire contiguous group, editor 682–860, on both
sides of 675. The inherited `mirror` changes 158 SVG class names. A separate
inherited `key` changes the own element keys of all 162 JSX results, including
the two direct JSX producers. The remaining 17 initializers call
`React.memo`. An interop wrapper for `Object.getOwnPropertyNames` can retain
React's exports at 331. Replacing its writable `memo` during 675 gives each of
those 17 results a different display name. The controls check the two sets are
disjoint and cover all 179 declarations. This comparison concerns initialization
across 675 in the pinned slice. It leaves open placements that preserve that
order.

The current [JSX regression](../lean/integration/excalidraw/icon_jsx_footprint_test.mjs)
isolates these effects with a wrapped icon, an explicit mirror option, a direct
element and a memo call. It compares the original and emitted phases with an
early evaluation control. The counts above describe the pinned run only.

The strict nine-chunk replay used the authored members, renames, import
priorities and production host promises. Moving all 179 remaining icons to the
icons module, or to a new module last in the editor import order, reached the
same earlier-throw refusal at 682. Moving 745 alone leaves its SVG producer
744 private. Including 744 brings the possible throw to that producer.
Including the icons, both ShapeCache units and their transitive private
producers makes 189 units. Both their reconstructed homes and a single new
home reach editor 1211, `new WeakMap([])`, as the next possible early throw.

A timing-preserving extraction could move icon construction code to its own
module while invoking it at the original startup position. To count an icon
as moved, the operation would need to prove that every consumer sees the same
ESM binding and element identity, including reads before initialization and
exceptions during construction. The membership rule in the Operations checker
discharges a guarded lookup when the actual linked prefixes establish the
selected branch. It does not establish those call-site or scheduling facts.

### 3. Distinguish retaining a closure from calling it during startup

Editor 1142 defines `pointOnPolycurve`. Its proposed move crosses 1140, `isPointOnShape`, whose function body can reach it. The region witness establishes access. A more precise rule could exchange the units if it proves the captured cell stays live and no call, escape to unknown code or callback reentry in the crossed window can observe its value. Use this pair as a candidate and add a negative case that invokes the observer before initialization. This targets the 155 singleton reader refusals and the 69 reader refusals revealed by producer grouping. Those counts describe different trial shapes. [Deferred-capture fixture](../lean/operations/fixtures/deferred_capture) · [Region witness semantics](../lean/operations/README.md)

### 4. Give order-sensitive and referrer-sensitive code a smaller movable part

When order genuinely matters, a different operation could move a definition or factory into its reconstructed home and evaluate its initializer at the original entry position. Prototype this on one cache or context with a private initializer. Require the same live binding, temporal dead zone, exception timing and object identity, including through import cycles. Check a cyclic early read and a caught throwing initializer before applying the operation to a corpus placement. [Early-read fixture](../lean/operations/fixtures/import_cycles/early_read) · [Initializer exchange fixtures](../lean/operations/fixtures/initializer_exchange)

Only three singleton refusals directly concern location. Editor 872 compares a worker URL with its own `import.meta.url`. Main 1379 and 1566 dynamically import the external bare specifier `@excalidraw/mermaid-to-excalidraw`. Operations already rewrites supported relative literal imports. For these three, try retaining a small URL accessor or import function in the original module. Prove the original referrer, request timing and rejection behavior survive the split. Exercise worker creation and message delivery, and both mapped and rejected bare requests, before counting a move. [Module-location evidence and browser control](deferred_placements.md#module-locations) · [Supported rewrites](../lean/operations/README.md#dynamic-imports-and-importmeta)

# Excalidraw CoreJS proof and artifact coverage

## Certified placement

The goal is a runnable, Lean-certified split of the pinned bundle that recovers the files and members of [Excalidraw v0.18.1](https://github.com/excalidraw/excalidraw/tree/v0.18.1/packages). Review each proposed owner against that source. Track the members still in the entry and the reason each group cannot yet move. The certificate establishes the requested CoreJS guarantee for the emitted placement; source evidence establishes whether a module is a faithful recovery.

| Placement                                                                                     | What the evidence establishes                                                                                                                                                                                                        |
| --------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| [Former browser deployment replay](#browser-deployment-replay)                                | Historical structural certification and Chromium evidence for the checked-in subset. There is no active certified-browser gate until a real placement meets the criterion below.                                                     |
| [236-unit scroll proposal](proposals/scroll/README.md)                                        | Additional upstream groups passed emit, disk and Chromium checks with the recorded Lean order. The same owners were refused with the authored priority. The proposal and its order are separate from the checked-in smoke selection. |
| [Full authored editor and main replay](#building-and-replaying-the-authored-excalidraw-specs) | Compares placement and execution order with the Rust reports and records refusals. It does not establish a certificate for the full split.                                                                                           |

The [unchanged-artifact baseline](identity_baseline.md) compares the original
Excalidraw and library files byte for byte, and records what the ordinary
CLI does with identity requests.

The [v0.18.1 allocation audit](audits/allocation_v0181/README.md) gives the current Rust output counts by input chunk and known original owner, with emitted bytes and historical overlap reported separately.

## Timing

`operations_resolved_bench` runs `operations_resolved` and reports the CLI's wall time as `elapsedMs`. It is tagged `bench` and `manual`, so CI never runs it. Run it by label before and after a change to the Operations checker, ideally on the same runner: `bbr test //devinfra/js/debundle/lean/integration/excalidraw:operations_resolved_bench`. A Tana slice needs gaffer-private's snapshot, so it cannot be a target here.

## Full-spec refusals

`operations_resolved` loads the typed authoring config and modules from
[`excalidraw/spec`](../../../excalidraw/spec) and resolves them in-process in
the Operations CLI. `operations_resolved_selected` uses the same route and
excludes owners absent from the checked-in subset. It checks only the bindings listed in
`deployment_smoke_subset.json`. The subset leaves out each owner's unmovable
members, such as `ORIG_ID` and `DEFAULT_ELEMENT_PROPS` in `constants` or
`COLOR_PALETTE` in `colors`. That is why the selected view passes and the full
view mostly fails. The Rust pipeline reads its own frozen copy (#22245), so the
Rust gate no longer constrains this spec. Both targets pass
`--host-profile standard-globals`; the runs below used its predecessor,
`--host-profile browser-page`.
With the profile the selected view accepts all 46 subset owners, as `lowersplit`
once did ([deployment replay](joint.md)). That replay proved normal completion
under `browser-page`, native metadata, `Math.PI@1` and an empty import map; this
route proves normal completion and uncaught exceptions under the
`standard-globals` premises alone.

| Spec                                                                                                                                    | Owners accepted | Units | Refused |
| --------------------------------------------------------------------------------------------------------------------------------------- | --------------: | ----: | ------: |
| devel before #22239 ([bbr](https://app.buildbuddy.io/invocation/b7cefa16-2ca8-4b04-bf3e-5198aeeefd09))                                  |              12 |   158 |      49 |
| + math owners, #22239 ([bbr](https://app.buildbuddy.io/invocation/ba3d1c59-e461-4e6a-af62-af8dceac2f44))                                |              20 |   188 |      49 |
| + constants/Shape/bounds/average, #22242 ([bbr](https://app.buildbuddy.io/invocation/9142da0a-bfce-4d69-b530-0f183db308c6))             |              22 |   207 |      49 |
| + remaining proposals, helpers, App contexts, #22255 ([bbr](https://app.buildbuddy.io/invocation/62648d61-49a8-4707-858b-b924291051d7)) |              23 |   209 |      57 |
| devel `1236801812` ([bbr](https://app.buildbuddy.io/invocation/c79ea413-84be-4669-ad21-664f1a3fd097))                                   |              25 |   238 |      61 |
| selected, every row                                                                                                                     |              46 |   366 |       0 |

The 8 extra refusals in the #22255 row are new owners that are placed
semantically and wait on the checker items below.

#22310 groups owners into runs and refuses a run as a whole. With the
same spec on devel `10a7e17`, that measures 12/140/74, selected 38/327/8
([bbr](https://app.buildbuddy.io/invocation/a6de21e8-96d8-4c0a-a3ae-0085d2ac33b1)).
`typechecks`, `emitter`, `groups` and `math/angle` share a run with `change`,
and `history` shares one with `App`, so they fail on those owners' refusals.

### Refusal buckets on devel

- **Back edge, 48 of 49 owners.** The owner reads a binding left in its chunk
  that the chunk does not already export. The checker then reports "entry
  exports resolve to different linked cells". A read of a binding the chunk
  already exports is accepted; for example, `typechecks` reads the refused
  `utils` owner's `assertNever`. Statuses: 330 `unclaimed` reads (267 distinct
  units, 165 in `main` and 102 in `editor`), 17 `refused` and 10 `later`.
  Eleven owners mix unclaimed reads with a cascade from another refused owner.
  The checker detail is an order exchange in 22 owners, region exposure in 12
  and retargeting alone in 14.
- **Dynamic `import()`, 1 owner.** `components/App`: the class (main unit 1566) contains `import()`.

### Roots: units that cannot move under today's checker

A unit with `import()` or `import.meta` stays in its chunk. So does every
non-exported unit that reads it, or whose binding it assigns. Closing over
that rule gives 309 `main` units and 62 `editor` units.

| Root                                                                                                              |                                                                                                                                                                             Owners blocked |
| ----------------------------------------------------------------------------------------------------------------- | -----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------: |
| bundled jotai `atom`/store: `import.meta.env` checks (`main` units 23–58)                                         |                                                                        17 `main` owners, every component except Card, PickerHeading, HotkeyLabel, ExcalidrawLogo, DragInput, ActionManager |
| font subsetting: `WorkerPool` reads `import.meta.url`; the lazy `import()` loaders (`editor` 872, 877, 878)       | 12 `editor` owners through `Fonts` → `ExcalidrawFontFace` → `subset-main`: newElement, store, change, restore, clipboard, json, blob, both fonts owners, renderElement, both static scenes |
| i18n: `setLanguage` assigns `currentLang`/`currentLangData` and reads the `import()` locale map (`main` 817, 825) |                                                                                                                                 `t` alone blocks 13 `main` owners (overlaps the jotai row) |
| file-system and image loaders (`editor` 354, 357, 1751, 1767)                                                     |                                                                                                                                                                   `data/json`, `data/blob` |

### Remaining blockers, by owners unblocked

**Needs a checker extension**

1. **`import.meta.env` in vendor code.** Blocks 17 `main` owners. Eleven
   `main` units test `(import.meta.env ? import.meta.env.MODE : void 0) !== "production"`.
   In this esbuild build `import.meta.env` is undefined in every module, so
   relocation would not change the result. The checker needs a premise for that. The owner approved this premise, `import-meta-absent-env@1`, as a separate `--host-premise` flag.
2. **Relocating `import()` and `import.meta.url`.** Blocks 12 `editor` owners
   (font subsetting), `data/{json,blob}` and the i18n loader. That is 7 `editor`
   and 1 `main` `import()` sites. Relocation needs the specifier rewritten
   relative to the new module, and an `import.meta.url` premise for
   `WorkerPool.create`. The owner has not decided this item; the spec does not claim `workers.ts` or its readers.
3. **Init-time calls to bundler and intrinsic helpers ("may throw ahead").** The
   remaining small owners hit these:
   - `__toESM(require_x())` namespace aliases: 254 in `main`, 5 in `editor`.
     Every React component has one for `react/jsx-runtime`. Card, PickerHeading,
     HotkeyLabel and ExcalidrawLogo are refused only for this.
   - `__commonJS` wrapper creation: 7 in `main`, 9 in `editor`. es6-promise-pool
     blocks `utils` (65 units); lodash.throttle blocks `scene/Scene`.
   - `__publicField(C, "f", new WeakMap)` static fields: 3 in `main`, 10 in `editor`.
     `ElementBounds.boundsCache` blocks `getElementBounds`, and through it scroll,
     collision, sizeHelpers, resizeElements, snapping and linearElementEditor.
   - `new Set`/`Map`/`WeakMap`: 11 in `main`, 9 in `editor`, for example
     analytics' `ALLOWED_CATEGORIES_TO_TRACK`.
   - Host and intrinsic reads: `navigator.*` (`isAndroid` blocks transformHandles
     and resizeTest), `devicePixelRatio` (appState), `Symbol.for` (`ORIG_ID`),
     `"…".toLocaleUpperCase()` (`DUMMY_TEXT` blocks textMeasurements and
     textWrapping), `new Random(Date.now())` (random) and
     `getSpecificColorShades` calls (`COLOR_PALETTE`).

   A `browser-page`-style premise for these (like `Math.PI`) covers most of it.
   The bundler helpers are fixed, local functions and could get a proved summary.

4. **Init-time member read of another live object.** `DEFAULT_ELEMENT_PROPS`
   reads `COLOR_PALETTE.black` ("not a local allocating declaration"). It blocks
   appState, newElement and restore.
5. **Region exposure.** A non-exported declaration cannot move while an earlier
   residual unit reads it. This blocks `getDiamondPoints` (read by
   `deconstructDiamondElement`, so `element/utils` stays), `getBoundsFromPoints`
   and `getLinearElementRotatedBounds` (read by `ElementBounds`),
   `getCenterForBounds` (so `heading` stays) and `getVisibleElements` (so `scroll`
   stays). A batch move would avoid it, but batch mode fails on App's `import()`.

**Spec recuts tried** (none kept: each drops correct claims, and none makes
the owner pass; each refusal points back to a checker item above)

| Recut                                                                                                        | Next refusal                                                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `utils` without `PromisePool` and its `Pool` alias (63 units)                                                | Region exposure of `toBrandedType` (editor 601), even with `math/range` ordered first. [bbr](https://app.buildbuddy.io/invocation/dfbbfe40-9114-46d0-b1dc-bc5258e71f58) |
| `App` as its contexts and hooks only, without the class and its state                                        | Main unit 75, `__toESM(require_react())`: may throw ahead (item 3). [bbr](https://app.buildbuddy.io/invocation/4241f8b3-fd8e-47bd-9103-2e8f2c510240)                    |
| `textMeasurements` without `DUMMY_TEXT` and its readers `isMeasureTextSupported` and `getApproxMinLineWidth` | The `charWidth` IIFE: may throw ahead (item 3). [bbr](https://app.buildbuddy.io/invocation/dfbbfe40-9114-46d0-b1dc-bc5258e71f58)                                        |

### CommonJS require thunks stay in the chunk

`ns = __toESM(require_es6_promise_pool())` (editor unit 307) and
`is = __toESM(require_lodash_throttle())` (306) stay unclaimed in the editor
chunk. Each is the first call of a lazy CommonJS require thunk, which runs the
vendor module body. First calls stay pinned because nothing yet proves a
vendor module body free of observable effects. That is a modeling and proof
gap; `vendor-proofs-design` is designing proven vendor-function summaries.

- **`utils`** is refused only for `ns`: `PromisePool` reads it lazily, in its
  constructor. A lazy read of a binding left in the chunk is still a refused
  back edge ([no back edges](#full-spec-refusals)). Lazy cycles are admitted
  only between moved owners.
- **`scene/Scene`** is refused for four unclaimed Scene.ts helpers
  (`getNonDeletedElements`, `validateIndicesThrottled`, `hashSelectionOpts`,
  `isIdKey`; units 1688–1691). Claiming them would not help yet:
  `validateIndicesThrottled = throttle(…)` reads `is` eagerly at module
  initialization.

Unblocking `utils` needs either a proof that es6-promise-pool's module body is
effect-free, after which `ns` gets its own owner, or a policy decision on lazy
reads of chunk bindings. `Scene` needs the lodash.throttle proof, because its
read of `is` is eager.

## Diagnostic census

Run the experimental Lean checker against the public, pinned Excalidraw bundle:

```sh
bbr test //devinfra/js/debundle/lean/integration/excalidraw:excalidraw_certificate_census
```

This manual investigation target inventories every JS chunk. It probes the main
entry, shared editor, shared roughjs, and smallest chunk with more than ten
source statements, plus every chunk for which the frontend reports no module
correspondence refusals. Each probe uses the actual Effects output, with
default premises, and the CoreJS frontend with outside imports treated as the
world. No source code, import.meta expression, or unsupported statement is removed.

For each selected chunk, the harness tries all statements in one module
(`identity`), a prefix in another module (`prefix`), and alternating statements
in two modules (`alternating`). Imports and exports stay in the entry module.
These are diagnostic placements, not recovered upstream module boundaries or a
translation of the Rust Excalidraw spec. They are not a search over partitions.
Two editor probes keep the worker factory (unit 872) in the entry. One moves the
usual prefix except for the factory (`prefix-fixed-factory`), and one stops the
prefix just before it (`prefix-before-factory`). Both use the original chunk
filename so the entry can be served at the original URL. The other probes use
`entry.mjs`. A successful investigation target means the measurements
completed, not that its splits were certified or executed successfully in a browser.
The census results below are historical structural and CoreJS model diagnostics. Current `split_diagnostic` verdicts lower source AST directly; unsupported units produce no model verdict. The historical model counts below used a separately generated CoreJS program and do not establish a current splitter verdict.
Only an artifact-verified success from the normal `lowersplit` command certifies
emitted JavaScript; diagnostic model proofs do not validate the printer's output.

Each subprocess has a 180-second budget. A killed process is reported separately
from rejection. Outputs retain the complete AST, model, actual footprints, plans,
checker stdout/stderr, and `--move-report` JSON. The latter reports individual
statement categories and up to 64 failing inverted pairs in original source IDs;
it is diagnostic evidence, not a certificate bypassing the checker's other premises.

For the main entry, the [first renderer placement](main.md) isolates the missing proof for a retained module metadata reader.

## Replaying the authored Excalidraw placements

```sh
bbr test //devinfra/js/debundle/lean/integration/excalidraw:excalidraw_authored_placements
```

This is an explicit Rust-placement/ordered-plan comparison. It reads
`excalidraw:spec_placements` (authored ownership alone) for the full view and
`excalidraw:selected_deployment_placements` for the historical selected subset.
The separate `selector_resolution_oracle_test` compares Rust resolver reports
with the in-process Lean selector output. Unclaimed units stay in the entry,
which keeps the original chunk filename. Lean's `split_diagnostic` chooses the
evaluation order for both views.

Only `editor` and `main` have named module assignments in the Excalidraw spec.
The shared roughjs chunk stays in its entry. The vendor swap on the roughjs
entry stub is a separate transformation.

See the [current strict fidelity report](strict_fidelity.md)
for the executable-row denominators, per-owner artifacts, independent refusals,
and the nearest host-independent feature region.

### Strict certification of the scroll module

```sh
bbr test //devinfra/js/debundle/lean/integration/excalidraw:excalidraw_scroll_certificate
bbr test //devinfra/js/debundle/lean/integration/excalidraw:excalidraw_scroll_single_certificate
```

The authored editor placement assigns `isOutsideViewPort` (unit 1336) and the two
exported helpers (1337 and 1338) to `packages/excalidraw/scene/scroll.mjs`.
CI keeps the two exported helpers as the strict namespace-refusal replay. The
on-demand single trial moves only `#1337`. Each keeps the other units in source
order in `chunk-PN7KOLDJ.js`. The replay resolves the stable `editor.js` alias
via the generated JS roster and submits an explicit plan to the splitter
on the original esbuild file. It checks that all 13 `import()` and
`import.meta` sites stay in that entry, the 11 relative dynamic imports resolve
to existing bundle files, and the scroll module uses a new asset path.
Each target records the source filename, authored placement, and rejected
certificate verdict. The [first-refusal report](scroll_refusal.md) records
the separate source classification and dependency-closed reductions.

One target needs the existing editor module record. Unit `#1751` imports
`image-GAAHSSAO-YDUOJAAS.js`, which statically imports `ok`, `pk` and `qk`
from `chunk-PN7KOLDJ.js`. This unit follows the moved scroll function in both
orders. A behavioral proof must preserve the live export cells seen on re-entry
and account for the promise returned by the loader.

Both targets request two placements through `split_diagnostic --plan`.
The report-only runs leave their output directories absent and preserve the structural conflict
counts as sidecars. The report does not certify an output artifact.

| Units moved                         | Inverted conflicts | Failed check |
| ----------------------------------- | -----------------: | ------------ |
| Exported scroll pair, 1337 and 1338 |                518 | `OrderOk`    |
| 1337 only                           |                259 | `OrderOk`    |

Unit 1337 creates the arrow `Jb`. Its body reads no module bindings. The other arrow, `Qb`,
reads `Jb` and five bindings resident in the entry. The test records the source-level binding
reads and probes the pinned provider directly in Node; it does not execute an unchecked output tree.
[Alias replay](https://app.buildbuddy.io/invocation/50a13338-069e-4061-a8b3-d049f7740076)

The first five conflicts for the single-arrow placement are with units 5–9. Unit 5 is the
first statement after five named-import declarations and initializes `po` with `Ve(callback)`.
The import resolves to export `b` of `./chunk-BLPUKQJE.js`. The probe calls that exact
provider export with a counting callback. Creating the wrapper calls the callback zero times.
Loading it twice calls the callback once and returns the same exports object both times.
The probe runs the provider in Node. It does not execute the complete editor.

The separate CoreJS theorem covers wrapper creation and the independent arrow declaration from
a common linked environment. Both orders reach exactly the same successful final states.
[Linked reproduction](../../x/corejs_research/CoreJSResearch/WrapperLinked.lean)

The single-arrow move plan records 259 structural source-order conflicts. All
cross `#1337`, including the conflict with the first source unit after imports.
The test records them in `scroll-move-report.json` alongside
`import-boundary.json` and `diagnostic-plans.json`. The reduced case in
[`host_profile_test.mjs`](https://github.com/agentydragon/ducktape/blob/86fdb4774330bc6180bfe09afe107a83893e02ac/devinfra/js/debundle/lean/x/ordered_plan/linked/host_profile_test.mjs) uses a
small imported wrapper and reproduces the ambient `Symbol.for` refusal. A
lexical `Symbol` binding passes strict certification and the Node control in
the existing local host-binding proof.
[Scroll experiment](https://app.buildbuddy.io/invocation/15221e72-0c85-46fe-8be6-354e108878e3)

### Full scroll owner acceptance

The upstream [`scene/scroll.ts`](https://github.com/excalidraw/excalidraw/blob/a2ec2889babf7d2295469c6d90ebe77fae57df84/packages/excalidraw/scene/scroll.ts)
has three recovered members in the [authored placement report](strict_fidelity.md).
A successful replay would publish the exact entry and owner files at
`all-outcomes`, recheck them from disk, and reject a modified owner. Chromium
would then load the same routes at the original origin and exercise the
**Scroll back to content** control on an offscreen rectangle. The upstream
handler calls `calculateScrollCenter`. The current ordered certificate
supports one declaration source chunk.

### Browser deployment replay

The stock `//devinfra/js/debundle/lean:operations` binary takes the pinned JS, authored YAML and deployment promises. It emits ordinary JavaScript. The integration package supplies fixtures and checks the result. The [older deployment replay](joint.md) used a [selected ownership subset](../../../excalidraw/deployment_smoke_subset.json).

`excalidraw_operations_split_browser_smoke` runs the full-spec Operations CLI
from the authored YAML config and owner modules on this pinned bundle and checks the
[25 accepted owners and their 238 source units](operations_accepted_placements.json).
It overlays the CLI's changed `main.js`, editor chunk and new owner files at
their original routes. Fresh Chromium contexts on one origin check the fetched
bytes, initial UI, drawing, namespace and geometry behavior. An entry wrapper
stops an `addEventListener` recorder after the `main.js` static import graph
evaluates. The baseline Chromium replay recorded 145 registrations per graph.

The stock CLI produces the deployable split. The separate [EditorInit runner](EditorInit/Runner.lean) uses the same parser, linker, evaluator and Operations certificate. It runs the full-lowering path with a test observer and compares its accepted moves and output bytes to the stock invocation. It also reparses the original and emitted files. [Page](EditorInit/Page.lean) supplies the browser world under which the test asks whether initialization finishes. [Trace](EditorInit/Trace.lean) records what executed. These files are dependencies of the test runner. An application consuming the emitted JavaScript only needs the ordinary deployment inputs.

The regression requires all 238 declarations in all 25 groups to run on both sides, normal completion and matching synchronous observations. It saves CoreJS reports and Chromium startup observations for comparison. A successful Chromium replay exercises the browser implementation. The normal-completion theorem also needs a successful trace in the stated CoreJS world.

**Deployment assumptions.** The entry is the pinned browser `main.js`. Its static imports share one ES-module registry and one ECMAScript realm initialized with the deployment’s standard intrinsics. The Operations check uses `--lower-all` and the `standard-globals` and `import-meta-absent-env` promises. The former covers the Math, Symbol and collection bindings it lists. The latter says that reading `import.meta.env` gives `undefined` throughout initialization. The [page model](EditorInit/Page.lean) specifies each additional host binding and method it answers. Its `page_satisfies` theorem checks the two CLI promises for every state of that world.

The native comparison uses the pinned page with an empty `div#root`, its original assets, and `window.EXCALIDRAW_ASSET_PATH = "/"`. Each run gets a fresh Chromium context at the same origin. Before loading the entry, the harness checks the root, global aliases, little-endian typed arrays, device scale, intrinsic array species, and the absence of CommonJS, AMD, Buffer and CRC override globals. It records the actual navigator strings, the clipboard feature checks, the milliseconds returned by synchronous `Date.now()` calls, and the original browser’s two synchronous `Math.random()` results as binary64 bits with their native radix-36 spellings. The emitted browser replays those clock and random values and checks its own clipboard features. Both CoreJS runs consume the same inputs. An exhausted input stream or leftover values fail the test.

An entry wrapper stops the recorder when the static graph finishes evaluating. The model reads listener option getters through CoreJS, including React’s passive-event probe. The test compares the ordered registration targets, event types, listener types and option argument shapes against Chromium, the resolved dynamic import requests and modeled output across graphs, and the selected file-system import alternatives against the browser’s fetched modules. The gate also compares the ordered `src` content attributes of detached images created during initialization. The browser also records the root’s child element count at the exact synchronous return and again once the toolbar is ready. Both [pinned browser runs](https://app.buildbuddy.io/invocation/7ca777f1-56f7-4e4c-9cae-046d3c4d31c8) went from zero children to one. The native UI check subsequently draws a rectangle and checks the module namespace and geometry export. Promise reactions, module-load completion and rendering occur after the synchronous boundary.

Chromium selects React's `MessageChannel` scheduler. Initialization constructs one channel, reads `port2` and `port1` in that order, and attaches the scheduler function to `port1.onmessage`, which enables that port. The browser comparison observes those native operations through static module return. Message delivery occurs in a later task, and the pinned startup trace contains zero `postMessage` calls. [Chromium scheduler trace](https://app.buildbuddy.io/invocation/435f9db0-6f56-4b5a-8462-484c7018ee17)

Startup constructs the editor’s bidi expression from two BMP range classes. CoreJS allocates it with the standard RegExp prototype, source and flag slots, and the initial `lastIndex` descriptor. The constructor and boolean matcher recognize the flagless `^[^ranges]*[ranges]` grammar, and matching uses UTF-16 code units. The editor’s no-argument locale uppercase initializer uses ASCII letters and digits. The page model declines explicit locales, non-ASCII strings and lowercase `i`, whose uppercase form can depend on the locale.

Six editor classes extend `Error` and one extends `DOMException` during initialization. The model uses the checked Chromium constructor and prototype descriptors, including the `DOMException.prototype` link to `Error.prototype`. The seven constructor bodies are deferred. Constructing an error instance or invoking a native DOMException getter ends the model run as unknown. [Chromium descriptor probe](https://app.buildbuddy.io/invocation/8cf78d51-5edd-4f5e-b5ce-f5a59db9ffed)

The worker-pool class defines fixed-key methods during initialization. Only its deferred `create` body reads `import.meta.url`. The browser records the adjacent `typeof Worker` feature probe as a shared deployment input for both model runs. The linked lowerer keeps that class in the editor chunk and resolves the reads against that chunk’s path while constructing the ordinary class and method objects.

Chromium enqueues one microtask before static module return. The root still has zero child elements at return. React’s callback runs later and the toolbar becomes visible. The native comparison records the order of listener registrations, clock and random reads, channel operations, canvas context requests, and microtask scheduling across those API boundaries. [Browser microtask capture](https://app.buildbuddy.io/invocation/a460523d-b9fa-468a-91f4-f13e635ee64e)

The paired model run passed the end of the editor chunk and stopped in the main entry at the layout-effect feature check (`window.document != null`). CoreJS reported `host value document is inspected` at original unit 585 and emitted unit 560. The original evaluated 2,488 units, including 233 moved declarations. It completed 23 owners. The five remaining declarations belong to the color picker utilities and history. The split evaluated 2,493 units, including all 238 declarations across all 25 owners. The certified baseline trace equaled the independent original trace and the verdict withheld its normal-completion claim. Chromium recorded equal startup observations with 156 ordered calls on each side. [Integrated run and artifacts](https://app.buildbuddy.io/invocation/bf26d8ee-e88b-453c-b4c8-aef482cc4708)

For the certified pair of CoreJS programs, `certified_normal_of_trace` combines a normal baseline trace with the Operations proof. Under its host promises, the certified candidate reaches the same full final state and cannot exit `unknown` at any evaluator bound. The fully lowered CLI invocation traces its own `originalLink` under the
recorded page deployment. It checks the exact host promises and verifies that
installing the published layout's template registry gives the certificate's
candidate. The successful verdict records that the theorem applies after the
CLI's independent readback has checked the published syntax with its original
ordinal identities. The browser gate also reparses and runs the
actual emitted files.

The CLI’s accepted placement still carries its general up-to-stop guarantee. The concrete deployment regression separately requires two normal runs and compares their recorded effects with Chromium. Neither a successful CLI acceptance nor a matching pair of early stops satisfies this regression.

```sh
bbr test //devinfra/js/debundle/lean/integration/excalidraw:{excalidraw_operations_split_browser_smoke,excalidraw_original_editor_browser_smoke,bare_import_browser_test,native_metadata_browser_test}
```

### Direct AST lowering for negated initializers

On the same authored placement, adding logical negation and negated number literals to Lean's ESTree lowerer gave these historical counts. Each row counts source units after static imports are removed. The replay predates source-only diagnostics; `externallyLowered` records how many statements came from the supplied CoreJS program.

| Chunk  | Non-import units | Directly lowered before | Directly lowered after | Still externally lowered |
| ------ | ---------------: | ----------------------: | ---------------------: | -----------------------: |
| Editor |            1,782 |                     469 |                    472 |                    1,310 |
| Main   |            1,620 |                     169 |                    179 |                    1,441 |

Both placements still fail `OrderOk`. The editor still has 70,439 inverted pairs without a move proof. These operators were already available to the move checker through the external lowering. [Baseline replay](https://app.buildbuddy.io/invocation/2f60d14e-bc44-4045-80f7-59d6c223643b) · [Unary lowering replay](https://app.buildbuddy.io/invocation/2151901a-bb18-401a-b5b7-e7fe709aaddb)

### Proved moves for negated initializers

The editor replay has 294,024 inverted pairs after excluding imports. On the
same schedule, extending the allocation proof to logical negation and negated
number literals reduced pairs lacking a move proof from 73,489 to 70,439.
All 3,050 newly covered pairs already passed the structural independence check,
leaving 19,024 such pairs without a move proof. Unit 1584, a tool-options
object initialized with `!0` and `!1`, accounts for 1,024 newly covered pairs.
Unit 103, a zlib constants object with negative error codes, accounts for 236.
The complete editor schedule still fails `OrderOk`.
[Baseline pair report](https://app.buildbuddy.io/invocation/9b56495c-aa2a-4034-a2ce-674fc72cf55b) ·
[Extended proof pair report](https://app.buildbuddy.io/invocation/30d817ef-4e12-4d32-84a2-8ace0c26cda6)

## First run: 2026-11-21

[BuildBuddy invocation](https://app.buildbuddy.io/invocation/541244a8-ccf7-415e-a939-3081ff2ac7b9).
The test completed in 82.5 seconds; no subprocess hit its budget.
The 79 chunks contain 4,937,119 bytes and 5,312 numbered source statements.
The frontend produced 3,277 modeled units and 1,806 opaque units; the remaining
229 numbered statements do not become executable units. There were no frontend
failures. Separately, the frontend flagged 14 occurrences of `import.meta` and
12 of dynamic `import()` for correspondence restrictions.

| Chunk                                    | Statements | Modeled units | Opaque units | Effects touching the world |
| ---------------------------------------- | ---------: | ------------: | -----------: | -------------------------: |
| Main (`main.js`)                         |      1,628 |           567 |        1,053 |                      1,442 |
| Editor (`chunk-PN7KOLDJ.js`)             |      1,787 |         1,119 |          662 |                        277 |
| Roughjs (`chunk-X4ON7R5K.js`)            |         73 |            37 |           35 |                          0 |
| Small shared chunk (`chunk-BLPUKQJE.js`) |         11 |             2 |            8 |                          1 |

Opaque counts are not counts of unprovable moves: existing rules cover some
opaque closure allocations. Reasons reflect the first unsupported construct
encountered in a unit, not all unsupported constructs or executed operations.

| Chunk              | Identity                                             | Prefix                                               | Alternating                                                       |
| ------------------ | ---------------------------------------------------- | ---------------------------------------------------- | ----------------------------------------------------------------- |
| Main               | Structural pass; `import.meta` blocks semantic slice | `OrderOk` fails                                      | `AssignsHome` and `OrderOk` fail                                  |
| Editor             | Structural pass; `import.meta` blocks semantic slice | Structural pass; `import.meta` blocks semantic slice | `AssignsHome` and `OrderOk` fail                                  |
| Roughjs            | Proved order-kept slice                              | Proved order-kept slice                              | Structural pass; 21 of 630 inverted pairs lack a proved move rule |
| Small shared chunk | Proved order-kept slice                              | Proved order-kept slice                              | `OrderOk` fails                                                   |

There are four proved order-kept results, three structurally accepted results
blocked by module identity, one structurally accepted reorder lacking move proofs,
and four structurally rejected plans. None of these probes uses the new
certified-binding move slice.

The first module-identity blocker in main is statement 23, a function whose body
reads `import.meta.env.MODE`. In editor it is statement 872, a worker-pool class
whose static factory compares its argument against `import.meta.url`. Leaving
these as opaque code does not remove their dependence on the file URL.

Roughjs is the useful next proof probe: its alternating plan passes all nine
structural checks, with no world effects, but the first failed move crosses
statement 10 before statement 9. Statement 9 is a derived class; statement 10 is
an opaque plain class whose methods use `Object.assign`. Expanding binding-only
operator proofs cannot cover this pair. The follow-up report separates closure
allocation coverage from missing class/heap semantics before choosing a rule.

## Follow-up: the actual missing move rules

[Diagnostic run](https://app.buildbuddy.io/invocation/46409525-90bb-4ad7-80fb-62badb4255b6)
completed in 108 seconds, with the same verdicts and no subprocess timeouts.
`FootprintsOfSyntax` passes for all four selected chunks. Accepted binding
certificates number 175 in main, 469 in editor, two in roughjs, and zero in the
small chunk. In every case every syntactically supported binding summary is
covered by its actual Effects footprint. That is useful coverage, but does not
satisfy the other premises of a complete split theorem.

All 21 failing roughjs pairs involve at least one of eight opaque class
initializers: source units 9, 10, 11, 12, 16, 67, 68, and 70. Seven are plain
classes; unit 9 has `extends`. The other endpoints are these classes, object
initializers (13, 17, 26), or string literals (66, 69). The plain classes become
opaque because their deferred bodies use constructs such as `Object.assign`,
spread arguments, exponentiation, `for…of`, or a browser global. Those bodies do
not execute just because the class is created. Today the frontend's opaque
allocation metadata recognizes functions/arrows, not classes, so the checker
cannot apply the same allocation reasoning here.

**Recommended next experiment:** preserve a plain class's creation structure while
representing unsupported method/constructor bodies as opaque code, then prove or
reuse the relevant allocation commutation rule. Keep computed keys, static
initializers, inheritance, and other eager class work explicit. Re-run the exact
roughjs plan and measure the reduction from 21 missing pairs. The derived class
is a separate semantic obligation; none of this permits labeling arbitrary class
evaluation inert. This is a better-supported priority than adding more binding
operators or implementing every unsupported method-body feature.

For main/editor, module identity is an independent workstream: determine whether
a split preserves the relevant URL/environment observation or whether the model
and emitter need an explicit source-module-identity treatment. Do not erase
`import.meta` or silently assume its value is irrelevant.

## Plain-class implementation result

The first integrated run with plain-class creation and opaque bodies is
[071626dd-6cc2-4e93-9b2b-0e41123c4dcb](https://app.buildbuddy.io/invocation/071626dd-6cc2-4e93-9b2b-0e41123c4dcb).
The census and axiom audit passed. The exact roughjs alternating placement still
passes every structural check. Missing pair proofs decrease from **21 to 7** out
of the same 630 inverted pairs. All remaining pairs cross derived class unit 9:
`(10,9)`, `(12,9)`, `(16,9)`, `(26,9)`, `(66,9)`, `(68,9)`, `(70,9)`.
The complete reordered split therefore remains uncertified; no derived-class
permission was introduced to make it pass.

| Chunk              | Allocation-only statements before | After | Whole opaque statements before | After |
| ------------------ | --------------------------------: | ----: | -----------------------------: | ----: |
| Main               |                               785 |   799 |                          1,053 | 1,039 |
| Editor             |                             1,305 | 1,322 |                            662 |   649 |
| Roughjs            |                                31 |    39 |                             35 |    27 |
| Small shared chunk |                                 3 |     3 |                              8 |     8 |

These categories overlap with inert statements; they are not a partition.
A modeled top-level class can still contain opaque bodies, which `chunks.json`
now records separately as `opaqueBodies`. Main/editor's module-identity guard and
the rejected structural plans remain unchanged. The next roughjs obstruction is
inheritance, which needs its own treatment of superclass evaluation and prototype
access; it is not covered by the plain-class allocation proof.

## Default-derived semantics result

[Census and proof audit](https://app.buildbuddy.io/invocation/278a43b6-d8cf-4bd5-8aec-1ce30a373bee)
passed with default-derived class semantics. Roughjs unit 9 is now modeled
(`opaque: false`); it remains outside `allocatesOnly` and the binding certificate.
The same alternating plan still has **7 missing proofs among 630 inverted pairs**,
with the same endpoints listed above. The other plans retain their verdicts.

The model covers this subclass's implicit constructor and opaque method body.
Closing the seven proof gaps requires stable reads of the existing superclass and
its prototype; the plain-class locality theorem does not permit those heap reads.

## Roughjs alternating split: model proof

The diagnostic checker now covers every move in the alternating placement of the 73 roughjs units.
This proves the plan in CoreJS under its stated premises; it does not verify emitted JavaScript artifacts.
All 630 inverted pairs are covered. The JSON move report records the seven
pairs listed above under `pairwiseFailedPairExamples`, sets
`certifiedClassHeritage` to true, and reports zero remaining failures.

Unit 6 binds the plain base class `T`. Unit 8 creates another subclass of
`T` and preserves its constructor and prototype. With those facts established,
unit 9 can move past the seven active declarations in the alternating plan.
For every CoreJS world, the split ends normally in a given state exactly when
the bundle does. The other eleven probe verdicts match the default-derived
census. [Census and inheritance differential suite](https://app.buildbuddy.io/invocation/6d319638-a866-4e58-a82c-144fbcff326f)

## Two subclass moves on the pinned roughjs chunk

The [roughjs heritage test](roughjs_heritage_test.mjs) uses all 73 units of
`chunk-X4ON7R5K.js`. Its placement runs the independent class allocation #10
before both #8 and #9. The [original checker](https://app.buildbuddy.io/invocation/57916dc0-55c6-4e49-b5eb-f907b73ac57f)
rejects the two inversions (`(10,8)` and `(10,9)`); one subclass slide leaves
the other inversion unproved. The [updated checker](https://app.buildbuddy.io/invocation/8a4dca69-f439-4051-b20e-2635cc074640)
accepts both slides with matching source footprints and a valid plan. Each
slide establishes the same lexical parent `T` from unit #6 and checks that
intervening units preserve its constructor and own data prototype. The
intermediate orders are checked as permutations. The guarantee remains
CoreJS normal completion for this plan; the test does not publish a split.

An execution probe uses the unchanged `T`, `H` and `N` declarations. Both
subclasses forward the supplied helper to `T` and inherit its methods.
Node also runs the reordered class allocations with throwing ambient
`Object` and `Math` getters: the methods that mention them are deferred.
For the negative control, replacing `T` with `0` causes class creation to
throw before construction in Node and CoreJS. Moving the subclass declarations
ahead of the replacement makes the Node control succeed and the move checker
refuses that placement.

## Roughjs public bindings and facade

The [terminal-export test](roughjs_terminal_exports_test.mjs) checks the
pinned 73-unit RoughJS chunk and its original `export { Z as a, L as b, is as c }`
row. Node runs the original graph directly and through `vendor/roughjs.js`.
The facade's default resolves to the chunk's live `c` export. Both routes
give the same seeded geometry, drawing effects, callable source text, and
constructor identities. The [earlier constructor regression](https://app.buildbuddy.io/invocation/f0012e65-f9d9-4679-8815-b8d1f53226c8)
records the historical 11-unit split and disk reread.

## How much can be split without modeling module URLs?

The pinned bundle contains 76 chunks (1,890 numbered source units) for which the
frontend flags neither `import.meta` nor dynamic `import()`. Main, editor, and
the subset worker are outside this count. Each row counts only placements that
move at least one unit into `part.mjs`. A unit can appear in both rows.

| Placement   | Nonempty candidates | Pass structural checks | CoreJS model proof applies | Units moved in model-proved plans |
| ----------- | ------------------: | ---------------------: | -------------------------: | --------------------------------: |
| Prefix      |                  64 |                     64 |                         64 |                               783 |
| Alternating |                  65 |                     60 |                         60 |                               801 |

Choosing the larger placement with a CoreJS model proof per chunk gives **837 units moved across
65 chunks**. The 53 nonempty locale chunks account for 742 of those units
(14 apiece); the other 12 chunks contribute 95. Each model proof covers one complete chunk under the checker's
outside-import premises. The census checks each chunk separately. It does not
establish equivalence of loading all 65 splits together.

All 64 prefixes with a model proof preserve order. Of the 60 alternating plans with a model proof,
57 invert at least one pair. All five rejected alternating splits fail `OrderOk`;
`chunk-ZQ22LJCO.js` also fails `AssignsHome`. Eleven chunks have no nonempty
placement in either family. One of those, the pica wrapper, fails even the
identity control: CoreJS expects statement 2 to declare `*default*`, while the
Effects footprint declares no name.

In editor, keeping the factory in place and moving the other 887 prefix units
fails `OrderOk`. Units 873 through 892 would run before unit 872; the move
report lists all 20 inversions as unproved.

Ending the prefix immediately before the factory moves **867 units** and passes
all nine structural checks with zero inversions. The emitted plan places unit
872 among the 920 units in the original editor filename. The CoreJS model checker still declines
a model proof because its correspondence check sees the factory's
`import.meta.url` in the complete input. This run checked the placement and
model-proof verdict; it did not verify emitted artifacts or execute the editor in a browser.
[Census results and emitted plans](https://app.buildbuddy.io/invocation/eac77bf3-3e55-42ce-b345-28952b567496)

## Editor units 474 and 475

The authored split runs the app-state factory declaration (475) before the
pixel-ratio lookup (474). Unit 442 creates `S8 = [1, 2, 3]`. Unit 474 calls
`S8.includes(devicePixelRatio)`. Both the array and the factory binding `Ii`
are exported, as `pa` and `La`. The analysis treats exports as reachable by
outside code during initialization. Its default premises allow an observer to
install an own getter on an escaped array. In a diagnostic replay, the first
reason unit 474 ran unknown code was a property read on an object held by the
world. Its direct writes excluded `Ii`. When Effects added the escaped names,
`Ii` entered the final set of 1,545 possible writes. The authored editor
placement still failed `OrderOk`.
[Diagnostic replay and editor checker log](https://app.buildbuddy.io/invocation/5dad087a-2a49-4a2d-ae87-c8b1b5bff654)

A reduced regression (from the `inert_escape_test` corpus, removed in #20479) gives a host an array and a callback
that reads the factory binding. The host adds a getter at index zero. The
standard `includes(2)` reads that index and the getter calls the callback.
The source prints `undefined` and the reordered program prints `function`;
both then print the same scale and exit normally. Both Lean checkers reject
the move. With a private dense array and a primitive search value, both accept
the control and Node prints the same output for both orders.
[Executed regression and control](https://app.buildbuddy.io/invocation/bad734bf-9b16-4cdc-b1f3-842aaba0c8c4)

Certifying this pair for Excalidraw would require evidence about what outside code
can observe during this initialization, including the host global read. The test
establishes that the receiver and its observers matter under the current premises.

## Constructor calls crossing opaque arrow allocations

The editor replay after the local-negation proof has 1,619 structurally
independent crossings between opaque `new` initializers and opaque arrow
allocations. Grouping the inverted pairs by the constructor's source unit gives:

| Constructor | Initializers | Crossings | Arguments                                                    |
| ----------- | -----------: | --------: | ------------------------------------------------------------ |
| Array       |            6 |       804 | Three numeric binding reads and three arithmetic expressions |
| Set         |            5 |       426 | Arrays of string literals                                    |
| WeakMap     |            2 |       199 | No arguments or an empty array                               |
| RegExp      |            1 |       130 | Template with two substitutions                              |
| Map         |            1 |        60 | No arguments                                                 |

For unit 46, `new Array((Oi + 2) * 2)`, the preceding initializers give
`Yi = 256`, `SU = 29` and `Oi = Yi + 1 + SU`. That explains the intended
576-element sparse array. It does not establish the identity of the global
constructor at evaluation time. CoreJS lowers all five global names here to an
opaque statement. Effects tracks visible intrinsic patches and assumes P1 for
unseen patches. Its `Array` summary does not provide a CoreJS constructor or a
proof of correspondence for sparse arrays.

The executable controls of the `inert_escape_test` corpus (removed in #20479; in the git history)
move a factory initializer across (1) an in-bundle replacement of `Array`
and (2) a call to the original `Array` whose length expression runs `valueOf`.
Each original prints `undefined`, each forced split prints `function`, and both
checkers refuse both moves. A constructor-name rule would miss these cases.
The next candidate independent of intrinsic constructor identity is destructuring:
eight declarators crossing opaque arrows account for 1,072 pairs. Unit 105 reads
named fields of unit 103's zlib constants object. A proof would need to establish
which object is read and that each property access is an own data-property read.

[Pair report](https://app.buildbuddy.io/invocation/30d817ef-4e12-4d32-84a2-8ace0c26cda6)

## Flat object destructuring in the editor

All eight declarators in the constructor census follow-up now lower as property
reads in a single numbered unit. Units 105, 188, 220 and 287 read 18, 9, 11
and 8 keys, respectively, from unit 103's zlib constants object `Ui`. Together
they account for 536 of the 1,072 candidate crossings. Unit 104 reads a
different object (`s6`) between the creation of `Ui` and its first pattern.
Unit 200 aliases `Ui` before the last two patterns. A certificate needs to
establish the receiver and its descriptors in the state at the proposed swap.
The editor still has 70,439 inverted pairs without move proofs and fails
`OrderOk`.
[Authored replay and move report](https://app.buildbuddy.io/invocation/6d74c931-dd6b-4b00-b02f-39a97300c68d)

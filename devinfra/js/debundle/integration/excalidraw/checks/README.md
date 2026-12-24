# Excalidraw CoreJS proof and artifact coverage

## Certified placement

The goal is a runnable, Lean-certified split of the pinned bundle that recovers the files and members of [Excalidraw v0.18.1](https://github.com/excalidraw/excalidraw/tree/v0.18.1/packages). Review each proposed owner against that source. Track the members still in the entry and the reason each group cannot yet move. The certificate establishes the requested CoreJS guarantee for the emitted placement; source evidence establishes whether a module is a faithful recovery.

### What a successful recovery would look like

Start with the upstream tree. Treat the [authored spec](../spec)
as a proposal. For example, upstream [heading.ts](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/element/heading.ts#L19-L40)
owns the four direction vectors and `headingForDiamond`. It gets
`radiansToDegrees` from the math package, where [angle.ts](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/math/angle.ts#L38-L40)
defines it. A reader should find those definitions and be able to follow the
import in the recovered JavaScript. An illustrative slice, relative to the
editor root:

```text
packages/
  math/angle.mjs                    radiansToDegrees
  excalidraw/element/heading.mjs    HEADING_RIGHT, …, headingForDiamond
  excalidraw/scene/ShapeCache.mjs   class, static initialization, public alias
```

For this slice, check two things independently:

- **Did we recover the intended files?** In the [pinned inventory](https://github.com/agentydragon/ducktape/blob/97abdb945d92bc9373ad80a9bc667f3bba3fe57a/devinfra/js/debundle/excalidraw/startup_source_inventory.tsv),
  editor unit 490 defines the conversion and 1225–1236 belong to the heading
  module. Check where each declaration actually landed. Putting the conversion
  in the heading file might preserve behavior but would miss its upstream home.
  Count declarations in the right file, elsewhere, generated, and left in the
  bundle separately. A facade that re-exports a generated startup phase earns
  no credit for housing its implementation. Types and tree-shaken code need
  no reconstruction.
- **Did we preserve the bundle's behavior?** Reparse the emitted files. Check
  that the call reads the same live binding and that the direction arrays
  retain their identities. Check initialization order across the whole linked
  graph. For example, moving the `ShapeCache` class without its field writes
  could expose an uninitialized cache. A reader that can observe that change
  must cause refusal, even if every declaration has the right name and path.

Apply the [replay-free proof goal](../../../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof)
to the emitted tree. Match observable requests and prove that the
continuations agree for every permitted reply, including throws and callbacks.
If React asks for randomness, both programs must agree for any admissible
draw. A captured list of draws can exercise a browser test; it cannot justify
a move. Report the assumptions about names, callable source and the loader.

Follow the editor through a lazy font import and messages to the subsetting
worker. For example, [WorkerPool.create](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/workers.ts#L56)
compares a URL with `import.meta.url`. Rebasing the import alone can leave that
comparison reading the wrong URL. Keep such a reader at its original URL
unless the checker can establish the same observation. If a required move
fails, refuse the request before publication. Revise the spec explicitly if
the move itself was wrong. Track these exceptions alongside the recovered
files and run the browser checks on the tree the checker actually accepted.

The [v0.18.1 allocation audit](audits/allocation_v0181/README.md) records historical Rust output counts by input chunk and known original owner, with emitted bytes and historical overlap reported separately.

The [historical unchanged-artifact baseline](identity_baseline.md) compared the original
Excalidraw and library files byte for byte. The [main renderer trial](main.md)
describes the proof obligations for retained module metadata and bare imports.

## Timing

`operations_resolved_bench` runs `operations_resolved` and reports the CLI's wall time as `elapsedMs`. It is tagged `bench` and `manual`, so CI never runs it. Run it by label before and after a change to the Debundle checker, ideally on the same runner: `bbr test //devinfra/js/debundle/integration/excalidraw/checks:operations_resolved_bench`. A Tana slice needs gaffer-private's snapshot, so it cannot be a target here.

## Active spec and deferred placements

The [placement pin](operations_accepted_placements.json) lists 392 destinations
and 2,816 units across nine chunks. Run
`bbr test //devinfra/js/debundle/integration/excalidraw/checks:editor_all_outcomes_test`
to require all-outcomes equivalence for all 141 non-main destinations, with
the original main chunk and no host promises. The test checks the same pin
as publication, excluding only the 251 main placements.

In the editor, 1,525 units move to 112 destinations. The only executable
units left in the entry are 871–1126. Keep this range contiguous:
`WorkerPool.create` compares its own `import.meta.url`, and the private
dependency chain runs from `Fonts` through `ExcalidrawFontFace` and the
subset loaders to `WorkerPool`. Moving a consumer alone would add an export
to the entry. The font descriptors initialize between the worker probe and
the Fonts class; extracting them alone moved them ahead of the probe.
The two measurement helpers after the class can move to `fonts/Fonts.ts`.

The graph uses ordering imports as well as binding imports. In particular,
the generated PNG interop runs before Pako, while the three `data/image.ts`
functions run after `data/encode.ts`. The two groups are at opposite ends of
the editor chunk.

- [Chromium](browser_smoke_test.py) draws a rectangle with the split editor and checks Undo.
- [Default publication refused](https://app.buildbuddy.io/invocation/3795bae1-d8fb-45ad-9bd1-61578951295d)
  before producing a tree. [The test](operations_resolved.mjs) permits this
  outcome and checks the reason. Run it with `--test_output=all` to see the verdict.
- Next, identify the first exchange requiring weaker evidence. Try an
  order-preserving placement for the same owners. If an exchange remains
  necessary, reproduce its proof obligation in a small, independent JavaScript
  fixture with an unsafe variation. Rerun the complete spec after fixing the
  general rule. Compare readable placement and execute the published tree.

The separate deployment build requires `all-outcomes` and normal modeled
startup for the complete [active spec](../spec). The current
full layout earns `up-to-stop`. The browser smoke uses a test-only placement
preview. Code outside the requested moves stays in the original chunks.

The [restoration backlog](../deferred_placements.md) tracks
remaining declarations from the original 61 deferred owners. The [strict placement pin](operations_accepted_placements.json) lists
every accepted owner and source unit.
Jotai and Zustand both called their store constructor `createStore`. The active
selectors use `createJotaiStore` and `createZustandStore` to give both bindings
a distinct readable name within the main chunk. The interactive and static
canvas modules likewise use canvas-specific names for their prop selectors
and comparators.

### Historical full-spec refusals

The following measurements concern earlier versions of the spec, including a
selected deployment of 46 owners and 366 units. The current selected fixture
exercises projection and selector comparison on a smaller sample.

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

### Refusal buckets before pruning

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

### Current scope of the older refusals

The active Excalidraw rule supplies `import-meta-absent-env` for the static HTML
deployment. Jotai's vanilla owner and part of Zustand's vanilla owner already
pass. The React bindings still have separate setup-time call and dependency
obligations. See the [setup-time proof work](../../../cli/plans/setup_time_initializers.md)
and the [current placement trials](../deferred_placements.md).

Debundle can relocate literal relative `import()` calls and checks that the
reparsed output requests the same target. Font subsetting still reaches
`WorkerPool.create`, which inspects the module's own URL and compares it with
the worker URL. Its [deployment decision](../../../cli/PLAN.md#status-2026-12-06)
is independent of literal import relocation.
[Dynamic import contract](../../../cli/README.md#dynamic-imports-and-importmeta)

The first calls of the PromisePool and lodash.throttle CommonJS require
thunks stay in the editor chunk and execute their vendor bodies there.
`PromisePool` reads its alias in the constructor. `validateIndicesThrottled`
reads its alias eagerly. These two cases remain subject to the
[no-back-edge rule](../../../cli/README.md#no-back-edges).

## Icon initialization order

Two small JavaScript fixtures run Debundle and compare the original and
emitted modules in Node. The [exception test](icon_exception_order_test.mjs)
checks that a failing setup assignment takes precedence over a forwarded
getter or a child property read. Debundle refuses to advance the initializer
alone, and a reordered control demonstrates the change in exception.

The [same-site test](icon_same_site_initializer_test.mjs) moves a factory and
leaves its call in the entry. A cyclic reader sees `undefined` before the
private `var` is initialized and the same object afterwards. Constructing the
object eagerly in the dependency misses an option installed during setup and
changes which exception escapes.

## Browser smoke

Serve the test-only `operations_placement_preview` over the original app routes. Chromium
must fetch a split module, render the toolbar, and draw and undo both a rectangle and
an ellipse without console, page or network errors. The original-editor target runs the same interaction.
Use small standalone inputs for browser module semantics such as bare imports.

`operations_equivalence_test` requests `--equivalence-only` with all chunks present.
It compares the emitted placements with the pinned owners and units. The
141-module editor split needs no assumptions. The full 392-module split needs
`ecmascript` and `import-meta-absent-env`, and must fail without them and
publish nothing. None of these checks runs a reference startup. The Chromium
test serves the full split.

Both assumptions are facts about the page that the bundle cannot decide:

- `import-meta-absent-env`: a host sets `import.meta` for each file. Jotai and
  Zustand read `import.meta.env`, and those reads move to other files.
- `ecmascript`: the split reorders uses of built-ins. `hx = new Map` runs ahead
  of `Hi = Math.min`, `L4 = new Set(…)` and several `Object.assign` calls. If an
  earlier script replaced `Map` with a constructor that patches `Math.min`,
  `Hi` would differ. Only a layout that keeps these in source order could do
  without the assumption.

`operations_publication_test` exercises the deployment gate separately. It runs
the full spec with the [Window deployment](../spec/deployment.json)
and checks either certified output or refusal without a tree. Read the
[verdict](operations_resolved.mjs) even when the test passes. The
[uncached run](https://app.buildbuddy.io/invocation/d920d4ba-4d71-42b6-a48b-483080aaa5ec)
and [recheck at 2295f783](https://app.buildbuddy.io/invocation/14bdcafd-a202-4429-abf3-fad38a1c737f)
refused: reference startup stopped at schedule position 478 on
`unsupported host in top in window`. The layout also proved only
`up-to-stop`. Model the Window membership query separately from proving
the changed order at every budget. A normal reference run would still
need that stronger proof. The browser smoke supplies no startup certificate.

```sh
bbr test //devinfra/js/debundle/integration/excalidraw/checks:excalidraw_operations_split_browser_smoke
```

To inspect physical ownership without a source-map table, run
`bbr --run_remotely=true run //devinfra/js/debundle/integration/excalidraw/checks:preview_inventory -- --moves`.
It checks the preview against the original bundle and reports executable bodies by
owner, excluding re-exports. On the [geometry trial](https://app.buildbuddy.io/invocation/4ec43452-e438-4c85-a953-4e953ea3d525)
the six math modules held 37 bodies: point 12, vector 10, line 2, segment 4,
polygon 6 and ellipse 3. The [browser checks](https://app.buildbuddy.io/invocation/f3aba0c2-8bf2-4162-ad00-0f3e4d820417)
passed while strict publication still refused the layout with `up-to-stop`.

### Empty collection constructors

`certificateStartup.collectionSites` records the original source location,
constructor and schedule position of each direct zero-argument collection
declaration on both replays. At that point in the run, the host lookup must
return the intrinsic constructor and leave the host state unchanged. Lean then
executes an allocation in the declaration's own region and proves it has the
same result and state as the linked statement. The replay rejects a recognized
site for which it cannot establish that lookup. Other placement obligations,
including visibility of the initialized binding, still apply.

### Synchronous editor page

`EditorInit.page` uses a fixed Window environment and the
[Debundle startup inputs](../../../checker/Checker/Deployment/Basic.lean)
for clock readings, random draws, number formatting and sort order.
The page test runs a React-style listener through bind, apply and registration.
[Page](EditorInit/Page.lean) · [Listener test](FunctionBindTest.lean)

The [EditorInit runner](EditorInit/Runner.lean) traces small page fixtures
on the suspending machine. It drains promise jobs after the last unit
returns. A stop during the drain reports `phase: "jobs"` without a source
ordinal. A throw or model stop also reports the remaining job count.
`deployment_consumption_test` checks the completed prefix and rejects missing
or unused inputs. `editor_init_runner_certificate_test` also invokes Debundle
with a `startup` section, which requires replay of the original and candidate
and comparison of their observations. It checks the emitted module and verifies
that missing promises, unsupported observer delivery and input mismatches
prevent publication.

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

## Class creation and parent replacement

The [heritage test](../../../cli/tests/bindings/class_parent_replacement_test.mjs) defines a subclass before
or after a call that replaces its parent with zero. In the first order,
the implicit constructor and explicit `super` call forward the same object
to the original parent. In the second, defining the subclass throws a
`TypeError`. Debundle accepts a split in each order. Node checks the
input and emitted modules with throwing getters for the globals used by
a deferred method.

Moving both classes would leave a direct assignment to an imported
binding. Debundle refuses that move. Putting the assignment in a
function that moves with the parent makes the import legal, but advancing
the subclass past the call would suppress the throw. The test checks that
Debundle refuses that exchange and writes no files in either case.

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

### Replay an initial debug-ID registration

`editor_init_runner --probe-registration BASE_URL WINDOW_PROPERTY ENTRY.js`
checks the first executed source unit under a one-frame Chromium stack policy.
The deployment base ends in `/`; the named window property starts absent.
The supported initializer is an anonymous module IIFE with one constructor
site and no nested callable or other explicit call. The probe parses the
physical module for the frame's one-based UTF-16 column. It checks the actual
intrinsic receiver and the single own registry entry before continuing the
same state to the next stop. The result includes the stack key, string ID,
number of completed source units and the next stopping unit, if any.

For example, a caught exception that skips registration, a second constructor
site, or a replaced stack key fails this checkpoint. The probe is diagnostic:
its stack policy and host slot are explicit inputs. Neither its prefix nor
its registry check certifies completion of an authored split.

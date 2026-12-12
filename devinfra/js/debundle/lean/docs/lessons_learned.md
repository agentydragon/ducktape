# Lessons from the split-proof experiment

Recorded on 2026-11-21, after taking the experiment from a 12-statement example to a 9,707-unit production bundle. The contracts are in [`../README.md`](../README.md); the work that follows from these lessons is in [historical `PLAN.md`](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md). This file records what broke, what misled, and what the measurements said.

## The proved part held, and everything around it leaked

- **No wrong accept came from the proved step.** `Valid B S P` implies `Correct B P` for every bundle, and nothing we found contradicts it. Every wrong accept came from an input the checker trusts.
- **The model lacked rules that only real code showed.** Each was found by running accepted output in Node, never by reading the model:
  - an `export` statement outside the entry module, found by the split experiment ([`../experiments/README.md`](../experiments/README.md) § 7);
  - a glue export that repeats a name the entry already publishes, found by debundle's corpus (§ 11), whose first run accepted two splits that fail to load;
  - code that assigns a name in a module that only imports it, found by a probe where Node threw on an accepted split (now `AssignsHome`);
  - a pure read moving across a write, and `import.meta`, both found by the translation fuzzer.
- **So an accepted plan needs Node, not only Lean.** A test that ends with a verdict misses this class. Every fixture should end with Node running the output and comparing it with the bundle.
- **Acceptance is not one observation.** A diagnostic acceptance, an independently assembled execution, a refusal receipt, and an emitted artifact answer different questions; record each separately instead of letting the strongest-sounding one stand in for the rest.

## The footprint analysis is the weak input

The checker reads one footprint per unit: what it declares, reads, may write, and whether it touches the world. [`Effects.lean`](../EsmSplit/Effects.lean) computes them by abstract interpretation. It is about 2,150 lines, tested and not proved.

- **Every independent attack found dozens of wrong rules.** Three attempts of about half an hour each found 24 wrong accepts (patches of standard objects), then 63 (the table of standard functions), then 29 (the core language). Each looked at a different area and each batch was fixed, so the counts do not show a trend; they show that no area we looked at was clean.
- **Most units only allocate.** 7,123 of the large bundle's 9,707 top-level units are built from literals, object and array literals, function expressions and plain classes, with no call and no property read. The analysis calls none of them an effect. A rule for this one shape, proved against a model, would cover 73% of the units.
- **A footprint oracle finds what reorder tests miss.** [`footprint_oracle.mjs`](../translation/footprint_oracle.mjs) runs a program unit by unit in Node and compares what each unit changed with its footprint. It found F1 to F3 in about 10,000 units ([`generator_findings`](../translation/debug/generator_findings/README.md)). A reorder test sees a wrong footprint only if a random reorder moves the one reader that matters; for F4 the end-to-end fuzzer found nothing in the same programs (reported in ducktape#18429).
- **Every new part of the language the generator reached exposed a wrong rule.** Iterator helpers gave F1, long prototype chains F2, `Array(n)` F3. Classes and optional chaining gave F4 (`delete n?.b` writes nothing) and F5 (a stack overflow on a two-unit program) in ducktape#18429.
- **Two kinds of error, with different cures.** F2 and F5 are bugs in the engine (a depth cap, the recursion). F1 and F3 are wrong rows in the table of standard functions. A proof against a semantics removes the first kind. It removes the second only if the standard functions are defined in the semantics and not asserted in a table.
- **Fail-safe needs care at every cap.** F2 and the audit of the give-up paths found give-ups that forgot what the skipped code could reach: a depth limit that returned "unknown value" without running or flagging the accessors behind it. A cap must degrade to "runs unknown code", never to "nothing happened".

## The first slice of a model

[`CoreJS`](../EsmSplit/CoreJS/) is an executable model of a core of JavaScript, with one footprint rule proved in it ([`../experiments/README.md`](../experiments/README.md) § 14).

- **An interpreter can be tested, and the test found the one error.** Model and Node agree on every program both run. The one disagreement on the way was the last bit of `**`, which the specification leaves to the implementation; the operator is refused now.
- **The program generator barely reaches the model.** No whole generated program is in the fragment, because nearly every one calls the standard library. Cut down to the units the model accepts, about 9% of the units are left. Hand-written cases carry the object model. A few methods of strings and arrays would let whole programs through.
- **Where an object is allocated decides how hard commutation is.** With one counter, two units in the other order make the same objects at other addresses, and "the same state" needs a renaming. The model gives each unit its own region to allocate in, which JavaScript cannot observe, and the two orders end in equal states.
- **Start-up runs little code and most of the language.** Block coverage of the large bundle in a browser, taken at the end of module evaluation ([`executed_census.mjs`](../translation/executed_census.mjs)): 248 of the application chunk's 21,885 functions were entered (1.1%), and 3,125 of the vendor chunk's 30,548 (10.2%). That code still used 37 of 45 tracked language features, 60 of 65 node types, and 112 standard functions counted by name, with 3,648 regular expression literals evaluated. Not run: `throw`, `yield`, dynamic `import()`, `import.meta`. So "only start-up needs an exact model" shrinks the code, not the language.
- **The application chunk alone is much closer to the model.** There the features outside `CoreJS` ran rarely (70 spreads, 38 regular expressions, 12 destructuring patterns, 12 optional chains, 5 `for`-`of`, 3 async functions), except `class … extends`, 162 times: every class is evaluated at start-up. It called 46 standard functions by name.
- **So the standard library is the part that cannot be modelled by writing it down.** Syntax is finite and each construct is small. A hundred standard functions with a regular expression engine are not. They have to enter the model as parameters with a stated class of behaviour, which leaves the table of standard functions as an assumption that is tested and not proved.
- **Unknown code has to be an outcome of the model.** A run ends with a value, a thrown value, or "reached code the model does not define". That keeps the fragment honest: nothing outside it gets a guessed result.

## What the large bundle says

Numbers are for one production bundle of 9,707 units and its reviewed tree of 2,793 modules, under premise P3, with the analysis as it was before the fixes for F1 to F6. The last entry says what the fixes changed. The evidence is in the private repository.

- **Unknown code dominates.** 1,584 units touch the world. 1,558 of them run unknown code, and each is taken to write about 7,800 names: every import and every name that escapes anywhere in the bundle. 98.5% of the 670,997 order obligations involve one such unit.
- **A few imports cause most of it.** 35 vendor imports account for 978 of the 1,584 units. About 450 units are decorator applications.
- **Counts from different analyses do not compare.** An earlier analysis reported 337,167 obligations for the same tree. It scanned with much smaller write sets, so the lower number did not mean more was proved.
- **The tool is useful today for simple modules.** 873 of the 2,793 modules (31%) can be peeled alone with no order obligation. 812 of them hold only function declarations, which are hoisted and conflict with nothing. A script that reproduces the checker's conflict rule gave these counts; `lowersplit` agreed with it on the 13 single peels we ran.
- **Most of the tree is valid today if the modules run in bundle order.** 2,367 of the 2,793 modules (64% of the units, 58% of the source) can be kept whole with no order obligation, and `lowersplit` accepts that split. 2,131 of them are one contiguous run of the bundle: cutting a bundle into consecutive pieces and running them in the same order is valid whatever the pieces do, so these need no footprint at all. The other 236 are scattered modules that fit one slot between the units they conflict with. Five more would fit, but each separates an assignment from the declaration it assigns, which has to stay in one module.
- **The planner, not the analysis, loses that order.** `mkPlan` derives imports from the names a module mentions, and ES evaluation order follows the imports. For the partition above that inverts 311,493 conflicting pairs, or 1,130,007 with `order` given. Without an order, 886 modules peel together (18% of the units). A spec with `sequential` now keeps the order: a module that an earlier one mentions imports that earlier module first, and every module between. That nests 466 deep on this bundle and adds ordering imports to 629 of 3,049 modules. The simpler chain, where every module imports its predecessor, is as deep as there are modules, and Node fails to load a chain somewhere between 3,000 and 10,000 deep.
- **The accepted split behaves like the bundle in a browser.** The 3,049 modules were put in place of the main chunk and both versions loaded in headless Chromium with the network cut off: the same page, the same requests and the same console lines, up to stack traces, which name the new files. That checks start-up and the first render, not use of the application. The split loads 3,054 files where the original loads 6.
- **So footprints are needed to remove order, not to keep it.** With the order kept explicitly, a split is valid first, and each ordering edge can then be dropped where a footprint shows it is not needed. An obligation is a conflicting pair that the split runs in the other order, so the counts above measure how far a split's order is from the bundle's as much as how much is unknown.
- **The biggest blocker was not the analysis.** 1,318 modules (47%) failed `ExportNames`: the glue export collided with an alias in the entry's own export list. Real chunks also needed a workaround, because `lowersplit` refused import statements and could not split `const a = …, b = …` between modules (675 such statements held 5,068 declarators). Both are fixed: export names are in the model (`ExportsUnique`), and the dump splits declarator lists and keeps imports.
- **A vendor table alone changes nothing at module level.** With 40 imports assumed harmless, the obligations halve, and the count of modules that peel alone stays at 873. A unit unlocks only when every call in it is known, and the unknown-code units that remain still write every escaped name.
- **The largest lever is unproved.** Not counting names declared later as written by earlier unknown code would lift 873 to about 1,624. This is a candidate rule, and the count is optimistic: a name bound later to an object that escaped earlier must stay in, and the estimate drops it. A prototype of the sound version did not finish on the bundle in 15 minutes.
- **Library code is out of reach.** On the 20,032-unit vendor chunk `lower` aborts with a stack overflow. In the first 3,000 units, one store to `window.Promise` makes every unit that is not a function declaration touch the world.

- **Fixing six wrong rules cost little on the large bundle.** With the fixes for F1 to F6, 1,653 units touch the world (1,584 before) and 1,634 of them run unknown code (1,558). 9,633 of the 9,709 footprints are the same, and no unit stopped being an effect. The new effects are operations on a value the world made: `const a = imported.name` is unknown code now, since the import may be a `Proxy` or have a getter. At module level almost nothing moved: 886 modules still peel together, and 2,366 fit whole in bundle order (2,367), which `lowersplit` accepts. The obligation counts above were not measured again. Counting a `throw` that the analysis reaches as unknown code then changed one unit of the 9,709: the guard `if (!root) throw …` behind the lookup of the application's root element.
- **Measure a rejected sound rule again after other fixes.** Dropping premise P3 cost 30% more units that touch the world before the fixes for F1 to F6, and 6% after: 1,751 against 1,654, with the same 886 modules peeling together and 2,364 instead of 2,366 kept whole in bundle order. The fixes had already made most of the units P3 covered unknown code.

## What the inputs require

- **Nearly the whole language.** The inputs use classes with private members and static blocks, generators, async generators, `for await`, `using` and tagged templates ([`../SUPPORT.md`](../SUPPORT.md)).
- **Nearly the whole standard library.** The names of all but 37 of the 378 members of Node 22's standard objects occur in the inputs, with 226 web platform globals and 42 host modules ([`../HOST_FEATURES.md`](../HOST_FEATURES.md)).
- **Patches of standard objects are real.** The inputs assign `Object.prototype.toString`, `Function.prototype.toString`, `Array.prototype.reduce` and four more by name. Premise P1 cannot be "nobody patches"; it has to be "the analysis sees the patches".
- **So no small fragment covers the inputs.** A model of JavaScript can be precise only on a core. Everything else has to count as unknown code under one stated assumption.

## How we worked

- **Measure before building.** The probe of what peels today cost one agent run and reordered the work: two plain engineering fixes came out ahead of every precision rule.
- **Re-run the evidence at the merged commit.** Numbers moved between a pilot binary and the merged one (1,557 against 1,558 units), and a count quoted from a pilot went stale in a merged description.
- **Label an estimate as an estimate, and keep it out of the docs until it is checked.** Twice a sentence claimed more than was shown ("cannot have escaped") and had to be corrected.
- **An independent attempt is cheap and worth repeating** after every change to the interpreter: about half an hour of an agent's time found dozens of wrong accepts each round.
- **Private inputs, public results.** Reports that reach this repository print only names that are public already and count the rest; fixtures use neutral names.

## Replaying one recorded run is not a proof

Deleted 2026-12-11 (last present at `e3e3fdff`): the reference run (`Operations/Reference.lean`), the deployment startup certificate and trace (`Operations/GraphTrace.lean`), the Window deployment description with its tape of recorded `Math.random` draws, clock values and sort orders (`Operations/Deployment.lean`), `CollectionKind.replayStep`, and the Excalidraw startup runner with its page world and tests (`integration/excalidraw/EditorInit/` except the number and text differential tests).

What it did: run the original and the split in CoreJS inside one concrete world built from values recorded in a browser, and accept when both runs finished with the same observations.

Why it went the wrong way:

- **It asked for facts no equivalence argument should need.** To run at all, the model had to be told the exact random draws, the clock, the device pixel ratio, which `window` properties exist, the engine's sort order. A programmer comparing two arrangements of the same statements does not need any of these: whatever the host answers, both arrangements get the same answer. A proof that needs the answers is proving something about one page load.
- **It hid model gaps.** Where the model stopped, both runs stopped, and "both stopped at the same place" was reported as agreement. The owner rejected that outcome for every user-level verdict.
- **It grew the model in the wrong place.** Every stop was fixed by teaching one concrete world another host detail (DOM nodes, React root markers, message channels), not by making the proof independent of the host.

What replaced it: a move is accepted only on a statement about every world ([SPEC](../SPEC.md)). The pivot check already proves reorderings for every world; the open work is that the evaluator must never stop for a reason of its own ([operations plan](../operations/PLAN.md#model-stops)).

Still present and tied to the same idea: the sort operations that replay an observed order (`Prim.replayArraySort`, `sortNumericTuples`, `sortDistinctStringRecords`) and the `entropy`, `clock` and `sortPlan` services of `ECMAScriptStartup`. They sit inside CoreJS with frame lemmas; see the [design review](../plans/design_review.md).

Lost with the runner: the only test that ran the whole Excalidraw startup through CoreJS and compared it with Chromium. That was evidence about model fidelity, separate from certification. If wanted again, build it as a differential test that feeds recorded inputs to a test world, never as an input to a verdict. The Chromium comparison of original against published files stays (`browser_smoke_test.py`).

## Research proofs that nothing ships rot into a tax

Deleted 2026-12-11 (last present at `a1b41959`): `x/corejs_research/` (72 modules, about 12.5k lines), nine tests that existed only to exercise it, and `docs/joint_static.md`. `UndefinedCall.lean` moved to `EsmSplit/CoreJS/` because `bounds_cache_write_test` uses it.

No shipped binary imported any of it, yet it compiled against the evaluator's internals, so each model change had to repair it (the `Abort.declined` change touched three of its files). Much of it also belonged to designs since abandoned: probe replay (`ProbeReplay`, 1,950 lines), terminal plans, static provider boundaries, wrapper moves.

Recover from git if one of these is wanted again, and restate it against the model of that day:

| Theme                                              | Modules                                                                                                                                                           |
| -------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Async turns and `await` on primitives              | `Turn`, `CallTurn`, `ProgramTurn`, `TurnUnits`, `TurnPublication`, `PropertyTurn`, `PrimitiveAwait*`, `TwoJobAwait`, `LinkedAsyncMethod`, `LinkedPrimitiveAwait*` |
| Same call from two call sites, callee unknown      | `OpaqueCaller`                                                                                                                                                    |
| Worked examples of the frame and footprint lemmas  | `ReachabilityExamples`, `CellFootprintExamples`, `DataProjection`, `Uint8Examples`                                                                                |
| Stack-trace readers across a rename or move        | `RelocatedStackRegistry`, `StackRead*`, `SharedStackString`                                                                                                       |
| Metadata cells, wrapper modules, provider boundary | `Metadata*`, `Wrapper*`, `StaticProvider*`, `SharedProviderBoundary`                                                                                              |
| Terminal plans and entry tables                    | `Terminal*`, `Indexed*`, `EntryExportCells`                                                                                                                       |

Rule going forward: a proof enters the tree with the checker rule or fixture that uses it. An experiment that no plan item names is deleted when its branch closes.

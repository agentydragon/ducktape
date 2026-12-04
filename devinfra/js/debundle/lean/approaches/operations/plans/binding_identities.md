# Binding identities and renames: sizing and landing order

Design (owner-picked): bindings carry identities. A presentation `d` maps them to display names and is consulted only where JavaScript exposes a spelling. A rename changes only `d`. Statements:
[`PresentationDesign.lean`](../../../EsmSplit/Approaches/Operations/PresentationDesign.lean)
(abstract evaluator, compiles, no `sorry`: `rules_lean` builds with `--error=hasSorry`, so landing-step obligations are structure fields).

Paths below are relative to `devinfra/js/debundle/lean/`. Line numbers are at `bab468d6aa`.

## Findings that shape the plan

- **The invariant must be uniform in `d`.** "Equivalent to the baseline under the current `d`" does not survive a rename: equivalence under `d` says nothing about `d'`. `ProvenPresented.uniform : ∀ d, PreservesIn d baseline program` survives both operations. A move must therefore deliver a `∀ d` certificate (`MoveCertificate`).
- **The heap must hold `DisplayName`s, not rendered strings.** Today `makeFunc` and class creation write `("name", .str …)` at allocation (`CoreJS/Eval.lean:93-104`, `:673-697`, `:389-416`, `:118-145`; opaque hoists `:1514-1528`; `.closures` names `CoreJS/Syntax.lean:211`, `CoreJS/Eval.lean:220-229`). If `d` were rendered there, linking would depend on `d`, and the probe-world transport (`CoreJS/LinkWorld.lean:11`) plus every linked-state equality check (`StateMatch.probe`, `Approaches/Operations/Hoisted.lean`) would be checked under one `d` only. Equality under one `d` does not give equality under all `d`: two identities can share a spelling. Store the display name symbolically and render it at read time (`getFromWith`, `CoreJS/Value.lean:1100-1110`; descriptor redefinition `:1000-1025`). Then linking and linked states are presentation-free, and `d` reaches a run only through a program's read of `.name`.
- **Where `d` lives (open question).** Option W: a `World` field. `M W` is unchanged, and every existing `∀ w` proof already covers every `d`, so `LegacyBridge.lift` is a restatement. Cost: the "world" then mixes host and program text, and `ProbeReplay` (`CoreJS/ProbeReplay.lean`) must treat a display read as world-dependent. Option P: an explicit evaluator parameter. This is cleaner, but it adds an argument at 1,353 `evalExpr`/`execStmt`/`runProgram`/`runUnits` mentions in 113 files and requires re-elaborating every move proof with `d` as a variable.
- **Error text is already unobservable in the model.** An inspected engine error ends `unknown` (`CoreJS/Value.lean:1302`, `:814`, `:1348`). Names only reach outcomes inside the thrown `Val.error kind msg` (`CoreJS/Value.lean:53`), which `ThrowEquivalent` compares literally. Carry a structured `EngineMessage` (`notDefined x`, `uninitialized x`) instead of text. Sites: `CoreJS/Value.lean:373-399` and copies in `CoreJS/ClassOrigin.lean:172` and `CoreJS/Frame.lean:791`. Proofs quote the text in `CoreJS/CellFootprint.lean:316-360`, `CoreJS/TwoConstBoundary.lean:128-142`, `CoreJS/ExactLiteralMove.lean:546` and `CoreJS/ReachabilityExamples.lean:180`.
- **A rename does not need opaque `x#17` identities.** The original spelling of a binder is a valid identity: the input's scoping is correct by construction, and moves never merge two scopes. The work is all on the output side, where the reparse must map each output binder back to its original identity by (original unit, binder index in the unit). Opaque identities are required for **module merge** (two modules' `a` in one scope), not for rename.
- **Capture and shadowing become printer-side concerns.** With identities the model cannot capture. A printed capture makes the output resolve differently, the reparse maps a reference to the wrong identity, and the output check refuses. `Printable` and `RenameAdmissible` in the Lean file state the early check, which exists only for a better refusal message.
- **Public export names are outside the presentation.** `Module.exports` pairs a public `String` with a local binding (`CoreJS/Syntax.lean:409`). The printer writes `export { newName as publicName }`. Generated inter-module names are identities rendered through `d`, so they must be distinct per module (`RenameAdmissible.distinctExports`). `PropDef.spread … (excluded : List Name)` (`CoreJS/Syntax.lean:290`) holds property keys. They must stay strings when `Name` becomes an identity (step 4).
- **`toString` is a printer constraint today.** The printer copies callable source text verbatim (`translation/print.mjs:46-70`), and the reparse compares it (`translation/module_io.mjs:75-115`). A rename must rewrite identifiers inside that copied text, so the copy no longer equals the input's `Function.prototype.toString`. That is correct under the design (a future `Presentation` field), but `module_io`'s comparison has to expect the rewritten text.

## Landing order

1. **Presentation-free heap, structured messages; identities = spellings, `d` = spelling.** No behavior change.
   - `Func`/`cls`/`derived` name field becomes `DisplayName` (`CoreJS/Syntax.lean:223-320`). The binder is `.binding x`; methods and accessors get `.fixed` (`makeClassMethod`, `CoreJS/Eval.lean:109-116`).
   - The frontend records which names are binding-derived (`CoreJS/FromESTree.lean:299` `isAnonymousDefinition`, `:1017-1021` `targetName`).
   - A `Property` variant (or `Val`-level form) stores a `DisplayName`, rendered at read time.
   - `Val.error` carries an `EngineMessage`.
   - Place `d` (Option W or P).
   - Proof replicas of `makeFunc` must be re-proved: `CoreJS/ProbeReplay.lean:668,708`, `CoreJS/ObjectFrame.lean:331`, `CoreJS/WrapperMove.lean:250`, `CoreJS/TwoJobAwait.lean:69`, and the `wi_*` lemmas in `CoreJS/LinkWorld.lean`.
2. **Printer and output check under `d`.**
   - `translation/scope_metadata.mjs` emits a per-unit binder index and identifier spans. It already emits module-wide `b` (`EsmSplit/ESTree/Syntax.lean:46-53`).
   - `EsmSplit/ESTreeEmit.lean:50,117,129` prints glue names through `d`.
   - `translation/print.mjs:46-70` rewrites identifiers inside callable text, as it already does for `import()` specifiers.
   - `translation/module_io.mjs:75-115` compares against the rewritten text.
   - The output decode (`CoreJS/ConstructedOutput.lean:24-61`, via `LinkedInput`/`FromESTree`) maps output binders to original identities and reads back `d`.
3. **Rename operation (first working rename).**
   - The request parser accepts both entry kinds (`Approaches/Operations/Main.lean:14-29`).
   - `ProvenCoreJS` gains `current : Presentation` and a uniform `preserves` (`Approaches/Operations/Move.lean:42-52`, `applyChecked` `:302`).
   - The graph route carries `d` beside `parts` and keeps comparing against `installed` (`Approaches/Operations/Graph.lean:276-287`). This is `applyGraphStep`.
   - Add the `RenameAdmissible` checks, a fixture and Node consumer, and a README section. The PLAN item loses its binding-rename part.
   - Function and class renames work here: `.name` follows `d`, as JavaScript does.
4. **Opaque identities (`x#17`)**, only for module merge or for any future operation that joins scopes.
   - `abbrev Name` (`CoreJS/Syntax.lean:27`) becomes `Ident`. Property-key and label uses split off.
   - The lowering's scope stack (`CoreJS/FromESTree.lean`, 2,214 lines), imports and exports (`CoreJS/LinkedInput.lean`, `CoreJS/StandIn.lean`, `CoreJS/EntryExports.lean`), the JSON decoder (`CoreJS/Decode.lean:460`), and the planner footprints (`EsmSplit/Lower.lean`, `EsmSplit/Bundle.lean`, `EsmSplit/Effects/`) all change.

## Size

Counts over `EsmSplit/**/*.lean` (246 files, 65,957 lines, 1,866 theorems). They are upper bounds from `grep`: most hits are mechanical.

| Step | Files touched (upper bound)                                                                                             | Theorems in those files | Real proof work                                                | Changed lines (estimate) | Agent time (estimate)                      |
| ---- | ----------------------------------------------------------------------------------------------------------------------- | ----------------------- | -------------------------------------------------------------- | ------------------------ | ------------------------------------------ |
| 1    | 95 Lean (38k lines). 33 files match on `Property.data`, 12 on `.error`, 11 quote error text, 23 use the function makers | 1,146                   | ~15 files (replicas above, `LinkWorld`, `Fuel`, `ProbeReplay`) | 1.5–2.5k                 | 1–2 weeks, Option W. Option P adds ~1 week |
| 2    | ~8 (3 `.mjs`, `ESTreeEmit`, `ConstructedOutput`, `LinkedInput`, `FromESTree`, `ESTree/Decode`)                          | few                     | none (decision procedures)                                     | 0.6–1.2k                 | ~1 week                                    |
| 3    | ~6 (`Main`, `Move`, `Graph`, BUILD, fixture, docs)                                                                      | few                     | composition only, as in `PresentationDesign.lean`              | 0.5–0.9k                 | 3–5 days                                   |
| 4    | 134 Lean (44k lines) mention `Name` or string-named syntax; 881 `Name` hits in 127 files                                | 1,429                   | lowering + every example quoting names                         | 3–5k                     | 3–6 weeks                                  |

The first working rename comes after steps 1–3 (~3–4 weeks of agent time). Step 4 is not on the rename path.

## Risks

- **Option W blurs the World contract.** Every "for every world" statement silently gains "for every spelling". That is the intended strength, but `World.probe`-based fuel and replay checks must not read `.name` (`ProbeReplay`'s world-independence).
- **The `Property` constructor change is wide.** An exhaustive-match change across ~40 files, so conflicts are likely with concurrent CoreJS work. Land it as one mechanical PR.
- **Identifier rewriting inside copied callable text needs exact identifier spans.** The Lean-side AST lacks them today, and a span bug publishes wrong text. The reparse check catches it, as a refusal rather than unsoundness.
- **Opaque units' text changes under rename, while the world's code identity (`code`, `part`) does not.** The delegation premise (README § opaque units) must say that the world stands for the renamed text too. The model passes cells by position (`Request.readVar i`, `CoreJS/Value.lean`), so it is name-free.
- **Stand-ins are copied byte for byte.** A rename of a binding that a stand-in imports must refuse, or the stand-in must be lowered (`--lower-all`).
- **Direct `eval` stays refused.** It is already refused (`Lower`/`FromESTree`). `with` cannot occur in modules.

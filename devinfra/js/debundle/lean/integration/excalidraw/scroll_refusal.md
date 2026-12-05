# First refusal in the pinned scroll placement

Baseline: Ducktape commit `c0ef3be4f3bcf4725777e1f260f146ec54926bc8`,
`//devinfra/js/debundle/lean/lean:lowersplit`, and
`chunk-PN7KOLDJ.js` at SHA-256
`fa1cfc7930fe3c0e2b4d95e6cb14ebde21068014cd92db303622509d9a0d455c`.

The [historical unchanged replay](https://app.buildbuddy.io/invocation/b8da5e60-fbfd-4914-a4b3-e55365d94171)
runs the ordinary CLI with a deployment manifest and `--require normal-completion`
on the original file beside its pinned providers. The pair moves `#1337` and
`#1338` into `packages/excalidraw/scene/scroll.mjs`; the single move leaves `#1338`
in the entry. Both exited 1 with `no_constructed_rule`, null guarantee and scope,
and no output directory. The replay writes `scroll-spec.json` and `result.json`
as test artifacts. Separate `--diagnostic --plan` invocations report 518 and 259
`OrderOk` conflicts, respectively, starting with `[5,1337]`. Those artifacts
measure structural inversions; the ordinary CLI does not report an order error.

The current replay supplies a plan with each authored placement and checks
`certificate_rejected` and the absence of published output. Its independent
`split_diagnostic` sidecars check the structural inversions. In the
authenticated source classification, the first editor error is
`statement 41: unsupported global Uint8Array`. Unit `#41` eagerly evaluates
`new Uint8Array([...])`. A separate lowering census first refuses an
`ImportExpression` in unit `#354`.

## Reproduce the reduced cases

```sh
bbr test //devinfra/js/debundle/lean/integration/excalidraw:scroll_slice --test_output=all
```

The test projects the original AST through module-scoped definitions, reads
(including deferred captures), and top-level binding writes, keeping source
order, the projected public export row, and the original owners from the
scroll request. It copies retained static providers transitively, without
editing their bytes. This is a lexical and static import closure for a refusal
reproduction, not a claim of semantic slicing of the editor.

| Projection              | Source ordinals / count      | Decoder stage and first error                                                     |
| ----------------------- | ---------------------------- | --------------------------------------------------------------------------------- |
| Single crossing and #41 | 4, 5, 41, 1337, 1786         | Lowering: slice #2 (original #41), unsupported global `Uint8Array`                |
| Pair crossing and #41   | 340, including 1337 and 1338 | Lowering: slice #6 (original #41), unsupported global `Uint8Array`                |
| Single crossing alone   | 4, 5, 1337, 1786             | Indexed source admission: `checked construction requires an import-free original` |

The test archives the projected sources, retained providers, ordinal maps,
decoder results, and the single-crossing diagnostic plan. Its empty-profile
census also records eager `Array` at `#46` and `navigator.platform` at `#376`.

## Candidate operations and counterexamples

1. **Link a named provider binding in the indexed constructor.** The four-unit
   crossing has an exact provider alias (`Ve` to export `b`), a wrapper
   initializer, the independent arrow, and an entry export row. First separate
   named import resolution and source-unit coverage from execution. For a
   candidate move rule, prove the provider cell and callback captures still
   resolve to the same cells, and prove wrapper creation defers the callback.
   The test's separate Node control uses the actual provider with a synthetic
   capturing callback. Both orders call it zero times on creation and once on
   load; repeated loads return the same object. Adding an eager load at the
   initializer makes the first load cache `undefined` before the crossed write,
   but cache the arrow itself after it. Both orders complete; the returned
   field's identity differs. Neither a syntactically bare imported call nor the
   shape of its result is sufficient to prove commutation. The existing
   [CoreJS wrapper theorem](../../x/corejs_research/CoreJSResearch/WrapperLinked.lean)
   covers a modeled wrapper, not this provider and placement.
2. **Specify typed-array allocation over a verified constructor value.** The
   first original lowering failure names the ambient `Uint8Array` lookup.
   Separately from how that binding is obtained, a scoped allocation rule
   should preserve fresh object identity, contents, and the initialized
   binding. Equal bytes cannot justify aliasing two arrays: writing one would
   then change reads through the other. Accepting a callee by spelling would
   also accept a replacement constructor that observes or changes the crossed
   binding. This diagnostic adds no host premise or proof rule.

## Exact wrapper boundary

`scroll_slice` writes `wrapper-boundary.json` from the same pinned editor
and provider bytes. The editor's `#5` resolves `Ve` through the named import
at `#4` to export `b` of `./chunk-BLPUKQJE.js`. That export resolves to
local `n` at provider ordinal `#7` (counting each declarator separately).
The scope analysis finds one definition and no subsequent source writes to
`n`. The callback at `#5` captures no enclosing lexical binding. The factory
captures none either, but the returned arrow closes over the factory's two
parameter cells:

```js
var n = (a, b) => () => (b || a((b = { exports: {} }).exports, b), b.exports);
```

The call at `#5` creates the callback and loader and initializes the loader's
private parameter cells; it does not evaluate the loader body. The runtime
control on the exact export supplies a synthetic callback that writes to
`exports`, reenters the loader and throws. Reentry sees the same partially
populated object, and the next call returns that object without rerunning the
callback. This rules out modeling a load as a fresh invocation, caching only
on success, or hiding the callback's effects.

The selected crossing is `[#5, #1337]`: `#5` stays in
`chunk-PN7KOLDJ.js`; `#1337` moves to
`packages/excalidraw/scene/scroll.mjs`; provider `#7` stays in
`chunk-BLPUKQJE.js`. The single and pair editor placements still have 259 and
518 structural conflicts. This audit discharges zero placement conflicts and
publishes no split, so there is no staged split to recheck.

The exact provider fails authenticated classification at `#0` (`Object.create`),
before it reaches `#7`. A proof for the four-unit crossing still needs a
linked prefix that preserves the provider's effects and abrupt outcomes in
both schedules, then establishes that `Ve` resolves to the initialized
factory cell when `#5` runs. Knowing the definition site alone does not
establish that state: even an `Object.create` getter could throw before
`#7`. With that prefix accounted for, the allocation swap must preserve the
original allocation identities and captured cells, prove equality at equal
fuel, and carry the same loader body and cache cells into the arbitrary
continuation. `WrapperLinked.normal_iff` supplies the successful-run
commutation for the modeled shape, but does not establish this provider
prefix, all outcomes, or correspondence to the actual staged files. The
provider cannot be dropped or assumed to evaluate under pristine globals.

### Loader invocation after a shared prefix

[WrapperLoader](../../x/corejs_research/CoreJSResearch/WrapperLoader.lean) proves how the
original loader runs from a state that already contains the checked closure.
The pinned source test uses the existing linked lowerer and compares the
entire lowered provider unit at `#7`, including the loader body, to the
statement used by the proof. This comparison of a single unit does not
execute the omitted provider prefix.

On a cache miss the evaluator allocates the module and exports objects in
their original order. The proof identifies two distinct fresh addresses
and shows the cache holds the module address before callback dispatch.
The first exports read is from an own data property and does not assume
anything about inherited properties. A call after that write skips the
callback and reads the current exports property. The proof keeps the actual
callback dispatch and the final property read at their original fuel
budgets, so a callback can reenter, replace exports, or throw. A callback
throw or model refusal propagates with its state; the final read only runs
after a normal callback result.

The suffix proof compares the full result at equal fuel when both schedules
arrive at the same checked state with the loader binding resolving to the
same cell. It does not show that the editor placements reach that state.
The nearest crossing is still editor `[#5, #1337]`, where the wrapper stays
in the editor and the arrow moves to the scroll owner. It is also crossed
by the full three-member scroll placement (`#1336`–`#1338`). That placement
needs additional ordering proofs, including the unchanged provider prefix
and its ambient reads. No split is certified by the invocation theorem.

### Equal-fuel allocation swap

The linked lowerer now checks the two original editor units independently:
`#5` is a var initialization of `po` by a bare call to `Ve` with one
anonymous arrow argument; `#1337` is a var initialization of `Jb` with
an anonymous arrow. Substituting a different factory alias in the check
fails with `unlinked imported name Ve`. The provider check above still
compares the whole `#7` factory statement to the one in the proof.

From a common prefix, `WrapperLoader.swap_after_prefix` preserves the
complete result of swapping those two shapes. It requires the actual
factory closure in the imported cell, two initialized mutable destination
cells in distinct statement regions, and the same capture environments
on the two routes. Below six units of CoreJS fuel, allocating the
factory result runs out of fuel. At or above that threshold the existing
locality proof gives the same heap and cells after both declarations.
The two computations carry the same addresses even though the order of
allocation differs. Prefix throws and refusals propagate unchanged;
any later dispatch, including a call to the new loader, runs from the
same resulting state.

The unchanged editor still refuses at `#41` (`Uint8Array`) during
authenticated lowering and the fixed provider still refuses at `#0`
(`Object.create`). The swap discharges one adjacent crossing once a
constructor checks its prefix and captures; it certifies no full
placement. The reduced crossing remains report-only, and no staged
output was written.

The published non-minified semver 7.8.6 bundle has a related allocation
at `#9` (`require_constants`), with an object argument and an ordinary
named function result. Its factory at `#6` reads no ambient value on
allocation, but the returned loader reads the live `__getOwnPropNames`
cell (`#3`) before a first call. If the callback throws, semver resets
the cache to zero and rethrows. The Excalidraw loader retains the partial
exports on that path. An invocation rule for semver therefore needs to
preserve the helper-cell read, indirect callback call and cache reset;
a cache-retention rule would give the wrong retry behavior. The first
top-level load is `#56` (`__toESM(require_semver2(), 1)`).

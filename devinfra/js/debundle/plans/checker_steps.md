# Checker steps not built yet

The [algorithm](../cli/ALGORITHM.md) refuses to move anything past a statement it cannot follow. Tana needs no such move. This
file describes how to lift the limit if a split we need runs into it. Each step keeps `all_outcomes`. A move past a call
that can really throw changes what startup does, so it stays refused. Bring such a case to the owner instead of weakening
the guarantee.

Try a layout in source order first. In trials on large production bundles, source-order splits were refused because of
statements tied to their file by `import.meta`, syntax the reader does not support, and modules that assign each other's
variables. No refusal called for a contract. A layout in another order does: a 392-module split of Excalidraw needed step 1 for
`Symbol.for` in React's setup, while all 479 placements in source order passed with two host promises.

## Intended workflow

1. Split with no assumptions, not even about JavaScript built-ins.
2. A refusal names the statement that moved, the one it cannot pass, and how the programs could differ.
3. The refusal offers the contract that would settle it.
4. The user accepts the contract or drops the move.

Steps 1 and 2 work. Example of a contract: `document` starts out as an object, its `all` property is truthy, and reading
it neither throws nor runs code of ours.

## Step 1: contracts for outside calls

The comparison steps through a call that has a contract. Both orders must call the same externals in the same order with
equal arguments, so their event traces are equal. A contract states:

- that the call returns, and what: a fixed value, or an unknown one that both orders share;
- whether it reads the content of an object it gets, which must then be equal at the call;
- whether it keeps the object, which then escapes;
- whether it calls back into the program, now or later;
- which earlier answers stay valid after it. Today every promise lapses at the first unknown statement.

`HostPromise` is a fixed set of contracts for reads. This step replaces it with an open set that also covers calls. Start
with `Symbol.for`, then `Object.prototype` without a given key. `Obstacle.unknown` already holds the reason for a stop.
Turn it into the contract to offer.

## Step 2: follow bundled code to its end

The interpreter gives up on some code that makes no outside call. Examples are classes that extend `Error` and bundler
wrappers around whole modules (`__commonJS`, `__toESM`). Every call that it follows lets other statements pass, with no
new assumption. It must prove that the call returns and does not throw, and give its reads and writes.

### Remaining gaps in the interpreter

Before adding a rule, trace the operation that stopped the comparison. A missing property rule and a
receiver lost after an unknown call need different fixes. Check whether the move changes observable
behavior first. The [adjacent import trials](../integration/library_splits/refusals.mjs) illustrate why:

- **Acorn.** Swapping assignments to `Parser.prototype` changed the order of its own keys in
  [five cases](https://app.buildbuddy.io/invocation/a8bf6744-8bac-469b-9a9a-0080a0e25050).
  Preserve insertion order even when both runs assign the same methods.
- **Zod.** A read of `Error.captureStackTrace` and an `in` check agreed on the sampled Node host.
  A [getter that deletes itself](../cli/tests/selectors/host_section_test.mjs) distinguishes the orders.
  To allow the swap, establish a stable descriptor for every admitted host and prove that earlier code
  preserves it.

Rerun the trials and the [independent and aliased moves](../cli/tests/scheduling/construct_crossings_test.mjs):

```bash
p=//devinfra/js/debundle
bbr test --test_output=all "$p/integration/library_splits:"{acorn,lodash,semver,zod}_refusals
bbr test "$p/cli:construct_crossings_test"
```

The [footprint interpreter](../checker/Footprint/Interpreter.lean) follows synchronous `for…of`,
array patterns and spread over native arrays, primitive strings and local iterators. It tracks the cached
`next` and the live `return` method, including cleanup writes before a throw. Custom string
methods, a custom native cursor `return`, host iterators and calls without summaries stop the search.
Nested, default and rest binding patterns can run, but assignment targets remain flat. Distinguish those
limits from [lowering](../corejs/Lowering/FromESTree.lean): top-level `while` and `for…of` lower
to CoreJS and have [execution tests](../model/corejs_ast_lowering_test.mjs).

Extend [step derivation](../cli/ALGORITHM.md#following-a-machine-step) to more effectful operations.
For example, derive the store and result of a compound assignment together. The
[existing preservation proofs](../corejs/Preserve/Keeps.lean) establish visibility and preservation;
a footprint would also need reads, edits and a result on every agreeing state.

## Step 3: memory that differs at a synchronization point

At a call with a contract that it returns, the orders may hold different local memory while it runs, because startup
cannot stop there. Compare local memory when it escapes, and at the end. Without a contract the whole memory must be equal,
as now.

## Step 4: crossing an unknown statement

Without a contract, a statement could pass an unknown one only if nothing can tell the orders apart when the unknown one
throws or stops. That is observational equivalence, which is weaker than `all_outcomes`. The deleted checker had it as
`up-to-stop`. It takes:

- a relation on memories that ignores objects no surviving code can reach. Built-ins, globals, queued jobs, the thrown
  value and everything handed to the host survive;
- a proof that the unknown statement cannot reach what differs. `Visible.lean` has the reachability part;
- worlds that really call back. An unknown function may call any closure it was given, also after startup.

The owner does not want this as a second level beside `all_outcomes`. Contracts come first.

## Patches to built-ins

Goal (owner, 2026-12-25): a host promise says how the program **starts**. For example, `Math` is `%Math%`, and
`%Math%.PI` has the properties that the specification gives it. The bundle may then patch a built-in in any way that the
specification allows:

```js
const before = [1].toString();
Array.prototype.toString = function () {
  throw "foo";
};
const pi = Math.PI;
```

After the patch, only `Array.prototype.toString` has changed. `Math.PI` is still known, and `before` used the standard
method. A legal write is compatible with the starting promise. It changes what a fresh lookup observes. For example,
after `const saved = Array; Array = 12345;`, `saved` still holds the intrinsic constructor and `Array` reads as `12345`.

The [standalone profile](../corejs/HostContract/Profile.lean) already models writable global bindings for `Array`,
`String`, `Math` and selected typed arrays. The [global binding tests](../model/writable_global_test.mjs) check a saved
constructor and a fresh read even when the code that replaced the binding threw.

On the promise path, [admission](../corejs/HostContract/Admission.lean) checks reads at entry.
[`Known`](../checker/Footprint/Known.lean) uses them only while the host state is provably the initial one.
The [reference realm](../corejs/HostContract/Premises.lean) stores writes to writable own data properties
separately from the host's private state. The ECMAScript table supplies the descriptors. Aliases of the receiver
share updates. This includes a write by a callback that subsequently throws.
The [CLI regressions](../cli/tests/runtime/math_member_test.mjs) check a saved constructor, a replacement method,
fresh reads and refusal to hoist a read before the write.

Remaining precision limits:

- A host write still ends the checker's use of entry answers. It can prove independent local moves later, but
  recovering an unrelated host fact after the write would require a proof for the current host state.
- Unmodeled descriptor changes and writes through unknown receivers may stop the reference run. Opaque calls
  do not authorize reuse of entry facts.

## Later calls

[`GraphState.Published.client`](../checker/Graph/Client.lean) transfers every successful startup
in an admitted world, at the same display, to the reinstalled program and back. `Certified.runs`
gives exactly the same state after draining startup jobs. The additional fact needed is name
lookup: `EntryExports.resolve` checks unique public names, so `SameExports` gives the same cell
for every name even when the entry reorders exports. Different names may share a cell.
`clientsAfterStartup` uses certified publication's normal run to exhibit one common state.

The client is a finite list of actions. It can read public bindings, retain references, pass
numbers and previous results to bare calls, catch throws, enqueue a live read and drain jobs at
explicit checkpoints. Equal machine results include identical memory, pending jobs and abrupt
outcomes. This says neither that calls always succeed nor that arbitrary browser callbacks or
direct imports of private files are covered.

The [saved closure test](../cli/tests/corpus/corpus_saved_closure_test.mjs) compares alias writes,
throws and queued reads in fresh Node processes. Its second client checks that a queued callback
sees a replacement through a live export while a saved reference still names the original function.
The [live alias test](../cli/examples/plain_trust/live_alias_test.mjs)
checks that two initially equal exports still change independently. The
[Lean control](../checker/Graph/ClientTest.lean) checks that after `replace(3)`, the saved
function returns 10 and the queued read's function returns 13 on input 10. Retargeting
`transform` to `original` would yield 10 twice and is rejected.

## Open decision

Should the guarantee become observational equivalence? `all_outcomes` compares unreachable objects too, so it refuses to move
a temporary object across an unknown call that might throw:

```js
({});
const started = startApp();
```

`({});` cannot move below the call. If `startApp` throws, one program has allocated the object and the other has not, and
the refusal says `why: "memory"`. A call of a local helper, such as `id(1);`, is refused for the same reason, because it
allocates cells for its parameters.

This matters less than it seems. A statement worth moving usually sets a binding, as `const n = 1` does. That one cannot
cross the call under either guarantee, because surviving code can see whether `n` was set. No spec in use is known to need
the change, and [step 4](#step-4-crossing-an-unknown-statement) lists what it would take.

## Adding a step

- Prove each new fact where it is used. Host assumptions are explicit contracts and appear in the verdict.
- Test an accepted pair, a near miss that must be refused, and the explanation.
- Rerun the recorded library splits and Tana. A step must not lose an accepted layout or its speed.

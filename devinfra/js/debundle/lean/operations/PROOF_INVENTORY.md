# Shared proof inventory

Source review, 2026-12-16. See the [migration plan](PLAN.md#one-machine-and-one-schedule).
These notes identify duplicated derivations and boundaries of current rules.
A narrow rule can safely refuse. None of these observations by itself shows
that the CLI accepted a wrong split. The examples are proposed small controls,
not results of running those programs through Debundle.

Paths below are relative to [CoreJS](../EsmSplit/CoreJS) for runtime operations
and [Operations](Operations) for the production checker. When retiring an
item, record the shared law, its actual callers and a regression test in
the [engineering log](ENGINEERING_LOG.md). A standalone lemma does not retire it.

## What the executable imports

Run `python3 devinfra/js/debundle/lean/operations/proof_inventory.py --list`
from the repository root. Omit `--list` for totals. The inventory follows
explicit Operations imports from `Operations.Main`, then groups the
remaining sources by their first matching row below. It counts source
lines, including comments, not binary size or runtime calls.

| Scope                         | Modules | Example                                  |
| ----------------------------- | ------: | ---------------------------------------- |
| CLI import closure            |     176 | `Operations.Schedule`                    |
| Test, fixture or example path |     217 | `Operations.Machine.Test.ProjectionTest` |
| Direct proof audit root       |     187 | `Operations.Arithmetic.Frame`            |
| Dependency of an audit        |       3 | `Operations.Initializer.Readback`        |
| Support imported by tests     |       6 | `Operations.Registration.Controls`       |

The audit roots come from the literal `modules` lists of `lean_proof_test`
in this package and its parent. For example, the parent audits
`Operations.OrderPreservingSplit`. The counts describe the current
checkout and can change as imports move. An unclassified module appears
as `other` and needs a caller search before removal.

`Operations.Reached.CallGuard` has its own audit. `Operations.IntrinsicMove`
and `Operations.Host.ExchangeWriter` have independent tests as well.
These checks establish properties of those APIs; to claim a CLI route,
follow the checker from the entry point and exercise its acceptance and
refusal paths. Keep independent oracles and negative controls even when
they are outside the CLI closure.

## Binding identity and lifetime

- **B1. Shadowing.** `Runtime/GlobalReference.resolveGlobal` and
  `Runtime/Web/Window/Bindings.read` both prioritize lexical cells over
  global declarative cells. [They now share that choice](https://github.com/agentydragon/ducktape/pull/25358). Only a miss should reach
  the respective object or host lookup. In `{ typeof Array; let Array }`
  the lexical cell exists but is uninitialized: throw ReferenceError.
  Contrast `typeof trulyMissing`.
- **B2. Overwriting a builtin.** [The machine proofs](ENGINEERING_LOG.md#2026-12-17-writable-globals-on-the-machine)
  now share `Evaluates.beforeArguments` across calls and construction.
  `WritableGlobal.read` also supplies the reached binding to
  `IntrinsicMove.globalStep`. Preserve the callee during argument
  evaluation and look up the live binding again afterwards. Check both
  normal and throwing replacements in `writable_global_test.mjs`.
  `HostProfile.writableGlobal` and `FromESTree.reference` still distinguish
  writable globals such as Array from ambient bindings such as Object.
- **B3. Aliased capture (regression guard).** [Capture](Operations/Schedule/Capture.lean)
  follows declaration copies by linked cell and treats computed keys as
  possible matches. The opaque fixture moves both receiver and snapshot
  across a call. Reassignment chains and nested reads remain outside this
  syntactic guard.
- **B4. Scope creation.** `Runtime/FunctionOps.enterBlock` and
  `ProgramLink.Stmt.bindings` build uninitialized lexical bindings.
  Share this step and closure allocation after capture
  (`ProgramLink.makeFuncIndexed_eq` and `Runtime/EvalOps.makeFunc`).
  Keep the allocation region, self-binding and live import alias.
  Check an exported reader before and after a write through another
  function, plus a cyclic read before initialization.
- **B5. Fresh cells.** `copyBindings` already has `ScopeKernel.copyBindings_congr`.
  The machine's loop entry and `MachineScopeLoop` select which bindings
  to copy separately. Factor [CreatePerIterationEnvironment](https://tc39.es/ecma262/#sec-createperiterationenvironment).
  Closures saved in two iterations of `for (let i = 0; i < 2; i++)`
  must see 0 and 1 even with `continue`; `var` shares the final 2.
  For catch, the frontend currently takes a single identifier.
  Share binding initialization when extending to patterns:
  `let x=1,f; try{throw {x:2}}catch({x}){f=()=>x}` leaves 1 outside
  and 2 inside. A throwing getter skips the handler body.

## Expressions and references

- **E1. Evaluation and conversion.** `Runtime/EvalOps.applyBinary`
  shares object addition with `+=` and `Runtime/Operators.binopNumeric`
  shares primitive arithmetic. Object subtraction, multiplication and
  division reach `Runtime/Coercion.toNumber`, which stops on objects.
  Factor [ApplyStringOrNumericBinaryOperator](https://tc39.es/ecma262/#sec-applystringornumericbinaryoperator).
  Evaluate both operands before conversion. Preserve the different
  hints and order: `+` converts both to primitives before deciding
  on concatenation, while `-` converts the left to numeric before
  converting the right. In `a - prepare()`, log the right expression,
  then the left hook, then the right hook. If the left hook returns
  a Symbol, numeric conversion throws before the right hook.
- **E2. Purity depends on values.** [Scalar and writer proofs](https://github.com/agentydragon/ducktape/pull/25356)
  now share `MachineProjection.Reads.binary` under explicit cell and
  heap stability. `directBinary?` must succeed independently of which
  implementation handles calls.
  Compare `2 * spacing` at 3 and at `{valueOf(){seen++; return 3}}`.
  Equal numbers do not imply equal effects. Before expanding conversion,
  revisit `MachineRegion.Operand.binary`: excluding addition will no
  longer suffice to show that the operator cannot call user code.
- **E3. Compound assignment and update.** Build on
  `MachineScopeAssign.Scoped.assignOp` and `Runtime/EvalOps.getRef`
  and `putRef`. Keep the resolved reference and old value across the
  right operand. For `p.x++`, a getter returning an object whose
  conversion yields `4n` gives the setter `5n` and returns `4n`.
  A throwing conversion keeps prior effects and skips the setter.
  Share ToNumeric and the type-specific increment across updates.
  Do not use a may-write traversal as evaluation order evidence.
- **E4. Member access.** Reconcile the shared parts of
  `MachineScopeReference.ScopedTarget.member`, `MachineScopeChain.Chain.get`
  and `MachineProjection.Reads.member`. Keep the receiver, reference
  and key evaluation explicit. In `o[k()] += rhs()`, run the key
  expression once, get before the right operand and set afterwards.
  A call through a property keeps its receiver; `o?.[k()]` can skip
  the key. Preserve getter, proxy and `super` effects.
- **E5. Optional delete.** `FromESTree.linkedExprScoped` restricts
  delete to member targets. Preserve a final reference across optional
  chaining so `delete o?.[key()]` returns true without computing the
  key for nullish `o`. Otherwise call the delete operation without
  invoking a getter for the property being removed.
- **E6. Property keys and calls.** `Runtime/Object/Properties.toKey`
  preserves supported symbols but object conversion stops. Model
  [ToPropertyKey](https://tc39.es/ecma262/#sec-topropertykey) with the
  string hint, retaining conversion effects before the access.
  Factor receiver transport through the machine's `methodKey` and
  `chainGet` frames. Compare `(o?.m)()` with `(0,o.m)?.()` in strict
  code. Only the first supplies `o` as receiver.

## Object behavior and definitions

- **O1. Ordinary descriptors and array length.** In
  `Runtime/Object/Properties`, `defineOwnWith` uses `applyDesc` and
  index growth but refuses changes that supply an array length value.
  Give [ArraySetLength](https://tc39.es/ecma262/#sec-arraysetlength)
  its own proof over ordinary descriptor operations. For `a=[0,1,2]`
  with index 1 nonconfigurable, defining length 0 through Reflect
  returns false but removes index 2 and leaves length 2. Failure
  need not restore the whole object.
- **O2. Integer-indexed slots.** `IntegerView.validIntegerIndex?`,
  `propertyAt` and `Obj.orderedOwnKeys` know about virtual elements.
  `Runtime/Object/Access.setProp` can write one, while `ownIndexWrite`
  restricts definitions. Reuse bounds and element conversion, keeping
  the two internal methods distinct. For `t=new Uint8Array(1)`,
  `Reflect.set(t,"1",7)` returns true but
  `Reflect.defineProperty(t,"1",{value:7})` returns false. `IntegerView.setElement`
  now preserves Set's value conversion before its bounds check; an
  out-of-bounds Symbol still throws before the no-op. A small machine test
  pins valid Uint8 conversion and the out-of-bounds Set/Define boundary
  against Node. Two gaps remain deliberately unsupported: object values
  require `ToPrimitive` (Node invokes `valueOf` even for an out-of-bounds
  Set), and typed-array `[[DefineOwnProperty]]` (Node returns true in bounds
  and false out of bounds). Do not route Define through Set to hide either
  gap.
- **O3. Proxy descriptors.** `Runtime/ECMAScript/Object/Reflection`
  shares `getOwnProperty` between own-property queries and descriptor
  reads. `defaultProxyTarget` supports limited forwarding. For active
  traps, share the trap call and target invariant checks. Both
  `Object.hasOwn` and `Object.getOwnPropertyDescriptor` must throw
  if a trap reports a nonconfigurable own property as missing.
- **O4. Class and object members.** The machine's `propKey` and
  `memberKey` frames now [share `defineMethod`](https://github.com/agentydragon/ducktape/pull/25365)
  with explicit target, home object and enumerability. Compare
  `Object.keys({m(){}})` with `Object.keys(class C {m(){}}.prototype)`.
  The first lists `m`; the second does not. Preserve computed key order,
  static versus instance initialization, and the home used by `super`.
  Compare descriptors too: methods are writable and configurable;
  accessors have get/set entries and no writable flag. Test a literal,
  a class prototype and a static member.
- **O5. Home versus receiver.** [Super references](ENGINEERING_LOG.md#2026-12-17-a-borrowed-method-and-its-home-object)
  save the parent chosen after the computed key and keep the original
  receiver. The borrowed method reads and writes through a replacement
  accessor pair, including across module moves. A changed base during
  the right-hand side still stops the write. Keep that boundary when
  extending property key conversion.

## Calls, construction and exchanges

- **C1. Ordinary invocation.** [Local dispatch](ENGINEERING_LOG.md#2026-12-17-local-closure-dispatch)
  now shares `Machine.call_local` across initializer, writer, factory,
  reader and callback proofs. The caller still proves which live object
  it reached. Keep proxy forwarding, class constructors and deferred
  code outside this rule.
- **C2. Entering a function.** `CoreJS.FunctionEntry.simpleParameter`
  shares the one-simple-parameter, no-implicit-binding entry used by
  `RegExpFactory.enter` and `MachineWriter.enter`, including the fresh
  parameter cell shadowing the captured environment. Broader entry cases
  still need their own evidence. Compare `function f(x){x=2;return x}`
  with `function g(y){x=2;return y}` in a scope with mutable `x`. Only
  the second writes the outer cell. Require evidence for rest,
  `arguments`, `new.target` and declared locals where relevant.
- **C3. Constructor evidence.** `MachineConstruction.evaluateNew`
  serves both direct and factory paths. [Direct construction](https://github.com/agentydragon/ducktape/pull/25360)
  now covers RegExp and selected Array forms. Follow the [constructor plan](PLAN.md#one-machine-and-one-schedule).
  In `Runtime.constructHost`, same-target Array has a model;
  String construction delegates to the host. Proving `String("x")`
  returns a primitive does not justify exchanging `new String("x")`.
  Check `new Array(2)` (holes), `new Array("2")` (one element) and
  `new Array(1.5)` (RangeError). Preserve actual binding evidence,
  realm representation and `newTarget`.
- **C4. Source-defined effects.** Summarize a known body by sequencing
  the proofs of its statements. Instantiate the result for the reached
  closure, including captured cells and argument effects. Compare
  `function build(p){return new RegExp(p)}` and
  `function build(p){const q=p;return new RegExp(q)}`. A helper that
  also writes the peer's input must lose the exchange. A fresh return
  value alone says nothing about side effects.
- **C5. Pair selection.** `MachineExchange.reachedStep?` tries
  `bindingPair?`, `writerPair?` and `skipAcrossCall?` in both orders.
  `LocalEffect` already covers one write and addressed reads;
  `MachineReduction.Reduction` covers region-local actions. Derive
  compatibility from per-action evidence where possible. For
  `record(1); const k=seed`, contrast a call that only writes a
  disjoint log with one that changes `seed`. Account for escapes,
  allocation identities, host effects, queues and throws. A supplied
  summary still has to cover the actual effects.

## Completion and pending work

- **Q0. Linked prefixes.** [The shared image laws](ENGINEERING_LOG.md#2026-12-17-retiring-corejsschedule)
  cover successful endpoints, including a pivot across an invariant
  block. Keep the separate normal, throw and stop proofs in the linked
  pivot audit. [DispatchBudgetTest](Operations/Test/DispatchBudgetTest.lean)
  checks that two otherwise identical requests can expose different
  budgets to a handler.
- **Q1. Exceptions.** [Guarded steps](ENGINEERING_LOG.md#2026-12-17-unwinding-a-machine-step)
  share the value and throw paths across scope and locality proofs.
  The evaluator's fuel and reachability proofs use the same catch and
  finally equations. Keep the getter and return controls in
  `MachineScopeStatementsTest` and the realm checks in
  `model/ErrorRealmTest.lean`. A stack that catches a throw still needs
  its own locality argument.
- **Q2. Suspension.** [Both await reactions](ENGINEERING_LOG.md#2026-12-17-resuming-an-await)
  now share the machine dispatch proof. The saved frames can return,
  throw or pause again. Only a completed body supplies a result for
  `AsyncPrefix.complete`. The evaluator's `AsyncPrefixFrame.invokeBody_reachFrame`
  still handles its separate first-suspension representation. Revisit
  that proof when migrating the remaining evaluator frame clients.
- **Q3. Jobs.** [Await resumption and delivery](ENGINEERING_LOG.md#2026-12-17-the-first-await-reaction)
  share the exact FIFO step for reactions without a result capability.
  A single step leaves the host's decision to drain later jobs open.
  Keep the successive awaits in `OrderedMachineTest` and pending writes in
  `CallbackQueueTest` as separate checkpoint controls.
- **Q4. What a stopped prefix exposes.** [Direct captures](ENGINEERING_LOG.md#2026-12-17-cells-retained-at-a-stop)
  now share one check across user throws, engine errors and model stops.
  The queue can retain a live binding through a later fulfillment or
  rejection. The same job addresses alone cannot establish agreement.
  A missing direct capture still leaves paths through saved objects.
  Keep the private allocation and saved callee controls. Strict
  publication remains closed on stops.

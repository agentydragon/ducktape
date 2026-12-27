# CoreJS differential coverage

`corejs --ast` and `corejs --ast-ecmascript` run the suspending machine.
It drains modeled jobs in FIFO order after normal module evaluation.
The runner reports `pendingJobs` for normal, thrown and unknown outcomes.
The differential suite checks the empty queue on normal completion.
Its `--suspend` group also checks resumed continuations and the queue
left by a model stop during the drain.

`corejs --ast` lowers with the profile of the `debundle` CLI (`HostProfile.openWorldReferences`): every
global is a read of the world. [`NodeGlobals`](../corejs/HostContract/NodeGlobals.lean) binds Node's globals
in that world, prints `console.log`, and dispatches built-ins with `NativeCalls`, like the CLI's reference
worlds. A read of an undeclared name stops the model.

[`differential.mjs`](differential.mjs) runs JavaScript in Node and the Lean interpreter.
It compares original programs, their output, endings and recorded host calls.
Run the CI suites with

```sh
bbr test //devinfra/js/debundle/model:corejs_differential_sweep_test \
  //devinfra/js/debundle/model:corejs_binding_differential_test \
  //devinfra/js/debundle/model:corejs_inheritance_differential_test
```

The broad suite, `model:corejs_differential_sweep_test`, runs the handwritten
cases and required generated comparisons once with seeds 1–40. The binding suite
uses seeds 1–12. Appended `--test_arg=--count --test_arg=N` and
`--test_arg=--seed --test_arg=S` override the target's arguments.

The error realm and global environment comparisons each use a dedicated Lean
fixture runner in this directory: [`ErrorRealmTest.lean`](ErrorRealmTest.lean)
for `model:error_realm_differential_test` and
[`GlobalEnvTest.lean`](GlobalEnvTest.lean) for `model:global_env_differential_test`.

[`model:writable_global_test`](writable_global_test.mjs) compares a saved
`Uint8Array` with a fresh read after a callback replaces the global. Node and
`corejs --ast-ecmascript` run the [same module](fixtures/writable_global/entry.mjs)
in fresh realms. The test also checks both linked programs for an ordered
Debundle move, runs the emitted entry under Node, and checks that hoisting
the fresh read ahead of the callback is refused. Reading the same output under
the open-world profile must fail the CoreJS identity check.

In this standalone profile, the four modeled integer typed-array names refer
to writable data properties in a private object record. The profile assumes
a fresh realm with no global object alias. It leaves `globalThis` unsupported.
The Debundle CLI uses world observations for these names by default.
Its [standalone deployment](../cli/STARTUP.md#standalone-ecmascript-deployment)
selects the same writable bindings for every module and for output readback.

| Landed model feature                                              | Hand-written oracle                                                                                                                                                                                                                                                    | Generated execution                                                                                                                                  |
| ----------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Primitive expressions, conversions, assignments, evaluation order | [`cases.mjs`](cases.mjs): numbers, conversions, assignment targets, calls                                                                                                                                                                                              | Recursive expressions including negation; every unary, binary and logical operator in the frontend tables executes on generated operands.            |
| Closures, captures, calls, `this`, hoisting                       | `cases.mjs`: loop captures, hoisting, methods, named function expressions                                                                                                                                                                                              | Private captured state, method receiver, retained callback, per-iteration captures.                                                                  |
| Objects, descriptors, getters/setters, prototypes                 | `cases.mjs`: inherited accessors, descriptor validation, prototype changes                                                                                                                                                                                             | Getter/setter mutation, deletion, inherited membership, prototype replacement.                                                                       |
| Arrays                                                            | `cases.mjs`: nested literals, reads, length, deletion                                                                                                                                                                                                                  | Nested reads, identity, bounds and membership. Writes still end `unknown`.                                                                           |
| Plain classes                                                     | `cases.mjs`: constructor, fields, statics, methods, accessors, names, errors                                                                                                                                                                                           | Instance/static fields, constructor, getters/setters, captured `this`.                                                                               |
| Private names                                                     | `cases.mjs`: private field updates, accessors without a getter or setter, static private elements, `#x in o`, brands per class evaluation, `super` in private members                                                                                                  | None.                                                                                                                                                |
| Default derived classes                                           | `cases.mjs`: prototype links, dynamic superclass, null heritage, TDZ, instance fields, returns/throws; `opaque_cases.mjs`: opaque base body                                                                                                                            | Varied depth and arity, both prototype chains, base receiver and fields, method overrides, and retargeting, returns, and throws.                     |
| Well-known symbols                                                | `cases.mjs`: symbol method keys, each modeled member of the intrinsic `Symbol` read directly or through an alias, `Symbol.dispose`, an unmodeled member; `Symbol.for`/`keyFor` keys, throws and an object key; `module_cases.mjs`: one key registered from two modules |                                                                                                                                                      |
| Control flow and exceptions                                       | `cases.mjs`: loops, jumps, abrupt `finally`, TDZ, engine errors, thrown values                                                                                                                                                                                         | Finite loops; caught primitive, engine and host exceptions; `finally` on return.                                                                     |
| Primitive host calls                                              | `cases.mjs`: string/number/boolean methods, `Math`, parsing, throws, unknown boundaries                                                                                                                                                                                | Primitive calls and chains; a caught host exception. Selected functions only.                                                                        |
| Linked modules                                                    | [`module_cases.mjs`](module_cases.mjs): live bindings, cycles, hoisting/TDZ, import assignment, aliases, defaults, missing exports, evaluation failure                                                                                                                 | Live diamond, caught TDZ, dependency throw. Default expression, alias, function or class. Import assignment, update and compound assignment.         |
| Opaque statements and function bodies                             | [`opaque_cases.mjs`](opaque_cases.mjs): binding/property access, callbacks, explicit throws, allocation, construction, engine-error propagation                                                                                                                        | Opaque parameter destructuring calls a captured model function, returning normally or throwing into a model catch.                                   |
| Opaque closures                                                   | `opaque_cases.mjs`: constructor closure                                                                                                                                                                                                                                | A closure captures an uninitialized binding, crosses an independent declaration, and is invoked after initialization. Both callback endings execute. |

The intrinsic `Symbol` (host identity `%Symbol%`) gives its modeled well-known members
without a host observation: ECMA-262 makes each a non-writable, non-configurable data property.
Older realms lack explicit resource management's `Symbol.dispose` and `Symbol.asyncDispose`, so the
host answers for those two. Node 22 has its own `nodejs.dispose` and `nodejs.asyncDispose`
symbols there, so its recording does not confirm them and the model stops.

`Symbol.for` and `Symbol.keyFor` are writable members, so their reads are host observations
(`%Symbol.for%`, `%Symbol.keyFor%`). `HostPremises.ecmascript` answers the first, and the Node
recording confirms the second as `keyForRegistry`. Calls of those intrinsics follow ECMA-262. A registered symbol
is a function of its string key (`SymbolId.registered`), because the GlobalSymbolRegistry is
shared by every module and never drops an entry. A key that needs user code to become a string,
such as an object, ends the run.

Generated opaque allocations build prototype chains of varying depths from a fresh ordinary object or a supplied handle, then observe inherited writes and prototype identity.

Flat, nonempty `var` object patterns with static keys and identifier targets use the
ordinary property-read interpreter. The model keeps the RHS value through all reads,
including getters and exceptions, and hoists the target bindings. The objects generator
destructures two to four renamed keys per seed and observes all the resulting values.
Handwritten cases cover null, throwing getters, rebinding the receiver and exports.

[`generate.mjs`](generate.mjs) generates the whole-program families above without
discarding units or retrying after `unknown`. Every seed must complete in Node and the model. The test requires every promised
family and every generated linked graph to run; removing a family cannot leave an
empty successful coverage assertion. The binding suite exercises original programs
covering literals, binary and unary expressions, and conditional branches.

The separate [general generator](gen/) sample reports
units accepted alone and units surviving dependency/unknown-code filtering.
Those counts measure admission; use the required family executions above for
runtime coverage.

## Host identities

[`HostIdentity`](../corejs/Value/IntrinsicName.lean) distinguishes built-ins from embedder handles and
identities allocated by the model. The evaluator, host observations and checker compare these values directly.
The checker represents an unknown binding with a separate `Val.probe` carrying a step and a cell address.
No string in a host reply can produce a probe.

[`SpecRealm.hostName`](../corejs/Runtime/ECMAScript/SpecRealm/Name.lean) reads the initial identity named by
a recording (a spec ID or a JavaScript path). A writable property still requires a live lookup.
For example, an alias for `Function.prototype.toString` refers to the same realm object as the original method.
After replacement, a saved reference calls the original and a fresh lookup calls the replacement, even if
the embedder gave it the same name. See [the interaction tests](../corejs/Runtime/HostCall/InteractionOrderTest.lean).

### Entry observations and effects

The [checker](../checker/Footprint/Known.lean) must show that the host state is still the entry state
to use an entry observation. A world may replace a binding as a side effect of a getter or call.
[`admits_effectful_replacement`](../corejs/HostContract/Admission.lean) gives an example including a throwing call.

The CLI also runs a particular [reference realm](../corejs/HostContract/Premises.lean). It owns its
initialized data slots. Services can change their private state, but writes to those slots go through
the evaluator, including callbacks requested by a service. The [reference dispatcher](../corejs/Runtime/HostCall/Dispatch.lean)
declines opaque code. A recording that silently changes a separate copy of a realm slot cannot represent
that effect: it must request the write or callback, or stop. A successful reference execution witnesses
one world; it does not supply answers to the proof for other worlds.

## `Reflect.get`

[`test262_proxy_get_test`](BUILD.bazel) covers trap arguments and receiver,
abrupt and normal trap returns, forwarding when `get` is absent and getter
receiver propagation through a proxy prototype. See [Test262 execution](#test262-execution)
for the inputs and limits of the shared runner.

[`reflect_get_differential_test`](BUILD.bazel) compares the model and Node for
inherited getters, an explicit receiver, an omitted receiver versus explicit
`undefined`, a proxy in the prototype chain, an own property shadowing that
proxy, a getter's thrown sentinel, and target validation before key conversion.

The implementation follows the [ECMA-262 `Reflect.get` algorithm](https://tc39.es/ecma262/#sec-reflect.get):
it rejects a non-object target before converting the key, converts supported
primitive keys, uses the target as receiver only when the third argument is
absent, then performs `[[Get]]`. That read runs inherited getters with the
receiver and uses a proxy `get` trap at the first proxy in the target's
prototype walk, including its target invariant check.

The supported domain is modeled heap objects and their modeled prototypes,
with property keys that convert without running JavaScript. Object keys that
need `ToPrimitive`, and opaque host or engine-error targets, stop as unknown.
`Reflect.ownKeys`, `Object.getOwnPropertyNames` and `Object.getOwnPropertySymbols`
forward through one Proxy when `ownKeys` lookup returns null or undefined.
An active trap runs with the handler as receiver and the target as its argument.
CoreJS reads its array-like result in order, checking each key's type immediately
and checking duplicates after the last read. It then checks required keys against
the current target, including exact membership for frozen targets. Exceptions
propagate from lookup, invocation and result reads. Object length coercions,
lists over 1024 entries and invariants on nested Proxy, function or integer-view
targets stop as unknown. See the [Node differential](proxy_own_keys_differential_test.mjs).

Opaque scripts observe the requests `readVar`, `writeVar`, `initVar`, `get`, `set`,
`delete`, `has`, `call`, `construct`, `newObject`, `newFunction` and `prim` through Node
output and completion. `done` and `throw` are exercised exits. `keys` has a separate
Node-derived reply expectation, checked before replay continues. The scripted world
propagates request errors; it cannot catch one and continue its own script. An explicit
world `unknown` exit and invalid handles need kernel-level examples, not a faithful
Node execution. This is a bounded coverage inventory, not full JavaScript coverage or
a proof of interpreter conformance.

## Plain class creation with opaque bodies

In opaque mode the frontend retains a plain class's creation structure when a
constructor, method, or accessor body is outside the executable fragment. Each
such function captures its lexical free cells; only an invocation enters the
world conversation, with the original callee, receiver, and arguments. Its code
identity is the preserved source-unit ID and its part is the one-based lexical
function index within that unit (including modeled and nested functions).

Class constructors still reject ordinary calls; methods and accessors still
reject construction. Instance fields execute before the constructor body, and
modeled eager keys/static initializers remain explicit. New body fallback does
not handle `super`, `new.target`, async/generator functions, direct eval, or relocation-sensitive
imports. A refused body cannot silently erase those restrictions.

The plain-class allocation proof admits only fixed-string method/accessor keys and no fields.
It captures method bodies without executing them, writes only fresh objects and
the class's own binding, and composes with the existing allocation move theorem.

Handwritten cases cover deferred execution, receivers/arguments, class self names,
nested lexical captures, constructor returns/throws, invocation restrictions,
accessors, stable part identities, and eager static/field behavior. Each generated
seed varies member order, receiver, captures and accessors. Its constructor and
selected methods or accessors call into modeled JavaScript after initialization;
the test checks the body calls in Node and CoreJS.

## Default derived classes

The standalone frontend models default derived constructors with public instance
fields. Fixed-name methods and accessors may have opaque bodies under the same
restrictions as plain classes. Heritage evaluates in the class-name TDZ and
constructor validation precedes the `prototype` read. Null heritage and a null
superclass prototype remain distinct.

The implicit constructor follows its current internal prototype and forwards the
original arguments and `newTarget` through the chain. The eventual base constructor
allocates the receiver using `newTarget.prototype`, initializes its fields, and runs
its body. Each derived constructor then initializes its own fields on the object
returned by its superclass, in declaration order. A throw from the superclass
skips those initializers. Opaque bodies still receive the actual callee. Body fallback refuses
`new.target` because the world protocol does not carry it. Opaque/host superclass
capabilities not represented by the model end `unknown`.

Handwritten cases cover chains, both prototype links, constructor-prototype mutation,
invalid heritage/prototypes, null heritage, TDZ, derived field order, returned objects, exceptions,
invocation restrictions, and opaque base bodies. The separate
`corejs_inheritance_differential_test` (`--inheritance-only`) also generates
default-constructor chains with varying depth, argument count, and override
position. Each seed retargets a constructor in the chain, observes a replacement
object from the base constructor, or catches a value the base throws. Exact
Node and CoreJS output checks witness argument order, both prototype chains,
the receiver and field value during base construction, inherited getter dispatch,
the override, and the selected outcome. The harness counts these generated
observations separately from handwritten cases. The CI target runs 24 seeds over two shards.

The generated heritage cases also exercise anonymous base and subclass members,
lexical blocks, intervening allocations and mutations on the original inputs.

For a timeout, inspect `progress.log` in Bazel's undeclared outputs. It records
Node case labels, CoreJS batches, and module-order subprocess boundaries.

### Error identities

In an explicit error realm, calling or directly constructing `Error`,
`TypeError` or `RangeError` with no argument, `undefined` or a string allocates
a fresh heap object. The instance inherits from the realm's live prototype.
Only a string argument creates an own `message` property. Without a snapshot,
only the default `Error` prototype is available. Message coercion, options,
alternate new targets and observations of the host-dependent `stack` property
remain outside this model. This includes queries that need all own keys.

The Node reference realm additionally models the exact `TypeError` messages for
`BigInt(null)`, `BigInt(undefined)` and `BigInt()`. The native continuation throws
the same object the evaluator allocated. Other conversion failures still use
diagnostics or stop before unsupported conversion. The Node messages are a
reference-world assumption and imply no browser guarantee.

[`cli:string_call_test`](../cli/tests/runtime/string_call_test.mjs) checks both
the input and emitted modules in Node, including catch mutation, rethrow and
distinct equal-message exceptions.

### Async calls

`linked_async_differential_test` compares linked functions and arrows with
Node: synchronous side effects, fulfillment, rejection identity, lexical
captures and prototypes. It also checks that an object return or a top-level
`await` can enqueue a job and that the prefix runner stops on nested `await`. A saved member call checks the getter, receiver
and callback after replacing `Promise.prototype.then`. This exercises
ordinary property lookup and dispatch, without a job queue.

[`thenable_differential_test`](thenable_differential_test.mjs) compares linked
modules with Node after draining the machine's queue. It covers the synchronous
`then` lookup, FIFO order with reactions, shared resolving functions, rejection
and nested adoption. Async returns and ordinary objects passed to `await`
use the same settlement primitive. An awaited object gets a fresh wrapper;
an intrinsic Promise with the standard constructor is reused. Recursive cases
check the job budget. Opaque host values and awaiting Promises with a
nonstandard constructor still stop.

## `Reflect.set`

[`reflect_set_differential_test`](BUILD.bazel) compares the model with Node for
the default and explicit receiver, an inherited setter, a rejected getter-only
write, an explicit `undefined` receiver, a rejecting Proxy, strict assignment
through that Proxy, a throwing setter, and target validation before key
conversion. The Node control also checks that strict assignment throws a
`TypeError`.

For a Proxy receiver, [OrdinarySetWithOwnDescriptor](https://tc39.es/ecma262/#sec-ordinarysetwithowndescriptor)
chooses a value-only update for an existing writable property and a full
[CreateDataProperty](https://tc39.es/ecma262/#sec-createdataproperty) descriptor
for a missing one. The test changes the target while looking up the Proxy's
`defineProperty` trap. Default forwarding validates the chosen descriptor
against the changed target. The test checks the resulting flags, refusal on a
locked or non-extensible target, and deletion surviving a thrown getter.
Custom descriptor traps and integer-indexed definitions through a Proxy
remain unsupported.

The modeled path follows the `Reflect.set` target check, key conversion,
receiver default, and Boolean `[[Set]]` result. It covers ordinary modeled
property walks, modeled Proxy `[[Set]]` traps, and setter exceptions. Opaque
targets and keys whose conversion would execute JavaScript remain outside this
path.

[`test262_proxy_set_test`](BUILD.bazel) checks trap arguments and receiver,
forwarding when `set` is absent, abrupt trap completion, `false` and `undefined`
trap results through `Reflect.set`, and a successful trap on a configurable,
non-writable target property. The rejecting invariant for a non-configurable,
non-writable property is an **unsupported control**. CoreJS stops when
`assert.throws` inspects the opaque engine error. [`proxy_set_test`](BUILD.bazel)
checks the rejection directly in the model.

## Test262 execution

[`_TEST262_SUITES`](BUILD.bazel) selects the required unmodified cases from
the [SHA-256 pinned Test262 archive](../../../bazel/artifacts.MODULE.bazel).
Bazel uses the same paths to declare the tests and generate their inventory.
Query the whole inventory by omitting both filters, or select by target name
and archive path prefix.

```sh
model=//devinfra/js/debundle/model
bb run "$model:test262_inventory" -- --suite test262_proxy_get_test
bb run "$model:test262_inventory" -- --prefix test/built-ins/Proxy/set/
bbr test "$model:test262"
```

Each JSON row names the suite, full `id` and expectation (`expect`). The
[runner](test262_conformance.mjs) checks the full paths, so exchanging
`get/call-parameters.js` and `set/call-parameters.js` fails before execution.
Every `pass` case must succeed. [`test262_inventory_test`](test262_inventory_test.mjs)
runs both `unsupported` controls through that same runner and checks
the specific CoreJS stops. A newly passing control needs review and promotion
to a required suite. The inventory makes no claim about unlisted cases.

Each suite writes `test.outputs/test262.jsonl` with the full CoreJS reply
(`result`) when available, the outcome and any error. To inspect a single
BuildBuddy invocation, set `invocation` to the Bazel invocation ID and
`scratch` to a fresh absolute directory.

```sh
bbapi artifact download "$invocation" test.outputs/test262.jsonl --all -o "$scratch/reports"
cat "$scratch"/reports/*__test262.jsonl > "$scratch/results.jsonl"
bb run "$model:test262_inventory" -- --results "$scratch/results.jsonl" --prefix test/built-ins/Proxy/
```

With `--results`, `observed` contains the outcome and raw evidence, or
`null` for missing cases. The query rejects duplicate IDs, unknown suite/ID
pairs and outcomes inconsistent with their CoreJS replies. Both the runner
and the query require a complete [standalone reply](../corejs/Exe/Run.lean)
with a single `main` entry and no pending jobs for a pass. Reports are
diagnostic only. The runner always executes the pinned inputs.

Node runs strict and sloppy controls in separate realms. The shared harness
supplies `assert`, `assert.sameValue` and `assert.throws`. The Lean parser
and `corejs --ast-ecmascript` run the strict script in the standard error
realm. This subset does not test general script-global behavior.
[`ast_ecmascript_test`](BUILD.bazel) checks that only the ordinary `--ast`
replay can satisfy a deliberately incorrect assertion using a recorded
result, and that missing entropy stops execution even inside a catch clause.

A CoreJS throw after successful Node controls is a `genuine mismatch`.
Fuel exhaustion is an `execution budget` failure and `violated` reports a
`violated premise`. Parser rejection, an unsupported AST (`malformed`),
`unknown` and unrecorded host calls count as `unsupported`.

The runner records each failed case, runs the remaining independent scripts
and fails the suite at the end. A failed Node control is a `harness error`
for that script. A missing file, broken tool or invalid reply is a
`harness error` that stops collection immediately and leaves a partial report.
[`test262_conformance_diagnostics_test`](test262_conformance_diagnostics_test.mjs)
checks these distinctions and the selected assertions against the pinned harness.

[`test262_string_codepoint_at_test`](BUILD.bazel) checks surrogate-pair decoding,
ordinary code units and isolated lead and trail surrogates. Object-valued
index coercion remains unsupported.

[`test262_object_define_property_test`](BUILD.bazel) checks changes between
data and accessor properties, default attributes and permitted updates on
non-configurable accessors. It also checks that
[`ToPropertyDescriptor`](https://tc39.es/ecma262/#sec-topropertydescriptor)
throws a `TypeError` for primitive descriptors, descriptors mixing data and
accessor fields, and accessors that are neither callable nor `undefined`.

With a native error realm, each such rejection allocates a fresh object that
inherits from the live `TypeError.prototype`.
[The standalone runner test](ast_ecmascript_test.mjs) compares identity,
rethrow and getter order with Node. An invalid `get` prevents the `set` read.
If reading `set` throws, that exception takes precedence over the final
data/accessor conflict. Reading the engine-specific `message` or `stack` stops
evaluation. A refused ordinary update after conversion also raises a fresh
`TypeError` for `Object.defineProperty`, while `Reflect.defineProperty` returns
`false`. Worlds without a native error snapshot still use opaque diagnostics.

For [typed-array definitions](https://tc39.es/ecma262/#sec-typedarray-defineownproperty),
an in-bounds index remains an own property after `Reflect.preventExtensions`.
The standalone test checks that direct assignment still writes the element
and that ordinary additions fail. CoreJS stops on an in-bounds indexed
definition through `Object.defineProperty`, `Reflect.defineProperty` or
`Reflect.set`. Node controls exercise both a successful update and a throw
during element conversion. A throwing descriptor getter precedes this
boundary and propagates in both runtimes.

[`test262_object_integrity_test`](BUILD.bazel) checks
`Object.{preventExtensions,seal,isExtensible,isSealed,isFrozen}` and
`Reflect.{preventExtensions,isExtensible}` on ordinary objects and arrays. A
non-extensible prototype still lets an instance gain its own property. Refused
additions and deletions throw an engine `TypeError`, so
[`object_integrity_test`](../corejs/Runtime/ECMAScript/Object/IntegrityTest.lean) checks them on the model
directly, together with the primitive arguments.

[`test262_catch_throw_test`](BUILD.bazel) checks propagation out of a
bindingless catch, primitive values across loop and catch completion, and
mutation of the original object through a catch binding. It also checks
how a normal, returning or throwing `finally` preserves or overrides a
pending completion. It does not check engine-error identity.

In the separate `optional-catch-binding-lexical.js` control, both Node
realms throw `ReferenceError` for `y` outside its catch block. CoreJS
leaves that global lookup unanswered. The inventory test requires that
specific stop after parsing and lowering.

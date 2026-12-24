# Operation-driven debundling approach

Start with a JavaScript bundle and YAML describing which implementations
belong together. The [contract](SPEC.md#acceptance) requires exact
ordered requests, including `[]`, and one suspending machine. This guide
describes the current CLI. See the [checker plan](PLAN.md#checker-structure)
for the shared schedule decision and its proof obligations.

For [real bundle work](../README.md#getting-started), pass
[`--equivalence-only`](#equivalence-without-a-startup-witness) explicitly.
The SemVer walkthrough below demonstrates the existing certified startup
path with host promises.

## Recover minified SemVer

From the repository root, build the pinned input and give Debundle a
fresh output path:

```sh
p=devinfra/js/debundle
libs="$p/integration/library_splits"
spec="$PWD/$libs/semver"
bb build "//$libs:prepare_semver.min"
input="$PWD/bazel-bin/$libs/real_bundles/semver.min.mjs"
bb run "//$p:debundle" -- \
  --host-promise ecmascript --host-promise typeof-undefined:process \
  --host-promise native-object-freeze --renames=on \
  --spec-config "$spec/config.yaml" --modules-root "$spec/modules" \
  --chunk main=semver.min.mjs "$input" "$PWD/recovered-semver"
```

This run assumes stable ECMAScript intrinsics, a native `Object.freeze`
and a realm where `typeof process` is `"undefined"`.
The [consumer test](../integration/library_splits/library_split_test.mjs)
uses an isolated realm for those checks and runs a separate Node ESM smoke
test. Run it with `bbr test "//$libs:semver_split_test"`.

Look for `status: "accepted"`, `mode: "certified-startup"` and
`guarantee: "all-outcomes"`. Open `recovered-semver/semver.min.mjs` and
follow its imports. For example, `main/functions/valid.mjs` contains the
renamed `requireValid` factory. Its [selector](../integration/library_splits/semver/modules/main/functions/valid.yaml)
recognizes the call to the parser and the choice between `parsed.version`
and `null`. It leaves surrounding statements open. The
[config](../integration/library_splits/semver/config.yaml) orders factory
creation, so a lazy dependency need not determine the evaluation order.

For another bundle, [write selectors](../docs/selectors.md) for a few
related definitions first. Give the chunk its actual filename and choose
only promises the target realm satisfies. If a selector fails, inspect the
reported module and binding against the input before changing its pattern.
See [authored selector ownership](#moves-from-authored-selector-ownership)
for the supported options.

## Individual operations

You can also request individual transformations. For example:

```text
move units [bundle:0:431, bundle:0:432]
into module "elements.mjs"
with import order [bundle:0, bundle:1, "runtime"]
```

The caller supplies intent. The approach resolves the selected units against
the current bundle, constructs the target module, derives binding names
for the declared requests, and checks whether the requested boundary preserves the modeled
behavior.

## Certified startup

For a successful verdict read `scope` (`ast` or `files`) and `agreement` together.
Strict files require `all-budget-checkpoints`; strict AST checks establish a
`reference-checkpoint` only. A preview reports `preview-observation` with
`previewMachineGuarantee`, or `placement` without it. `guarantee` remains
the layout classification. `proofRoute` identifies the saved schedule route,
while `proofEvidence` identifies the stored proof (ordered links, a checkpoint
family, identity or observation). Neither alone certifies startup. `entry` names the rooted program and `referenceFuel`
is the machine budget, distinct from the wall-clock timeout.
`presentation: "common-display"` means both sides use the requested spellings;
a rename may change a function's observable name relative to the original text.

By default the CLI lowers the static dependency graph, checks the synchronous layout proof at every evaluator bound and runs the original on the suspending machine through the end of its job queue. The proof transfers that execution to the candidate in the same world with the same complete state. Ordinary success requires an `all-outcomes` proof and a startup witness for a world satisfying the selected host promises. A declined host request, unsupported operation, uncaught exception, exhausted fuel or timeout returns `rejected` before publishing.

For every strict file output, including a changed evaluation order, the
checker requires machine agreement at every fuel bound. This includes the first tick on
the full linked schedules, before dropping inert declarations. A layout
can pass the reference run but fail this check. The AST-only invocation
does not publish files and keeps the reference-bound startup check.

The verdict reports `mode: "certified-startup"`. The CLI runs the shared CoreJS startup world, which a deployment file can configure for a Window. On success, `certificateStartup` identifies the completed execution. The checkpoint includes module initialization and the FIFO drain of modeled Promise jobs, including jobs queued by resumed activations. A pending Promise with no runnable job does not imply more work. This checkpoint does not run later client calls, timers or the browser event loop. Startup certification makes no claim about them ([contract](SPEC.md#acceptance)).

[Startup transfer](../checker/Checker/Startup/Transfer.lean) checks the installed programs at the same machine bound. Ordered schedules and supported prefix exchanges can transfer the complete state including paused frames before draining. [Direct exchanges](../checker/Checker/Machine/Exchange.lean) allow a suspension before the reordered declarations. The universal rule swaps `let` or `const` primitive literal initializers at distinct linked cells. For a [suspension-free prefix](../checker/Checker/SharedPrefix.lean), the checker can instead replay the same exchange indices on the machine in the probe world. It proves that both schedules produce their respective linked post-states in every world and display, so equality at the probe suffices.

This transfer covers `const` declarations with primitive literals, initialized binding reads ([GetValue](https://tc39.es/ecma262/#sec-getvalue)), and zero-argument [Call](https://tc39.es/ecma262/#sec-call) to an ordinary non-proxy closure whose body only returns a numeric literal. Before [InitializeReferencedBinding](https://tc39.es/ecma262/#sec-initializereferencedbinding), the checker resolves each read in the state left by earlier declarations. It declines an uninitialized read or an unsupported call.

For a single adjacent swap such as `const spare = 5; const alias = seed;`, the machine can instead run the common prefix in the selected world. It checks that `seed` has a value at that point, that the literal writes neither the source nor the destination of the alias, and that the entire reordered schedule matches the candidate, including captures. The [example](tests/scheduling/machine_exchange_test.mjs) reads a `var` assigned after an async call suspends. This check transfers startup for the selected world. File publication also requires an `all-outcomes` layout proof and machine agreement for every admitted world, display and budget.

A stop during the job drain reports `reference.phase: "jobs"` and prevents publication.

When a layout has a weaker certificate, the publication refusal includes `allOutcomesFailure`. It gives the first reason the exact check could not establish the layout and any associated units with their zero-based positions in both linked schedules.

For a strict refusal at the source or startup transfer gate, read
`startupBlocker` before interpreting the proof diagnostics. A source stop
takes priority over a weak layout. For example, converting an object key
can stop the reference machine even when a move also lacks a proof.

| `startupBlocker`                                        | Evidence                                                                           |
| ------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| `missing-semantics`, `reference-world`                  | The machine lacks a rule or the selected world could not answer.                   |
| `machine-fuel`, `reference-timeout`, `transfer-timeout` | A machine step limit or one of the two wall-clock limits was reached.              |
| `source-throw`, `engine-error`, `promise-violated`      | The source threw, stopped on an engine error or violated a premise.                |
| `world-admission`                                       | The source completed but the world did not meet the selected premises.             |
| `schedule-proof`, `startup-transfer`                    | The source completed but the layout proof was too weak or startup transfer failed. |

To find a unit in a minified bundle, read `unit.source.module` and take
`text.slice(...unit.source.range)` in JavaScript. The optional range gives
half-open UTF-16 offsets in that original file. For `const x = 1, y = 2;`,
the second unit points to `y = 2`. Other statements use their full span.
Synthetic units have no range. The same lookup works for the units in
`refusal.scheduleFailure` and the exchange inventory below.

Pass `--report-exchanges` to include the saved adjacent-exchange refusal when
a layout earned a weaker guarantee. In `allOutcomesFailure.exchangeInventory`,
`checked` counts script positions through the refused pair, including positions
covered by grouped proofs. `refusals` names that pair. `untested` lists subsequent
requested pairs in order, assuming each preceding swap took place. `units`
locates both sets of IDs in the source and candidate. Reporting never runs the
checker again. A final capture mismatch or invalid position has no refused pair.

### Equivalence without a startup witness

Use `--equivalence-only` when you need a split that preserves execution but
the reference world cannot answer an operation. For example, in an empty
directory with `debundle` on your path:

```sh
cat >entry.mjs <<'JS'
const result = document.fooBar(123);
export const answer = result;
JS
cat >move.json <<'JSON'
[{"source":"entry.mjs","target":"probe.mjs","units":[0],"importOrder":[],"imports":{"entry.mjs":["probe.mjs"]}}]
JSON
debundle --equivalence-only entry.mjs move.json out
```

The imported leaf evaluates the call first. The entry uses the same result.
The [host test](tests/runtime/host_profile_test.mjs) runs both versions with
a getter and a method that either returns an object or throws it. Moving the
call ahead of a different host call can change their order and is refused.

An accepted verdict reports `mode: "equivalence-only"`. It means there is
[no observable difference](SPEC.md#acceptance) between the original and the
graph reinstalled from the staged files, in any CoreJS world that keeps the
assumptions you named. The
`guarantee` field says which proof was found:

- `all-outcomes` (`agreement: "all-budget-runs"`): equal results at every
  evaluator budget, including model stops.
- `up-to-stop` (`agreement: "observable-runs"`): equal normal results,
  thrown values and effects. If startup throws or stops, private state that
  nothing can reach any more may differ. For example, the split of
  `setup(); const limit = 5;` may initialize `limit` before `setup()` throws.

Equivalence skips reference execution and omits `reference`, `referenceFuel`
and `certificateStartup`. The proof does not establish that the model covers every
browser behavior.

Name an assumption with `--host-promise ID`, before `--spec-config`. The
verdict lists each one in `hostPromises`. Without any, the claim covers every
world. For example, moving a statement that reads `import.meta.env` into
another file needs `import-meta-absent-env`: the host sets `import.meta` for
each file, so the bundle cannot show that both files would read the same value.

This mode requires file output, full lowering and an atomic request without
deployment settings. If the final schedule has neither proof, see `refusal.scheduleFailure`
for the failed exchange and its source locations. Pass `--report-exchanges`
to see which exchanges kept an accepted split from `all-outcomes`.

### Try authored layouts before publishing

Use `--equivalence-only --trial-only` before `--spec-config` and omit the
output directory. A successful trial reports `status: "provisional"` and
`scope: "layout"`. It checks selectors, placement and display edits without
writing or reading back the output. Run the chosen spec again without
`--trial-only` and supply the output directory to obtain a file verdict.

To compare layouts against one entry, use:

```sh
debundle --equivalence-only --renames=on --trial-batch layouts.json main.js
```

`layouts.json` is a nonempty array of argument lists. Each starts at
`--spec-config` and ends before the entry path:

```json
[
  ["--spec-config", "a.yaml", "--modules-root", "a", "--chunk", "main=main.js"],
  ["--spec-config", "b.yaml", "--modules-root", "b", "--chunk", "main=main.js"]
]
```

Keep sources and dependencies fixed for the invocation. Trials share the
parsed entry, fully lowered graph and original link. Each proposal starts
from that graph and checks its own selection, candidate link and proof
with fresh receipts. The CLI prints one JSON line per layout in order,
continues after refusals and exits 1 if any layout was rejected. Trials
exclude `--frame-map`, `--max-import-depth` and `--report-exchanges`.

For selector edits, use the same arguments and JSON with
`--selector-batch` in place of `--trial-batch`. Each successful row has
`status: "provisional"` and `scope: "selectors"`. This catches unmatched
patterns and overlapping claims before planning. Each successful row also
contains a `selection` array with one record for each resolved selector
target: `chunk`, `owner`, `kind` (`member` or `source_match`), `selectorIndex`,
`file`, `unit`, `binding`, and readable `name` (null for an anonymous
statement claim). Only claimed units appear; private helper units do not.
Compare these records across rows to see which units and bindings each owner
actually claims. `selectorIndex` is zero-based within the corresponding
selector list. A successful row can still fail scheduling, linking, renaming
or publication. Use the full command with an output directory for a file
verdict.

### Try layouts interactively

When the next selector edit depends on the previous verdict, start
`debundle --repl main.js`. The REPL runs equivalence trials only. Put any
`--host-promise` before `--repl`; it applies to every trial. The REPL rejects
deployment and publication options. Keep the process open while you edit
the spec. Once it reports `ready`, the entry and its transitive dependency
graph are fixed for the session; restart after changing source or analysis
settings. Use `--renames=on` before `--repl` to enable renames for every trial.
If graph loading fails, the CLI reports the reason to stderr and exits without
a `ready` event.

Read the first JSON line on stdout before sending requests. It contains a
session-specific snapshot:

```json
{ "event": "ready", "version": 1, "snapshot": "snapshot-123" }
```

Send one JSON object per line on stdin, including the final newline. Each
request needs a string `id`, `op: "try"`, the current `snapshot`, a spec path,
a modules root and a `chunks` array using the same `ID=MODULE` syntax as
`--chunk`:

```json
{
  "id": "42",
  "op": "try",
  "snapshot": "snapshot-123",
  "spec": "config.yaml",
  "modules": "modules",
  "chunks": ["main=main.js"]
}
```

Each request reloads the spec and selector YAML. By default it searches the
configured roots under `modules`; add a `manifest` path to name the exact
selector files. A request may change the layout, selectors and chunk bindings,
but the entry graph remains the one loaded when the session became ready.

Read one flushed `result` line from stdout per request. It echoes the `id`
and current snapshot. `provisional` and `rejected` include the full verdict;
each trial starts from the original graph even after an error or refusal. An
`error` status indicates malformed JSON, an unknown operation, a stale snapshot
or another request-shape problem. Read its `reason`, correct the request and
continue the same session.

Trials skip startup and publish no files. Run the chosen spec with
`--equivalence-only` and an output directory, then exercise the emitted entry
before crediting the split.

The CLI flushes progress and findings to stderr as JSON lines. Read stdout
for the verdict. A `progress` event names the stage starting; a `finding`
event describes a refusal. When selectors assign a source unit to different
modules, placement fails. A `duplicate_unit_claim` event lists each competing
claim with its chunk, unit, owner, selector kind, selector index and target
position. Interleaved owners (A, B, A) produce no finding.
Batch findings include the proposal index. A `proposal` event gives that
index, elapsed milliseconds and provisional or rejected status.

### Placement preview

For placement development, pass `--placement-only` before the input arguments. This mode can emit a preview of checked moves with incomplete startup or a weaker proof. Its verdict reports `mode: "placement-only"`. The same mode is available to an explicitly configured preview materialization. [CLI regressions](tests/runtime/certified_startup_test.mjs)

## Standalone ECMAScript deployment

Pass `--deployment deployment.json` with this complete JSON object to check
startup in a fresh realm with selected writable ECMAScript globals.

```json
{ "version": 1, "profile": "standalone-ecmascript" }
```

Every module shares the realm's bindings of `Array`, `String`, `Math`,
`Uint8Array`, `Uint16Array`, `Int32Array` and `Uint32Array`. A lexical binding
shadows the global. Replacing a global changes subsequent reads, while a
saved reference retains its identity. For example, reading `Math.PI` uses
the current `Math` object. Calls still require a modeled implementation;
resolving the global does not guarantee support for every method.
Debundle decodes the source and rereads the emitted files under this same
profile. The default and Window deployments still use ambient observations.

Initially `[].constructor === Array`. Assigning to the global leaves the
prototype link alone. Assigning to `Array.prototype.constructor` changes what
existing arrays inherit. The model supports reading the intrinsic's
`isArray` and `prototype` properties. Assigning to a static method on the
intrinsic stops startup.

A string primitive reads its own UTF-16 indices and `length` first, then
looks up inherited properties on the original realm's live `String.prototype`.
Replacing the global `String` does not redirect those reads. Reading
`"".constructor` stops if it still resolves to the intrinsic String constructor.
The ambient profile can identify that constructor by a separate host handle.
A replacement such as `String.prototype.constructor = 7` remains observable.

This profile assumes a private global record with no global object aliases.
It supplies no Window, replay inputs or other host promises. An unanswered
read such as `globalThis` stops startup. The CLI refuses extra fields,
`--host-promise` (including stable ECMAScript reads), `--browser-empty-import-map`
and `--placement-only` with this profile. Publication requires the usual
all-outcomes proof and a normal startup certificate.

## Pinned Node function source

The default reference realm declines `Function.prototype.toString`. Its result
for a builtin is implementation-defined. To use the base observation checked
by the [isolated Node tests](../integration/library_splits/native_source_test.mjs),
pass `--deployment deployment.json` with the exact record below.

```json
{
  "version": 1,
  "profile": "node-native-source",
  "node": "22.23.5",
  "callee": "%Function.prototype.toString%",
  "receiver": "Object.prototype.hasOwnProperty",
  "source": "function hasOwnProperty() { [native code] }"
}
```

The [dispatcher](../EsmSplit/CoreJS/Runtime/ECMAScript/Function/NativeSource.lean)
answers only an ordinary zero-argument call on those two intrinsic identities.
A same-named function has a different identity. The record adds no binding
observations or permission to compile strings. The example uses
`--host-promise ecmascript` to resolve the original intrinsics. The CLI rejects
a different record or a conflicting `window-startup` or `ecmascript-global`
promise. For a program requiring both native source and string compilation,
see the [isolated Node VM](#isolated-node-vm). Measuring them in separate
runs does not establish that one deployment supports both.

The tests measure the call in separate fresh realms for the original and
emitted entries. They check the own data descriptors and identities again
after evaluation and compare the results. The CLI checks the supplied record
against the pinned observation and reports it in the verdict. It does not run
Node or validate other deployments.

The optional `weakMapSource` field supplies a second measurement in the same
realm. It applies only to the original WeakMap constructor.

```json
{
  "callee": "%Function.prototype.toString%",
  "receiver": "%WeakMap%",
  "arguments": [],
  "source": "function WeakMap() { [native code] }"
}
```

The [machine proof](../EsmSplit/CoreJS/NativeSourceCall.lean) follows the
saved method's heap object through dispatch and reply decoding. Calling the
original method reads no `Symbol.toStringTag` getter. A replacement method
runs its own code. Neither source record supplies a tag observation, and
the tag observations below supply no constructor source.

The record can also include this exact `tagLookup` field.

```json
{
  "receiver": "%WeakMap%",
  "key": "Symbol.toStringTag",
  "prototype": "%Function.prototype%",
  "own": false
}
```

This asserts that the original WeakMap constructor has no own tag and
inherits directly from the realm's Function prototype throughout startup.
The Node tests check the constructor, symbol and prototype chain before
and after evaluation. For `Symbol.toStringTag in WeakMap`, CoreJS checks
the live Function and Object prototypes on every lookup. An inherited
getter counts as present without running. A changed chain stops the check.
The field supplies no answer for a direct symbol read or another receiver.

The optional `definePropertyTag` field records the same kind of observation
for the original `Object.defineProperty` method.

```json
{
  "receiver": "%Object.defineProperty%",
  "key": "Symbol.toStringTag",
  "prototype": "%Function.prototype%",
  "own": false
}
```

The deployment must guarantee this direct prototype link and own descriptor
presence throughout startup. A fresh Node realm has `own: false`. A realm
configured with an own descriptor must report `own: true`, including for
an accessor or a value of `undefined`. This field supplies no property value.
For `Symbol.toStringTag in Object.defineProperty`, the evaluator checks the
current Function and Object prototype links and descriptors without calling
a getter. A direct tag read, a change to the observed host method or a
different prototype chain remains unsupported. The method observation and
the WeakMap observation are independent.

For the original method, a deployment may additionally include
`"ordinaryCallable": true` inside `definePropertyTag`. This asserts that
the receiver is callable, is neither an array nor an arguments object
and is not a proxy. These facts justify the builtin Function tag before
[Object.prototype.toString](https://tc39.es/ecma262/#sec-object.prototype.tostring)
reads `Symbol.toStringTag`. They supply no source text or tag value.
The Node tests check these facts separately from the call result.

For `Object.prototype.toString.call(Object.defineProperty)` the inherited
`call` lookup below must also succeed. CoreJS answers only a zero-argument
invocation with no own or inherited tag descriptor at that point. Even a
getter returning `undefined` can run code. The callable classification
does not authorize skipping that getter or reading the tag directly.

The independent `inheritedCall` field records one other prototype link.

```json
{
  "receiver": "Object.prototype.toString",
  "key": "call",
  "prototype": "%Function.prototype%",
  "own": false,
  "value": "Function.prototype.call"
}
```

The original `Object.prototype.toString` must inherit directly from
`Function.prototype` with no own `call` throughout startup. CoreJS resolves
this read only while the live prototype has the original `call` data
property. Deleting it, replacing it or installing a getter stops the read.
This observation alone does not model the subsequent invocation of
`Object.prototype.toString`.

With `tagLookup`, the optional `weakMapToString` field records the result
of a separate zero-argument call in a realm with no tag descriptor on
the constructor or either prototype.

```json
{
  "callee": "Object.prototype.toString",
  "receiver": "%WeakMap%",
  "arguments": [],
  "result": "[object Function]"
}
```

This supplies the builtin tag before the method reads `Symbol.toStringTag`.
CoreJS rechecks the chain at the call. A descriptor on either prototype
leaves the call to the world, even if a getter would return `undefined`.
A changed parent, another receiver or an extra argument also falls outside
this case. Direct symbol access on the constructor remains unsupported.
The [lookup proof](../EsmSplit/CoreJS/WeakMapTag.lean) and
[dispatch proof](../EsmSplit/CoreJS/WeakMapToString.lean) relate the
guard to the actual inherited read and the ordinary evaluator call.

## Isolated Node VM

Use this separate deployment only when **one fresh Node VM context** supplies
both observations. Its original `Function` constructor must permit string
compilation, and the original source method must return the recorded text
for that realm's own `Object.prototype.hasOwnProperty`.

```json
{
  "version": 1,
  "profile": "node-isolated-vm",
  "node": "22.23.5",
  "codeGeneration": { "strings": true },
  "callee": "%Function.prototype.toString%",
  "receiver": "Object.prototype.hasOwnProperty",
  "source": "function hasOwnProperty() { [native code] }"
}
```

Pass `--deployment vm.json --host-promise ecmascript --host-promise ecmascript-global`.
The record supplies compilation permission. The CLI rejects the reference-only
flags `--reference-string-compilation`, `--reference-fresh-global` and
`--reference-absent-global` with this deployment. Window’s `features.stringCompilation`
applies only to that Window and supplies no Node source observations.
The ordinary `node-native-source` deployment still rejects `ecmascript-global`.

The [Node test](../integration/library_splits/native_source_test.mjs)
checks the own data descriptors and identities in each original and emitted
realm. It calls the observed constructor and checks that the resulting
function returns that realm's global. Another context can return identical
native text while denying string compilation or providing a different global.
The CLI validates the record's shape and values. It cannot authenticate the
VM that supplied it. The deployment must maintain the promised reads, original
identities and compilation policy throughout initialization. Before and after
observations cannot rule out a temporary replacement.

Only the [closed bodies](../EsmSplit/CoreJS/Runtime/ECMAScript/Function/Dynamic.lean)
supported in the isolated reference world can compile. Each source record
covers an ordinary zero-argument call on its own builtin. No source is
supplied for JavaScript functions. The [proof](../checker/Checker/NodeVmSource.lean)
shows that reading any measured source preserves the compilation state for the
next unobserved request, including calls to previously compiled functions.

The [optional Node observations](#pinned-node-function-source) above can be
included when measured in this same VM. For example, the constructor's
`tagLookup` is independent of its `weakMapSource`. Omitting either leaves
that operation unsupported. The base record supplies neither. Declare a
missing binding or property separately only with evidence for that exact read.

For example, check `typeof exports` in the same fresh VM before selecting
`--host-promise typeof-undefined:exports`. A global lexical binding can
shadow an absent property. An inherited getter can throw or have effects.
Check for own and inherited properties before probing the identifier, and
check each loader name independently. The VM supplies no loader observations
by default.

For these explicit type promises the isolated VM also guards the named keys
on `Object.prototype` during startup. Installing even a temporary inherited
property stops the run. This conservative check still applies if a different
binding would hide that property. Writes through the host global itself
remain unsupported. The type promise grants neither a direct binding read
nor a global property read.

Only `node-isolated-vm` accepts the optional `definePropertySource`,
`createSource` and `createTag` records. For `definePropertySource`,
measure the source by applying the realm's original `Function.prototype.toString` to
its own `Object.defineProperty` with no arguments. Verify both identities
through own data descriptors before using the result.

```json
{
  "callee": "%Function.prototype.toString%",
  "receiver": "%Object.defineProperty%",
  "arguments": [],
  "source": "function defineProperty() { [native code] }"
}
```

For the original `Object.create`, measure `createSource` the same way with
receiver `%Object.create%` and source `function create() { [native code] }`.
The separate `createTag` record follows the `definePropertyTag` schema
with receiver `%Object.create%`. It covers only presence of the well-known
tag and, with `ordinaryCallable: true`, the builtin fallback classification.
The fallback still requires a live tag-free chain and the original inherited
`call` method. Neither record supplies a direct symbol read.

For the original `Object` constructor, `objectSource` records the separate
zero-argument observation `function Object() { [native code] }` with receiver
`%Object%`. It supplies no tag or symbol lookup.

The isolated VM accepts `mapTag` and `mapSource` for `%Map%`, and `setTag`
and `setSource` for `%Set%`. Measure each constructor from its own global
data property in the same realm. A source record and a tag record can
each be supplied independently.
For example, `mapSource` records the zero-argument result
`function Map() { [native code] }`. None of these records covers another
constructor. WeakMap retains its existing `tagLookup`, `weakMapToString`
and `weakMapSource` records.

Each source observation follows the original function through aliases. A
replacement with the same name cannot use it. Each method's source and
tag observations are independent. Neither authorizes an
unmeasured key or an additional receiver.

## Window deployment configuration

Pass a versioned JSON file as a leading flag to run the startup check in a configured Window.

```sh
bb run //devinfra/js/debundle -- --deployment deployment.json entry.mjs operations.json out
```

```json
{
  "version": 1,
  "profile": "window",
  "origin": "https://editor.example",
  "devicePixelRatio": 1.25,
  "navigator": {
    "userAgent": "ExampleBrowser/1.0",
    "platform": "Linux x86_64"
  },
  "features": {
    "workerType": "undefined",
    "clipboard": false,
    "topLevel": true,
    "openFilePicker": true
  }
}
```

Only `version` and `profile` are required. `origin` supplies the string read from `location.origin`. `devicePixelRatio` supplies a positive finite number for the viewport scale. `navigator.userAgent` and `navigator.platform` can be supplied independently. `features.workerType` supplies a standard ECMAScript `typeof` result for the ambient `Worker` binding. `features.clipboard` answers `"clipboard" in navigator`. A value of `true` also gives the clipboard a stable object identity. The profile supplies the shared Window startup identities. Omitted optional observations remain unanswered. Unknown fields and mistyped values are refused before publication.

Neither the Window deployment nor `window-startup` supplies a `console` binding or a
`window.console` property. An [unanswered lookup](tests/publication/deployment_test.mjs) stops certified startup
before publication.

For a fully lowered authored placement, a `startup` object also requires a deployment replay before publication. Supply the recorded `now`, `random` (16-digit binary64 hex strings), and `arraySorts` inputs used by the graph. Supply implementation-specific number spellings separately as `numberFormatting` entries with `bits`, `radix`, and `text`. The original and candidate must consume them exactly and complete normally with matching post-drain observations. Optional fields describe the HTML root, application reads and expandos, and the observed browser behavior; they do not select ECMAScript builtins. An expando on `window` is a property of the global object, so `globalThis` and `self` see it too. It must not repeat another fixed Window observation, and no host promise may read it. The dynamic import recorder observes the requested specifier at synchronous startup; loading and evaluating the async module are outside this checkpoint.

The replay is also enforced with `--placement-only --lower-all`. A weaker placement can complete replay in the given deployment. Debundle then runs the candidate as well, within the same time limit as the original, and requires it to complete normally. The preview verdict reports its actual placement strength and never includes `certificateStartup`, even when replay succeeds. The startup witness indexes the exact installed candidate. Debundle checks it against a parse of the staged output before promoting that output. A failed replay leaves the output unpublished. The default `certified-startup` mode still requires `all-outcomes`.

`features.topLevel` supplies the presence and identity of `top`. Use `true` when `top` is the current Window and `false` when it is a distinct Window.

Use `features.windowPresence` for additional Window property presence checks,
for example `{"netscape": false, "ResizeObserver": true}`. These booleans answer
the `in` operator and property reads still use the underlying model. Unknown
properties that were omitted stay unanswered. A negative `in` excludes both
own and inherited values, so that key cannot appear in `startup.windowStrings`.
An undefined read alone is consistent with either presence or absence.

`features.openFilePicker` answers `"showOpenFilePicker" in window`.
`features.clipboard` accepts a boolean for presence of `navigator.clipboard`, or
an object with `available` and optional presence observations for `readText`,
`writeText`, `write`, `item` (on Window), and `toBlob` (on the canvas prototype).
`features.outsideEvent` supplies an undefined `window.event` when the entry runs
outside event dispatch.
`features.stringCompilation` states whether the Window permits
`HostEnsureCanCompileStrings`, for example under its Content Security Policy.
With `"allowed"`, `Function` accepts the same closed bodies as
[`--reference-string-compilation`](#host-promises), and a plain call of
`return this` returns `window`. With `"blocked"`, `Function` throws an
`EvalError` when every argument is a primitive string. Other arguments stop
startup. When the field is omitted, every `Function` call or construction
stops startup.

The optional `dom` object supplies `windowInterfaces` as an array of interface
names and `documentPresence` and `inlineStylePresence` as boolean maps. Set
`nativeReplaceChildren` when the deployment supplies the native
`Element.prototype.replaceChildren` identity. These observations answer
startup probes and property reads through the shared DOM model.

The verdict records the file's settings under `deployment` and identifies this world under `reference.world` and, on certified startup, `certificateStartup.world`. These settings supply the startup witness. Explicit [host promises](#host-promises) govern the scope of the equivalence proof and appear under `hostPromises`.

## Checked state transitions

The fundamental object is a CoreJS state that is already known to preserve the
baseline program semantics. Conceptually, it has this shape:

```text
GraphState {
  layout: CoreJS,
  preservesBaseline: SemanticallyEquivalent(baseline, layout)
}
```

An operation consumes one proven state and can only produce another proven
state (`GraphState.apply`):

```text
apply : GraphState -> Operation -> CheckResult GraphState
```

The checker must establish the preservation result for every accepted
transition. It must refuse an operation that changes a binding, live cell,
effect, loader behavior, or evaluation order in a way the model cannot prove
safe. A later operation cannot repair an earlier accepted state, because an
invalid intermediate state never enters the operation sequence.

The operation log is a replayable construction script. Each step still needs
to be checked against the current state; the log alone is not a proof.

A request file is a nonempty JSON array of operations in execution order:
moves, [startup phases](#startup-phases), [batches](#batches) and [renames](#renaming-bindings). This example
moves source unit 0 into `elements.mjs`.

```json
[
  {
    "source": "entry.mjs",
    "target": "elements.mjs",
    "units": [0],
    "importOrder": [],
    "imports": { "entry.mjs": ["elements.mjs"] }
  }
]
```

Debundle [decodes the entire log](../request/Request/Parse.lean) before
applying any step. Omitting `op` selects `move`. Unknown or misplaced fields
reject the whole log, even with `--keep-going`. For example, a batch declares
`imports` on the batch itself and `importOrder` on a child move. Each phase
also needs `importOrder` alongside `target` and `units`.

With a single input file, the first move names the original entry. Every move selects
units from their current owner and creates a fresh module. Unit numbers always
refer to the original source, starting at zero. The shared parser assigns a
separate ordinal to each declarator in a top-level declaration list.

The [two-move fixture](fixtures/two_moves/) moves unit 0 (`a`) into `a.mjs`,
then moves unit 1 (`b`) from the entry into `b.mjs`. The second move requests
`"importOrder": ["a.mjs"]` because `b` reads `a`. The emitted graph is
`entry.mjs → b.mjs → a.mjs`, and the entry still exports `result = 7`.
Replaying unit 0 from the entry on step two fails because it now belongs to
`a.mjs`. A refusal identifies the failing operation (starting at 1) and
prevents publication of the output directory.

### Startup phases

Use `phases` when an initializer must run at its current point in startup.
In the [factory test](tests/runtime/factory_order_test.mjs), a getter replaces a method
before the wrapper calls it. The call requests the getter's module first
for its effect and the factory module for the wrapper binding.

```json
[
  {
    "op": "phases",
    "source": "entry.mjs",
    "phases": [
      { "target": "factory.mjs", "units": [0, 1, 2, 3], "importOrder": [] },
      { "target": "prepare.mjs", "units": [4], "importOrder": ["factory.mjs"] },
      { "target": "call.mjs", "units": [5], "importOrder": ["prepare.mjs", "factory.mjs"] }
    ],
    "imports": { "entry.mjs": ["call.mjs", "factory.mjs", "prepare.mjs"] }
  }
]
```

The CLI checks `phases` as one [batch](#batches) with an exact startup
order requirement. Each child selects original file ordinals from the same
current owner. Selections may include expression statements without a binding
and need not be contiguous. Declare predecessor and continuation requests
explicitly, including bare imports needed only for their effects. If a
continuation changes the requests of a static importer, supply that importer's
complete new list in `imports`.

The checker compares the startup sequence of source unit IDs before and after
the batch, including units in other modules. Even a legal exchange of two
independent literals fails this check. The refusal reports the first changed
position relative to the last accepted layout. With `--keep-going`, the whole
batch occupies one log position and a refused batch leaves no targets behind.

The usual linking, live export, module location
and emitted-source checks also apply. For ordinary imports and calls, the
original syntax executes in the destination module, with the same lookup,
receiver and argument order.

### Batches

`{"op": "batch", "moves": [<move>, …], "imports": {…}}` applies its moves in order as one
transition. Each move is planned as on its own: its selection, target and
`importOrder` are checked against the layout the earlier moves leave. The
linked graph is checked once, after the last move.
[`GraphState.check`](../checker/Checker/Graph.lean) calls
[`checkMoveNaming`](../checker/Checker/Schedule.lean) for the schedule, then checks
each original module's public cells. Every graph move is checked against the original
program, not the previous state, so a batch has the guarantee of its moves one
at a time: `Preserves` from the original graph to the final layout, in every
world that satisfies the [host profile](#host-promises)'s stable intrinsics
(`GraphState.preservesBaseline`). The separate [common validator](../checker/Checker/Common/Next.lean)
stores a machine certificate. For that case the theorem gives equal machine
checkpoints and program results in every world at every display and budget.
An import-free input with a batch takes the graph route.

**Accepted sets.** A batch checks the final layout. It may pass through a
layout that would be refused on its own, for example when a later move
takes a binding read by the first ([batch test](tests/scheduling/batch_move_test.mjs)).
Moves and batches do not retry by retaining earlier requests. Explicitly
list any request that must survive after its last named use moves
([request order test](tests/bindings/retained_requests_test.mjs)).

**Refusals.** A refused batch is one refusal of its operation, with
`implicated`: the positions (from 1) of the moves that select a unit the
refusal names. A move that cannot be planned is implicated alone. A schedule
refusal names the first pair of units that cannot exchange; an export refusal
names the units that declare or read the changed public names. `implicated` is
absent when the refusal names no moved unit. A refusal reports only the first
failure, and a linked-pivot refusal can turn on units outside the named pair
(`unit 2211 has access to the moved region of unit 2216`), so `implicated` is
a lead, neither minimal nor complete.

**Authored layouts.** Check all owners in one batch. A refused owner
or requested rename blocks publication. To check a smaller split, supply
a complete spec for that split.

### Keep going past refusals

`--keep-going` (before the other arguments, with a raw request file
and an output directory) checks every operation and skips each
refused one. The retained layout must pass the same publication gate to emit an
output. The verdict adds
`accepted` (operation numbers) and `refused`, one
`{"operation", "request", "reason"}` per refusal, with `implicated` for a
[batch](#batches). `request` echoes the request
row, or the converted move for an authored selector spec. Refusals have no codes; `reason`
is the message a strict run prints after `operation N:`.

| Exit | `status`   | Published                                                                        |
| ---- | ---------- | -------------------------------------------------------------------------------- |
| 0    | `accepted` | every operation                                                                  |
| 2    | `partial`  | the accepted operations; `refused` is nonempty                                   |
| 1    | `rejected` | nothing: the input, log or output was refused (`reason`), or every operation was |

**Soundness.** For a fixed initial state and step function,
[`applyKeepGoing_replay`](../checker/Checker/Graph.lean) proves that strict replay of
the reported one-based positions recovers the whole state, including the
levels recorded by the request-file CLI. A refusal leaves that state unchanged.
On the graph path, `GraphState.applyKeepGoing_orderedLinks` recovers the
original and final installed programs' ordered links when the retained layout
has the ordered tag. Equal runs from an initializer exchange alone do not
give that tag. The authored-spec converter has its own loop, described below.

Every check compares the current layout with the original program, never with
an earlier operation. An operation that depends on a skipped one is checked
against the state without it and refused, never reinterpreted. A move from or
a rename in a skipped target refuses because the module does not exist. A move
whose `importOrder` names a skipped target refuses because the order must list
exactly the target's dependencies. The [keep-going test](tests/reporting/keep_going_test.mjs)
compares the output tree with the strict run of the accepted operations.

Reading the input does not depend on which operations are refused. Dependencies
that a request names as a source are lowered rather than read as stand-ins, and
with a single input file the first operation names the entry. A request-file run
therefore equals the strict run without its refused operations when that run
reads the input the same way. For example, the refused operations' sources are
named by other operations or `--lower-all` is set, and operation 1 was accepted.

A move extracts single-name `const` and `let` declarations, function
declarations (including async and generator functions), class declarations,
class expressions bound by `const`, `let` or `var`, and whole top-level
expression statements from an import-free input. A `let` moves
with its writers.

Top-level `var` declarations use the module's mutable binding, initialized to
`undefined` at link time. The initializer writes to that binding when its
declaration runs. A bare `var x;` leaves any previous
write to `x` intact. A move can include a supported initializer such as an
array, a property read, or a call, and must keep writers with their binding.
For an import-free input, the planner still requires one declaring unit per name.
A public `var` can move behind an entry-level `export { name }` list.
The [var fixture](fixtures/var_binding/) exercises early reads, an early
assignment, and a live array shared with the consumer.

Initializers can combine primitive values and module binding reads with unary,
binary, logical, and conditional operators. Calls and property reads, including
optional chains, can be opaque initializers. If every initializer is a literal
or a binding read and the source consists entirely of those declarations, Lean
can accept a change in execution order that preserves every modeled outcome.
See [Uncaught exceptions](#uncaught-exceptions).

When the source contains a computed or opaque initializer, a closure, or
a retained expression, `if`, block, or `try` statement, each move checks
the linked evaluation order. Lean brings each requested unit forward across
its intervening neighbors. It can exchange `const`, `let` and `var`
initializers that write distinct linked cells when each is a primitive literal
or numeric arithmetic on proved numbers. A `var` initializer needs a writable
cell from linking. Each exchange checks the reads in the prefix
where they would execute, then passes the same state to the remaining units.
The [initializer exchange fixture](fixtures/initializer_exchange/) reaches the
same order in one move and in two successive moves. Its Node consumer observes
the same startup call and exported result in both layouts. The
[var exchange fixture](fixtures/var_exchange/) exercises mixed declaration
kinds and a refused early read of a `var` cell.

A function expression can cross a closed primitive initializer in either direction
when each declaration writes its own region. Creating the function captures live
cell addresses, so even a function that will read the other binding can move.
Its object, prototype and any self-binding get the same addresses under its original
unit identity. Calling the function during initialization can read the binding
immediately, as the [eager-call refusal](fixtures/initializer_exchange/eager.mjs) shows.

A **pivot** is a unit the checker moves ahead of a group of other units.
When no such exchange applies, an allocation-only declaration can still
serve as a pivot, even across effectful or opaque units.
Lean proves that it cannot throw where it now runs, so it cannot suppress an
effect the source runs first
([machine allocation budgets](../checker/Checker/Machine/Compose.lean)): its
initializer is made of primitives, binding reads, functions, regular
expressions, literal arithmetic, local unary operators, arrays, object
literals with string keys and classes whose static fields read no binding,
and every binding it reads or writes is initialized at that point. Other
declarations stay in order. Each object and
binding it allocates lives in its statement's own region
([`State.lean`](../EsmSplit/CoreJS/State.lean)), so allocation order does
not change any address. The checker refuses the move if, in the linked state,
any stored pointer reaches that region, for example a hoisted function that
reads the binding. It also refuses if a crossed or earlier unit captures a
binding there, including through an opaque statement's captures. Either could
observe the binding before initialization, where the source throws a
`ReferenceError`. The proof
([schedule check](../checker/Checker/Schedule.lean))
relates normal completions and uncaught exceptions; see
[Uncaught exceptions](#uncaught-exceptions).

A pivot may cross a
nonempty run of `const` or `let` function initializers when every closure
captures a binding in the pivot's region. The checker also proves that both
the pivot and crossed initializers are quiet, complete, local allocations,
that their linked regions are distinct, and that the prefix cannot already
reach those regions. Because the crossed window contains only closure
initializers, it cannot call a closure or hand one to a host before the pivot
initializes the captured binding. The
[deferred capture fixture](fixtures/deferred_capture/) checks a post-initialization
call, the exported live aliases and the function's name and source text; its
controls refuse an earlier call and a host hand-off.

A crossed closure initializer, including `var`, may also capture the pivot in
a deferred body. The checker tries postponing that initializer until after
the crossed window in both schedules. Every temporary move must pass the
ordinary completion and frame checks. The checker then exchanges the pivot
and restores the closure's position. Independent startup effects may remain
between the two initializers. An immediately following declaration that only
copies the closure's binding can move with the closure during the proof. Each
temporary crossing still checks both bindings, including calls and host
hand-offs through the alias. [Crossed capture fixture](fixtures/crossed_capture/)

A previously evaluated class or function initializer may also capture the
pivot in a deferred body. The checker temporarily postpones that initializer
until after the exchange, proves the pivot move, then restores the initializer
to its place in the candidate prefix. If the next declaration is another
deferred class or function that captures the first, the checker may postpone
the pair in order. Each declaration must pass the ordinary completion and
frame checks at every temporary crossing. An intervening call through the class
or function, or handing it to an opaque consumer, can expose the captured
cell and prevent the move. [Prefix capture cases](tests/bindings/capture_group_test.mjs)

The checker can apply the same postponement during a temporary exchange
when its region witness names another observer in the prefix or crossed
window. It checks up to three successive capture witnesses per proof branch.
The leaf exchanges still require the ordinary completion and frame proofs.
[Prefix and crossed capture fixture](fixtures/prefix_and_crossed_capture/)

A hoisted function's declaration step can sit in the crossed window while its
closure already points into the moved region. The checker can omit inert steps
from the frame check: linking installed those closures in both programs, and
the steps leave the running state unchanged. The check still starts from the
full linked heap. A call, alias or hand-off in an executing unit can make the
closure reachable and prevent the move.

The [effect exchange fixture](fixtures/effect_exchange/) keeps an IIFE that
writes a global registry first in the entry, and moves a table, an arrow and a
class past it one at a time. Its consumer observes the same registry, values
and identities.

An initializer may read bindings of other statements, such as an index object
over moved tables. Lean then also protects each read binding's region
([`LinkedPivotRead.lean`](../checker/Checker/LinkedPivotRead.lean)): no
crossed unit may capture a binding there, and the linked state may hold no
pointer into it. Before the moved declaration, only the region's own
allocation-only declaration may touch it. So crossed code cannot write the
read bindings, and the moved initializer reads the same values. Lean also
proves that such a declaration does not throw where it now runs
([machine reads](../checker/Checker/LinkedPivotRead.lean)): its
initializer is made of primitives, binding reads, arrays and string-keyed
object literals, and each binding it reads exists at link time and is
initialized by its own lexical declaration among the units placed earlier.
Otherwise the move is refused (`may read a binding before its
initialization (TDZ)`). The
[index exchange fixture](fixtures/index_exchange/) moves two tables past an
effectful prologue, then the index object over both.

A declaration reading a fixed-key path such as `o.k.j`, or Number arithmetic over bindings, can run
ahead when Lean knows the value in both schedules
([machine projection](../checker/Checker/Machine/Projection.lean)):
`o` holds a record literal with distinct static keys. Each lookup must resolve
to its own data property, and the last lookup must return a primitive literal.
Each intermediate property must hold a fresh record literal with distinct
static keys. The proof substitutes the same value at the same evaluator
depth in both schedules. After a refusal on the original rows, the checker
prepares receiver facts at crossing reads in each order. It can
keep a flat record's primitive fields across an effectful call. It checks
that the binding and new record belong to the same region, then checks a
closed set of regions that excludes them. Each executing unit must stay
inside that set, including code that can run via a capture or host callback.
An unreachable hoisted closure may still capture the binding. A local
initializer can also allocate a method that captures it in an excluded
region when the locality proof shows that only that region changes.
For a class with literal methods, the checker can carry the constructor fact
through steps that preserve its binding and region. A subclass can use the
base constructor's own data `prototype` to prove that heritage lookup runs
without invoking code. The checker verifies that building the subclass only
writes its own excluded region.
For `new Set([o.k])`, the projection checks the own read after the global lookup
and uses the resulting primitive to check whether construction can reach
the record. Under `ecmascript`, the intrinsic constructor can also
preserve prefix facts through its iterator and adder checks.
A getter or a prototype lookup supplies no
own data descriptor. A lexical declaration also needs an allocated binding cell. Every statement
preserves the presence of cells allocated by linking, including across opaque calls.
The proof uses replacements that match by unit identity, syntax and linked
captures. When one schedule cannot establish the same replacement, the
checker uses the original statement in both schedules and checks the move
with the common replacements.
For a single lookup, the checker can also prove the result is `undefined`.
It checks that the fresh record omits the key, that its prototype is the
null-terminated intrinsic root, and that the root lacks the key. The explicit
`object-prototype-own-absent:<key>` promise preserves that last fact through
the crossed prefix. A promise for another key cannot justify the read.
The same receiver facts decide `"key" in record`. A known own primitive
field, including one containing `undefined`, proves presence without a host
promise. A missing field needs the matching prototype-key promise. In
`"key" in record ? a : b`, a primitive literal in the selected branch
suffices. The other branch can contain a throwing call. The projected guard
and result preserve the source evaluator's fuel boundaries.
The
[stable member read fixture](fixtures/stable_member_read/) moves
`chosen = sizes.large` past a host call.

An object or array literal can also include these reads among allocation-only values,
as in `{ fontFamily: FONT_FAMILY.Excalifont, size: 20 }`
or `["plain", variants.large.file]`. The
[nested member read fixture](fixtures/nested_member_read/) moves both kinds of
literal past a host call. The [two-hop member read fixture](fixtures/two_hop_member_read/)
moves a const array reading a nested const record ahead of an allocation-only declaration or a host call.
The [deep member read fixture](fixtures/deep_member_read/) follows three and four
own data descriptors from the same root.

A supported `export default <expression>` stays in its original module and
evaluates once, in the checked statement order. The default import sees the
value produced at that point, including when a referenced variable changes
later. The [snapshot fixture](fixtures/default_expression/entry.mjs) also
exports that variable by name so the consumer can observe both values.

This path supports inline exports and standalone named export lists. A move
must keep assignments with their binding declarations, including assignments
inside nested functions. Retained statements can declare block-local bindings.

Any single-name declaration whose initializer lowers can move, including
`new C()`, calls, object literals that call, function expressions and arrows
with opaque bodies. The initializer runs as one unit of the checked schedule,
so an effectful one moves only together with the units around it that keep
its order, e.g. a contiguous run peeled into a new module; moving it past
another effect is refused (`cannot exchange units`). A destructuring
declaration, with all of its declarators, is likewise one unit: its getter
reads, iterator steps and defaults keep their order, and it exports every name
it binds ([destructuring test](tests/bindings/destructuring_test.mjs)). Other units move
around retained statements under the same schedule checks. The
[retained declaration test](tests/bindings/retained_declaration_test.mjs) covers each kind.

A top-level `switch`, labeled statement or `throw` lowers concretely when it
can. A module-level `if`, `try` or classic `for` with no module-scoped `var`
uses the same path. These statements fall back to a world request where concrete
lowering fails, such as a `switch` with a lexical case declaration. Empty and
`debugger` statements are inert units. Other units
move around each under the same schedule checks. A unit containing a direct
`eval` refuses the module: no lowering sees the cells it reaches. The
[retained statement test](tests/bindings/retained_statement_test.mjs) covers each kind.

Any top-level `if`, block, `try`, loop, `switch`, labeled statement or `throw`
can also move, as one unit of the checked schedule. It moves only where its
order is kept, e.g. with the neighbours around it, and never ahead of an
earlier effect (`cannot exchange units`): a world request or a statement that
may throw cannot run ahead. Each `var` it declares moves with it and is
exported to the units that read it. Modules are strict, so a function declared
in a nested block stays block-scoped. The
[control-flow move test](tests/runtime/control_flow_move_test.mjs) covers each kind.

CoreJS can execute a top-level block with direct `var` declarations whose
targets are identifiers. This includes blocks used as branches of an `if`
or the body of a `for` loop with a `var` header. Each module-scoped
`var` such a statement declares, such as the loop counter of
`for (var i = 0; …)`, is a cell of the module that holds the statement. A
move keeps every writer of those cells with the statement, and other modules
import them as live bindings. The statement can also move as a whole,
together with its writers. If another unit also declares one of its `var`
names, the module allows no moves. The [retained loop fixture](fixtures/retained_var_loop/) keeps a
registration loop in the entry while its input string moves. Its consumer
reads the loop's final counter and sees an entry-local writer advance it.
The same fixture also moves the loop together with that writer. Both
splits require certified startup and run the consumer in Node. The
[opaque `var` fixture](fixtures/opaque_var_blocks/) does the same for `if`
and `try`: it moves an `if` that declares `counter` with its writer, and
keeps an `if` and a `try` that declare `scaled` and `parsed` while their
inputs move. Its consumer checks the live values after each writer runs.

Concrete `for…in` accepts a declared identifier or assigns to an existing
identifier. A loop over an ordinary object can call functions, read accessors
and write properties. The evaluator checks the enumerated keys and prototype
chain before each next key. It stops after a mutation that could change
enumeration, even if the body restored the original shape. A body that exits
the loop executes that exit without another enumeration check.

Direct `eval` and top-level `await` also prevent this construction. Code that
requires the original module location prevents it for a single import-free
input; a graph pins it (see [Dynamic imports](#dynamic-imports-and-importmeta)).

CoreJS strings are UTF-16 code units, so a string literal with an isolated
surrogate, such as the regular-expression source `"[\uD800-\uDBFF]"`, lowers
like any other string. The [lone-surrogate fixture](fixtures/lone_surrogate/)
moves such literals out of their module. Its consumer reads the same code units
and builds the same regular expressions from them in both layouts.

The [mutable-state fixture](fixtures/mutable_state/) moves `let count = 0` and
two writers together. An unchanged consumer increments twice, subtracts three,
and increments again. Its imported live binding and entry-local reader both
observe 0, 1, 2, −1 and 0. Every operation checks that each writer still owns its binding,
including moves that split a module created by an earlier move.

A synchronous arrow can move as a `const` initializer. Its captures can come
from another module and must resolve to the same cells. An ordinary function
declaration with a concrete CoreJS body can also cross other units in the
source because the linker installs it before evaluation. The checker compares
linked states, captured scopes, and public live binding cells. Both the [arrow fixture](fixtures/arrow_closure/)
and the [hoisted function fixture](fixtures/hoisted_function/) call a returned
function after initialization. The hoisted fixture also calls the function
before its declaration in the original source.

A function declaration whose body Lean keeps opaque (async with an `await`
that is not a top-level statement, generator, destructuring parameters, or
syntax outside concrete lowering) uses the same
check, whether it moves or stays. Linking installs it without running the
body, so a move never reorders effects. Lean compares the linked closure: the
body's code identity (original unit and callable site) and the cells it
captures. The output verifier compares the reparsed function syntax with the
original. A binding written by the function must stay with it, and a capture
must reach the same cell through an import; a move that would make the entry
export a binding for the new module is refused. In the
[retained function fixture](fixtures/retained_function/), a retained
`for…in` body reads a moved constant and updates an entry-local counter. The
[opaque function fixture](fixtures/opaque_function/) calls a `for…in`
function before its declaration, then moves it with an async function and a
generator. They read a constant moved with them and one from another module.
A function with a destructuring parameter stays with the counter it writes.
The consumer checks results, `AsyncFunction`/`GeneratorFunction` prototypes,
`name` and `length`.

Lean does not interpret an opaque body. If module evaluation calls a
deferred body, both modeled runs stop with the same unknown result, which
the guarantee does not cover; the Node tests check that
call. A generator whose parameters are plain identifiers is the exception:
calling it runs no code and makes a generator object suspended at its start,
which keeps the callee, receiver and arguments. Resuming it (`next`, `return`
or `throw`) stops.

A `const` object literal whose properties are synchronous methods with literal
string keys can move as one unit. Each method must lower to a concrete CoreJS
body. The [lazy factory fixture](fixtures/lazy_factory/) moves a factory table
and imports it into the entry, where registration, invocation and the cache
remain. Calling a method through the table preserves its receiver. A factory
passed inline to a registration call can move with the call.

A `const` whose initializer only allocates can move: nested array and object
literals with string keys, regular expression literals, primitive literals and
reads of other bindings. The [data tables fixture](fixtures/data_tables/)
moves three tables into one module and an index object that aliases them into
another. Its consumer checks the shared identities, a mutation seen through the
index, and regular expression state. Such a declaration can cross earlier
statements with effects under the rule above.

A class declaration and a class expression bound by `const`, `let` or `var`
move alike: the definition is one unit of the linked schedule. Its heritage,
computed keys, static fields and static blocks run while that unit runs, so a
definition that calls code moves only where its order relative to other
effects is kept. Method, accessor and constructor bodies run later and may use
any lowered syntax, including bodies Lean keeps opaque. Like any binding, the
class must move with its writers. A class without heritage whose definition
only allocates (fixed keys, static initializers under the allocation-only rule
above) can cross earlier effects. A subclass cannot move ahead of its parent
class if the parent stays behind. The
[class definitions test](tests/bindings/class_definitions_test.mjs) runs each shape (a
self-reference through the class's own name, `super`, static fields and
blocks, a heritage call, a computed key) as a declaration and as `const`,
`let` and `var` class expressions.

Each evaluation of a class body allocates one table per private name, so two
evaluations of the same body have distinct brands. A table maps a receiver to
a field, a method or an accessor; reading, writing, compound or logical
assignment and `#x in o` consult it.
Static private elements are installed on the class itself, methods and
accessors before any static field or block runs. The
[private names fixture](fixtures/private_names/) moves classes with instance
and static private fields, methods and accessors, a getter without a setter,
`#x in o` in methods and in a static block, a subclass with a private field that
calls `super`, and a factory evaluating one class body twice. Its consumer
checks brands, counts and the `TypeError` for a foreign receiver or a missing
setter. A class with private names allocates its tables in a call, so it never
runs ahead of an earlier effect. A private method or accessor resolves `super`
from the prototype, or from the class for a static one, like a public method.
The [private super fixture](fixtures/private_super/) moves a subclass whose
private methods and accessors read, call and assign through `super`, after its
parent; its consumer then patches the parent.
The [class fixture](fixtures/classes/) peels the entry front to back. It
moves an error class, then the statement that patches its prototype, then a
class with a static factory and a getter. A subclass that calls `super`
follows its parent, and a subclass of `Error` moves last. The unchanged
consumer checks `instanceof`, `constructor`, statics, accessors and the inner
class-name binding. It also runs the first move alone, with the patch still
in the entry.

Methods, accessors and arrows inside them may read, call and assign
`super.x` and `super[k]`. Concrete CoreJS gives each class and object-literal
method its home object, the prototype for instance members and the class for
static ones. A lookup starts at the home object's current prototype and keeps
`this` as the receiver. An assignment, compound assignment or update finds an
inherited setter or read-only property the same way. Otherwise it writes the
property on `this`, never on the parent. The model stops if the right-hand
side changes the home object's prototype, where V8 and the specification
disagree. A moved class keeps its exact syntax, so its methods keep their
home objects. The [super fixture](fixtures/super_members/) uses `super` in an
instance method, a getter, an arrow, a static method and a static getter,
and assigns through it in a method the entry calls. It moves the parent, then
its patches, then the subclass, and also runs with the subclass left in the
entry. Its consumer then patches the parent's prototype and statics and checks
that the subclass sees the new members.

Constructors, ordinary functions and arrows inside them may read `new.target`.
Construction binds the constructor's newTarget at function entry, a call binds
`undefined`, and an arrow reads its enclosing function's binding. A default or
explicit `super(...)` constructs the parent with the same newTarget. The
[new.target fixture](fixtures/new_target/) moves an `Error` subclass that
resets its prototype from `new.target.prototype`, a function that constructs
itself when called, and a class reading `new.target` from an arrow. Class
fields, static blocks and `super(new.target)` still refuse, and so does a
deferred or opaque body: the world protocol does not carry newTarget.

The [object-literal super fixture](fixtures/object_super/) moves the prototype
object, then an object literal whose methods and nested arrow use `super`,
while the entry keeps the `Object.setPrototypeOf` call. Its consumer borrows a
method onto another receiver, patches the prototype object and replaces the
literal's prototype, and checks that lookups follow the home object.

Each computed class key is evaluated once, in source order, with
ToPropertyKey, while the class is defined; static field initializers run
afterwards, in order. `[Symbol.iterator]` reads the ambient `Symbol` binding
from the world like any other global. When that read returns the intrinsic,
its well-known members follow from ECMA-262 without a further premise
([CoreJS well-known symbols](../model/README.md)). The
[symbol-keys fixture](fixtures/symbol_keys/) moves a data table and an empty
object around a class with a generator `[Symbol.iterator]`, a
`[Symbol.toStringTag]` getter and a static computed field. Its consumer
iterates the class. The class itself moves with the constants its keys read,
never ahead of them. Under `ecmascript`, a base class with methods and
accessors keyed by string literals or the ambient `Symbol.iterator` can also
run ahead when the linked schedule check succeeds. The
[iterator class fixture](fixtures/symbol_keys/advance.mjs) moves the class
ahead of a logging prologue and checks iteration and the method's name.
The [symbol keys test](tests/runtime/symbol_keys_test.mjs) checks refusals when the host
promise is absent and when a local `Symbol` getter supplies the key.

Select a top-level expression statement by its original ordinal in `units`.
The new module evaluates the whole expression, including its receiver, property
lookups, arguments and nested functions. The checker compares the linked
order and captured cells and checks the reparsed statement against its
original syntax. An expression statement lowers concretely under the
declarations' context check, so class methods inside it may use `super`.
Expressions outside concrete CoreJS lowering use the same
opaque unit and checked captures in both programs. The
[expression fixture](fixtures/expression_statements/) moves an ambient call,
a setter invocation and a destructuring assignment; its host records the
getter and setter order in Node. The
[wrapped-classes fixture](fixtures/wrapped_classes/) is a function wrapper
called with a receiver that defines a subclass using `super(...)` and
`super.m()`.

The [registration fixture](fixtures/factory_registration/) moves
`table.build = function (...) { ... }` and `table.register(key, function (...) { ... })`.
Its unchanged consumer checks callback identity, a rebound receiver, and the
entry's call count and cache identity after two requests. Moving the
registration across a change of receiver, or moving the callback away from
a binding it writes, fails before publication.

Individual methods of one object literal share the table's source unit.
Giving an inline function its own export would add an ESM cell and
change the closure's allocation region. The operations guarantee compares
the full CoreJS heap and binding state.

Losing an entry import can change when a provider
evaluates even if another module still imports it. If the first plan fails
and retaining the old entry requests gives a different schedule, the checker
tries that schedule too. A request with no remaining named imports becomes a
side-effect import at its previous position.

## Existing ESM graphs

Pass the original JavaScript entry to the same command for both kinds of input:

```sh
operations consumer.mjs operations.json OUT
```

The [Lean frontend](../native_js/README.md) parses the entry and resolves its
bindings. Debundle follows each `ImportDeclaration` through the linker's
module resolver and parses newly reached files. Side-effect, named and default imports use
paths relative to each importer. These paths must stay inside the entry
directory and name regular `.mjs` or `.js` dependencies. Shared dependencies
are read once. The host must load every file as an ES module in both trees.
For example, run the input and output under a Node package scope with
`"type": "module"`. The command preserves original filenames and emits a
module tree, so package metadata belongs to the deployment. New output
files must end in `.mjs`.

Debundle does not support namespace imports or `export … from` forms
such as `export { current as level } from "./counter.mjs"`. A local export
list can expose an imported binding under a public alias. Here `level`
tracks changes to `current` in the provider:

```js
import { current as counterCell } from "./counter.mjs";
export { counterCell as level };
```

If you replace a named re-export by hand, choose a local name that
neither conflicts with a declaration nor captures an existing reference.
Direct `eval` can also observe the new binding. Preserve the order of
module requests and update unit ordinals in the operation log to account
for the extra statement.

For a graph, a move can name any reachable original module or a module
created earlier in the log. Its units use ordinals in the owner's original
source file, including import and export slots. A statement keeps its ordinal
even if it moves again. A moved declaration can import named or default
bindings directly from the original providers under their original local names. For an input without
imports, the first operation's module is the entry's logical output name. An input that uses `import()` or
`import.meta` must keep its file name.

Each graph move links the complete reachable input and candidate, checks every
original module's public names and live cells, and compares the schedule and
captures of executable units. Publication copies untouched modules verbatim and
reparses the modules it changed. Untouched dependencies enter the graph as
[opaque stand-ins](#untouched-modules-as-opaque-stand-ins). This route requires a local graph with supported bodies
and ordinary static imports.

Import cycles in the input or the output are admitted. The model links and
evaluates them in ECMA-262 order ([module evaluation order](../EsmSplit/CoreJS/Modules/ProgramLink.lean)); the host is assumed to do the
same, with enough stack for the output's [import depth](#import-depth), which
the [cycle fixtures](fixtures/import_cycles/) check against Node.
A move whose cycle would run a read before its binding's initialization is
refused by the schedule check. A new module may read a binding left in an original
module only if that module already exports it.

A batch can preserve initialization order across phases even when an earlier
phase closes over a later phase's binding. In the
[initializer phases fixture](tests/scheduling/initializer_phases_test.mjs), the entry requests
the continuation first. Its dependencies run configuration, context and icon
initializers in order while the continuation is pending on the loader stack.
Requesting the context first with the same ownership changes the schedule and
is refused.

**Facade pattern** (the supported route for back edges). To peel blocks whose
functions read later or private bindings, first move the whole movable body of the original module into a new module (say
`main.mjs`), leaving only its imports and export lists. Then peel from
`main.mjs`: the new module imports from `main.mjs`, whose exports are free, so
the original module gains no export ([fixture](fixtures/import_cycles/facade/)).
Units pinned for `import()` or `import.meta` stay in the original module.

A batch can make a private startup phase while leaving later effects in the
original entry. A private reader imports the live cell from that phase, and
the entry retains its public aliases. The linked schedule still checks early
calls. For example, moving a call that catches a temporal dead zone error
with its initializer preserves their order, while advancing the initializer
alone can suppress the catch. The checked layout keeps a proof of the public
name and cell comparison for every original module.
[Partial facade fixture](fixtures/import_cycles/partial_facade/)

### Untouched modules as opaque stand-ins

For a dependency that no operation names as its source, the frontend reports its imports, export
table, top-level bindings with their `var`/`let`/`const` kinds, hoisted
function declarations, the imports it reads, and its `import()` and
`import.meta` uses. In placement-only mode Lean defaults to building the module as one opaque unit
([`StandIn.lean`](../EsmSplit/CoreJS/StandIn.lean)): linking gives it cells
for its bindings and opaque function objects for its declarations, and the
world interprets the whole module body when the unit runs and every call of
its functions. The move, frame and export checks run unchanged on the program
that contains it, so the stand-in only needs to stand for the module, not to
be checked line by line. Publication copies it byte for byte, and the output
check compares those bytes with the input instead of reparsing it.
For declaration-only providers of esbuild's public-field helper, the frontend
supplies the resolved syntax. Lean follows the exported wrapper's call to its
module-local writer and the writer's call to the binding initialized from
`Object.defineProperty`. It lowers those three initializers from their source.
Each other declaration, including initialization of the dynamic require shim,
runs in source order as a separate opaque unit with its own captured cells.
The captured member is read from the current world. A present field key can
therefore call user code or throw. If the bindings or syntax fail the check,
the whole module uses its ordinary opaque stand-in.
[Field helper and cache regression](tests/runtime/bounds_cache_write_test.mjs) · [Alias and callback writes](tests/bindings/field_alias_test.mjs)

Debundle collects typed stand-in summaries in Lean. The resolver refuses
direct `eval` in stand-in modules. `--lower-all` lowers every module instead.

An ordered layout relates the two installed CoreJS programs, including
any stand-ins. In the [BigInt example](tests/publication/static_graph_test.mjs), the placement
check reports `all-outcomes` for a move that keeps the provider first. The
reference world stops at that provider before the moved unit runs. The
[ordered graph test](../checker/Checker/Test/MoveTest.lean) checks that both installations
contain the opaque provider and that deployment startup refuses the graph.
Certified mode and `--placement-only --lower-all` both reject the BigInt
literal during decoding.

**Premise (stand-ins).** The JavaScript evaluation of an untouched module,
including later calls of its functions, is one of the behaviors a world can
produce through its stand-in: it reads and writes only the stand-in's
bindings, its imports, and objects reachable from them or handed to the world.
This widens the delegation premise
that every opaque unit already relies on (see the opaque unit notes above)
from one statement to one module. It replaces trust in the lowering of those
modules; the guarantee still covers every world. A move whose proof needs an
untouched module's concrete values, for example to run an initializer that
reads one of its bindings ahead of an effect, can be refused where the
lowered module would have allowed it.

Revisit: the premise could be replaced by frame checks quantified over any
prefix heap that keeps the region discipline, so that the proof would not
depend on how the world models the module.

### Dynamic imports and `import.meta`

`import("<relative path>")` without options lowers to a request for the
module path the specifier resolves to from the unit's module. It allocates a
pending Promise and hands the world the path; no load or reaction job runs.

A top-level unit whose only such syntax is these requests, anywhere inside it,
lowers concretely and can move, also to another directory. The emitter
rewrites each specifier so it resolves to the same module path from the new
module, including inside a function or class printed from its source. The
reparsed output must lower to the same requests, and its syntax must match
the original's with each specifier read as the path it requests.

By default a unit that passes `import.meta.url` to `new URL` stays in its source module,
including when the call is inside a function. JavaScript evaluates the base
argument even for an absolute URL. A replacement constructor can observe the
module filename, and module code can assign to `import.meta.url` before the read.
See [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew) and
[Meta Properties](https://tc39.es/ecma262/#sec-meta-properties).

With `--equivalence-only --static-import-meta-resolve`, a direct
`import.meta.url` read can move. For example, moving a function from
`entry.mjs` to `lib/setup.mjs` changes the read to
`import.meta.resolve("../entry.mjs")`. This preserves the base argument even
if a replacement URL constructor inspects it. The checker requires every
metadata use in the source module to be a direct, nonoptional, read-only
`.url` access. It checks the relative path and reparses the emitted call as
the original module's URL observation, with the same machine budget.

The flag asserts a deployment contract, recorded as
`staticImportMetaResolve: true` in the verdict. Use it only when:

- Original and emitted trees have the same canonical base URL. Each original
  path keeps its exact effective URL. There are no redirects, query strings,
  fragments, import maps or custom loaders.
- Native `import.meta.resolve` synchronously returns the canonical URL for
  each generated relative request without throwing or producing side effects.

The checker verifies paths within the tree. It cannot check the server's
mapping of paths to URLs or the runtime's resolver implementation.

`--browser-empty-import-map` lets a unit move with an option-free literal bare
request such as `import("@fixture/diagram")`. Use it for a native browser whose
effective import map has no entries, including scoped entries, whenever the
request runs. The checker admits ASCII letters, digits and `@` at the start of
the specifier and also `-`, `_`, `.`, and `/` after the first character. The
emitter keeps the literal. Lean lowers the request to a referrer-independent
stop, and the verdict records `browserEmptyImportMap: true`. That stop marks
the end of modeled execution if initialization reaches the request. Chromium
exercises the rejected promise and a scoped map that instead resolves only
the relocated call. Browser-specific error stacks remain outside the model.

Under the [`import-meta-absent-env`](#host-promises) premise, an
`import.meta.env` read does not pin its unit either.

Any other unit that contains `import()` or `import.meta` is pinned: it stays
in its original module, and a move that selects it is refused. This holds for
a graph member and for an import-free input. It lowers as an opaque unit with
checked captures. When that refuses its method context (`super`, `new.target`,
private names), it lowers concretely, with `import.meta.url` as the pinned
module's URL, an uninspectable host value. Computed `import(expr)` and other
`import.meta` reads keep such a unit refused.

Other units move around a pinned unit under the usual schedule checks, which
treat it as an effect. A target path must not already exist beside the input,
and must not be the target of a relative string-literal `import()` in the
input. The output tree omits lazily loaded files; the deployment serves them
unchanged beside it.

The proof does not model module loading. Lean checks these facts:

- Every pinned unit is in the module with its original path, and the reparsed
  output has the same syntax and captures.
- Every moved `import()` requests the same module path or uses an unchanged
  bare specifier under `--browser-empty-import-map`.
- Every original module's public names resolve to the same live cells, as for
  any move.
- Each move preserves normal completion of the static graph, including the
  final state, and every uncaught exception (see
  [Uncaught exceptions](#uncaught-exceptions)). The graph has no top-level
  `await`.

These are premises:

- The deployment serves the output tree at the input's base URL, with the
  input directory's other files unchanged. Pinned units therefore resolve
  relative requests and read `import.meta` identically.
- No runtime request names a path missing from the original deployment where
  the split creates a file. Lean checks this only for relative literal requests
  in the graph; computed requests, absolute or bare specifiers, and requests
  from lazily loaded files rely on it.
- ECMA-262 evaluates a dynamic import target in a promise job
  (`ContinueDynamicImport`). Without top-level `await` the static graph
  finishes evaluating first, so a lazily loaded module only sees the final
  state. It reaches the graph through original paths and public names.
- The host's module loading, fetch timing and failures behave the same in both
  deployments.
- A moved function's source text (`Function.prototype.toString`) shows its
  rewritten specifiers.

The [dynamic import fixture](fixtures/dynamic_import/) moves a counter with its
writer, a table and a trailing constant out of an entry. The entry keeps an
arrow that loads a lazy module, an async function that awaits `import()`, a
loader with a computed specifier and an `import.meta.url` reader. The lazy
module imports the entry's exports by name. The consumer checks the same
identities, the live counter before and after an update, the module's own
filename and a failing request, in both trees. A further move takes the arrow
and the async function into `loaders/load.mjs`, which requests `../lazy.mjs`.
Moving the computed loader or the `import.meta.url` reader, or into a path that
the lazy module occupies, is refused.

The [dynamic import request fixture](fixtures/dynamic_import_request/) has a
subclass whose method calls `super` and builds an arrow that requests a
sibling, beside a `new URL("/static/x.js", import.meta.url)` reader. Two moves
peel the parent class and a constant out of the import-free module. A graph
entry's subclass requests the sibling directly from a method; a constant moves
out of the entry, and the subclass moves into `widgets/widget.mjs`. Both trees
give the same names, request results and URL.

The [module URL fixture](fixtures/module_url/) moves a constant beside eager
and deferred URL reads. A replacement `URL` constructor observes the original
module filename in both trees. Moving any reader is refused.

### Optional chains

CoreJS evaluates ordinary and optional property accesses and calls in source order.
In `obj?.[key()]?.(arg()).value`, a nullish `obj` skips both functions. A nullish
method skips `arg()` and `.value`. Otherwise the getter and the call both receive
`obj` as `this`. Parentheses end the short circuit and preserve a selected method's
receiver: `(obj?.method)(arg())` evaluates the argument even when `obj` is nullish,
then throws when it tries to call `undefined`.
The evaluator follows ECMA-262's [ChainEvaluation](https://tc39.es/ecma262/#sec-optional-chains-runtime-semantics-chainevaluation),
[GetValue](https://tc39.es/ecma262/#sec-getvalue), [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall)
and [GetThisValue](https://tc39.es/ecma262/#sec-getthisvalue).

### Tagged templates

Each tagged template site reads its own template object (ECMA-262
`GetTemplateObject`): a frozen array of cooked strings, `undefined` for an
invalid escape, with a frozen `raw` array. The site's binding is named by its
original unit and lexical position, so a move keeps it. For the proof, Lean
links both layouts with a model-only provider that allocates one object per
site before any module runs: the entry imports it first. The emitted files keep
the tag syntax. Creating the objects early is unobservable wherever the
provider runs: each one is fresh and frozen, and nothing reaches it before its
site is evaluated. An
import-free input with a tagged template takes the graph route, which installs
that provider. Cooked or raw text with an isolated UTF-16 surrogate and an
optional-chain tag are refused. The
[tagged template fixture](fixtures/tagged_templates/) moves sites and checks
per-site identity, raw and cooked strings and a member tag's receiver.

The [graph fixture](fixtures/static_graph/) extracts a private increment
function from a counter provider, moves two functions from its API importer,
then splits the new API module. Both original files contribute unit 0. The
extracted API helper calls the counter through an aliased import. The
consumer and API both import the same startup dependency. The unchanged consumer observes
the counter at 0, 3 and 6 and records startup order.

The [initializer graph fixture](fixtures/graph_exchange/) moves one arithmetic
initializer across two others. The same operation works on the provider alone
and on its importing entry. Lean checks each crossing in the full linked
schedule, including the modules that execute before the provider.

## Moves from authored selector ownership

Your YAML fixes which code belongs in which module. Debundle matches it
against the original chunks and checks that split. If a pattern matches
two functions, narrow the pattern or pin a public export. Debundle
cannot choose the function that would make the move easier to prove.
See [placement scope](../SPEC.md#placement-planning-is-out-of-scope).

For a complete split, run:

```sh
debundle --spec-config spec/config.yaml --modules-root spec/modules \
  --chunk main=main.js --chunk editor=editor.js main.js OUT
```

The config provides `module_roots` and per-chunk `import_order`; `--chunk`
binds those chunk IDs to files relative to the entry. The Lean spec reader
accepts the YAML forms used by the current specs and rejects unsupported forms.
Selectors that cannot be resolved refuse the run before any output is
published. Authored selectors reject `--exclude`, `--sequential`, and
`--keep-going`. Regex selectors support the syntax used by the current specs;
other regex constructs are rejected.

Use a public ESM name to pin a declaration whose local spelling is minified.
For example, given `export { a as median }`, this selector claims `a` and
uses `median` as its readable name:

```yaml
members:
  - selector: { export: median }
```

The lookup uses the original chunk's export table. A missing export fails
even if a private binding has that name. To change the readable name, set
`name` beside `selector`. Select only one alias per local binding. The same
declaration, ownership and coverage checks apply as for `selector.binding`.

To select a private helper by its use in a particular public factory,
end a `bindings` pattern with a local export list:

```yaml
source_matches:
  - match: "function plain() { return apply(arg); } export {plain as second};"
    bindings: [arg]
```

Here `second` is the public name in the input chunk. The template declares
`plain`; renaming it consistently has no effect. The clause constrains the
matched declaration without claiming it or requiring an adjacent export
statement in the input. If `arg` itself is public, use an export selector.

Earlier versions ignored the specifiers in export lists. Omit the list for
an unconstrained match. Only a nonempty trailing list of local declarations
is supported. Missing or conflicting anchors, re-exports, and export lists
in `claim_statement` patterns are rejected.

Use lowercase owner paths for portability. The YAML reader lowercases ASCII
letters in owner paths, including `import_order` and `imports`. For example,
`Core/Base.yaml` under a module root for chunk `main` defines `core/base`.
The emitted file is
`main/core/base.mjs`; a sibling owner `view/widget` imports it as
`../core/base.mjs`. Two files in the same chunk cannot define both
`Core/Base` and `core/base`, even on a case-sensitive filesystem.

With `unassigned_mode: {main: {kind: catchall_file, target: rest}}`, list
`rest` in `main`'s `import_order` when it receives units. The target defaults
to `residual/unhandled`. Give it a YAML file with at least an `imports:` row.
After resolving explicit claims, Debundle assigns the remaining executable
units to that target. Imports and export lists stay in the entry. For example,
a reader that uses private bindings can import them from `rest` without adding
those names to the entry's public exports.

If a module must run between two groups of unclaimed units, name and
select each group separately. Debundle rejects `split_intervals: true`.
A private helper needing a separate file must have its own authored owner
and requests.

`inline_in_entry` leaves unclaimed units in the entry. In either mode, excluding
an owner or skipping a refused move leaves its units in the original chunk.
A catchall move faces the same location, linking and schedule checks as any
other move.

`per_atomic_group` and `coarse_atomic_groups` are accepted only when no
executable units need routing. Debundle rejects the first unclaimed unit
even in a chunk with no selector files. It checks claims before exclusions
or retries. Each `complete_partial_atomic_groups_for` path must name an
authored module in that chunk.

In a [binding guard](../docs/selectors.md#syntactic-holes) such as
`AST_CONTAINS_BINDING(value)`, Debundle checks the resolved reference in
the source chunk. Given `const a = 5` selected as `value`, `() => a` captures
that binding. The parameter in `a => a` shadows it, so the guard fails there.
This applies to expression and statement-list guards. Ordinary template
identifiers still use the existing alpha-renaming rules.

`Resolved.lean` converts each placement produced by the authored selector
resolver before a move runs:

- **Moves.** One move per owner, in `import_order`, from the chunk to
  `<chunk dir>/<chunk ID>/<owner>.mjs`. Debundle rejects a nonempty
  `imports:` list for an owner with no assigned units
  because there is no output module to carry those requests.
- **Steps.** One atomic step per chunk, including a chunk with only a
  request list. A subset of the owners would require a different entry row.
- **Import lists.** Each move [declares](#import-order) its target's import
  list. The authored `imports:` list is used as written: `module:` entries
  name targets of the same chunk, and `chunk:` entries name the module bound
  by `--chunk`. An entry with both keys names a generated module of that
  chunk, relative to its bound source directory. The config's `chunk_imports:`
  must give the ordered requests of the entry and each authored chunk.
  Every emitted owner needs `imports:`, even when empty. Write `[]` for
  no requests. `import_order` lists owners; it supplies no requests.

A different order can change
which initializer runs first, even if it names the same modules.

For example, suppose `root` installs a getter that reads `external`, and both
registrations close over bindings initialized later in the catchall `body`.
To run the registrations first, enter the cycle through `body`:

```yaml
unassigned_mode: { main: { kind: catchall_file, target: body } }
import_order: { main: [helper, root, external, body] }
chunk_imports:
  main: [{ module: body }, { module: helper }, { module: root }, { module: external }]
```

In the [two-getter example](tests/selectors/authored_spec_test.mjs), set each module's
`imports:` list using `{module: name}` entries. Give `body` the order
`external, root`; give `external` the order `helper, root, body`; and give
`root` the order `helper, external, body`. Traversal starts at `body`, visits
`external`, runs `helper`, then follows the side-effect import of `root`.
The getter captures the live bindings without reading them, so `root` can
finish before `external` and finally `body`. Dropping the side-effect import
or reversing the visits from `body` would run `external` first. The checker
refuses that swap because the second registration may throw.

The steps form one [batch](#batches). On failure, inspect the verdict's
`batchCheck`, `batchMoves` and `refusal` fields.

An authored list is never repaired. A list that omits a dependency, names an
owner that did not move, or repeats an entry is refused
([Import order](#import-order)).

### Disambiguate a selector by its use site

Suppose `main.js` contains
`const a=x=>x+1,b=x=>x-1;const c={up:a,down:b};export{c};`
and you want to move the function exposed as `down`.

In `spec/modules/main/counter.yaml`, the match `const decrement = x => EXPR;` with
`bindings: [decrement]` fits both functions. The CLI rejects the spec and
reports these `selectorFailure.outcomes[0].outcome.candidates`:

```json
[
  { "binding": "a", "body_index": 0 },
  { "binding": "b", "body_index": 0 }
]
```

The zero-based `body_index` points to the same statement for both candidates.
Look for uses of `a` and `b` in the input. The property `down:b` tells you which
function to [claim by its use site](../docs/selectors.md#pinning-by-use-site):

```yaml
source_matches:
  - match: "const api = { ANYTHING, down: decrement, ANYTHING };"
    bindings: [decrement]
```

Rerun the same command and find `counter` in `moves[]`. Its `members` map is
`{"1":{"b":"decrement"}}`: the selector claims `b` and leaves `c` in the entry.
The key `"1"` is the source unit of `b`, the second declarator in statement 0.

### No back edges

The recovery policy (2026-12-04) calls for no imports from a moved owner
back into its chunk. Such a dependency misstates the original module DAG:
bundlers emit dependencies first, and nothing imports from the entry.
Import cycles between moved owners are separate: a read of a later owner
puts both in one run.

The checker preserves the chunk's public names and live cells. It refuses
to expose a private binding, but a read through an existing export can pass
the linked schedule check. **An accepted split can therefore contain a physical
back edge.** In the [closure test](tests/bindings/closure_test.mjs), moving `mul` leaves
`main/multiply.mjs` importing `scale` from `../entry.mjs` when the entry
already exports `scale`. The function reads it only after startup. Moving
`scale` with `mul` removes the import even when `scale` is private. To check
the recovery policy, inspect the generated imports independently of the
startup certificate.

A refusal caused by such a read (the chunk would gain an export) carries
`missingDependencies`, one row per binding and reading module:

| Field                                        | Meaning                                                                    |
| -------------------------------------------- | -------------------------------------------------------------------------- |
| `readerModule`, `readerChunk`, `readerOwner` | the moved module that reads the binding, and its owner                     |
| `readerUnits`                                | its units that read it                                                     |
| `binding`, `readable`                        | source spelling; the authored member name, when the declaring unit has one |
| `chunk`, `module`, `declaringUnit`           | where the binding stays: chunk ID, module path and unit ordinal            |
| `status`, `owner`                            | why it stays (below)                                                       |

| `status`    | The declaring unit                                  |
| ----------- | --------------------------------------------------- |
| `unclaimed` | has no owner: a spec gap                            |
| `owned`     | belongs to an `owner` already in the checked layout |

`reason` starts with one sentence per reading owner, then the checker's own
message in parentheses. Rows without a resolved chunk (request files) carry
only `module`, `publicName`, `binding`, `declaringUnits` and `readers`. All of
this is diagnostics: it is computed after the refusal and never changes it.

Every operation refusal also has a machine-readable `primaryCause`: `unclaimed`
for a spec gap, `owned-dependency` for a selected provider, and `direct`
when no dependency row explains the refusal. The schedule evidence is reported
separately when a linked-schedule check also refused.

An operation refused at the public export check has
`refusal.blocker: "export-mismatch"`: the public names or linked cells
differ, even if current values coincide. A failed schedule check gives
`refusal.blocker: "schedule-proof"`. This is a missing proof; it does
not establish that JavaScript would behave differently. Other refusals
can omit the field.

When the linked schedule checker refuses, `scheduleFailure` retains its
`obligation`, any named `movedUnits` and `crossedUnits` with source and
candidate module positions (zero based), and the exact exchange refusal. The
`reason` names the pair that stopped the last comparison tried, which can be a
later pair than the exact one. If one of the two reads a global as its first
action and crosses another unit that does the same, the `reason` names those
two units and the globals instead. If that pair's later unit may throw, the refusal
carries `obligationCode: structural_initializer_may_throw_ahead` and the
unit's linked ID in `pivotUnit`. For a recognized ordinary enum, `missingHostPromises` lists the missing prototype-key premises for its fresh-allocation rule. The linked cell and crossed-window checks still apply. A `regionWitness` records the protected region, its declaring `unit` when the
region belongs to one, and the `pivotUnit` that would move. Its `subject`
identifies the pivot's allocation and known bindings, or the specific binding
the pivot reads. Binding addresses carry their region and index. A
`window-scope` cause gives the accessing unit's position in that check
(`already-evaluated` or `would-be-crossed`) and whether it captures a node or
runs in the protected region. A `linked-state` cause can follow an actual path
from a window capture, a record, or a host-held object into the protected
region. Closure steps identify the capture by name or opaque capture slot
when available. The frame check treats a captured binding as available to
the unit, including when the capture is only used inside a deferred body.

For an order refusal, find the affected statements in `namedUnits` using
[`source.range`](#certified-startup). Follow each `candidate.module` through
`scheduleFailure.candidateOrder` by its `firstImporter` back to the entry
(`null`). Rows list modules on these routes in candidate evaluation order.
Each module's `position` counts from zero in the full evaluation order.
`requests` shows only imports between these modules, with each `index`
counting from zero in the importer's full request list.

In the [indirect cycle](tests/scheduling/lazy_cycles_test.mjs), the entry requests `result.mjs`
before `b.mjs` and `a.mjs`. If `result.mjs` requests `a.mjs` first, the walk
enters `a.mjs` and then `b.mjs`, so `b.mjs` runs first. Inspect the
[import order](#import-order) of `result.mjs`. The entry's later requests
reach modules already visited. This is the proposed schedule, and a throw
could stop execution before those modules run.

### Renaming moved members

With renames on, each accepted move's `members` entry becomes a
[rename](#renaming-bindings) of the source binding in the move's target to its
readable name. A member already spelled that way needs none. Renames are
numbered after the last move, in move order, one number per move even when
the moves were checked as one batch. Renames commute with moves, so
this equals renaming after each owner's move. A refused move's members are not
renamed. Accepted renames appear in the verdict's `renames`.

Renames default to off. With `--renames=on`, a collision or other
refusal stops the whole run. Even a valid prefix of aliases cannot publish.

For a [direct name selector](../checker/Checker/Selector/Resolution.lean), the checker
looks up the original spelling in the split source declarations. It requires
one source ordinal, the requested owner and the requested alias at that row.
For example, swapping two equal-valued declarators must swap their ordinals
even though the program returns the same result. For a structural selector,
the checker compares the authored targets with the matcher's decisions and
checks each decision against the placement table. The proof assumes the
matcher generated the right candidates.

For `claim_statement: true`, the final matched statement must be a single
anonymous source unit, even when the pattern ends in `STMT;`. The resolver
and the graph check both reject declaration targets. Use `bindings` to
select declarators, or keep the declaration as context before the statement
you want to move.

[Coverage](../checker/Checker/Selector/Coverage.lean) accounts for each requested
owner in each input chunk. Every group must move. [Publication](../checker/Checker/Selector/Readback.lean)
checks the selections against the resolved owners and the moves actually
applied to the graph. The [CLI tests](tests/selectors/selector_resolution_test.mjs)
load the emitted entry and each selected module in Node.

## Sequential placement

At each step Lean derives the cumulative placement from the current graph,
checks it against the original program, and proves that the current and
next programs agree on normal completion and uncaught exceptions. Only the final graph is
emitted.

The [computed-initializer fixture](fixtures/computed_initializer/) moves
`const scale = 6` into `base.mjs` and `const answer = scale * 7` into
`calc.mjs`. The second move requests `"importOrder": ["base.mjs"]`. The
entry imports `answer` from `calc.mjs`, calls `report(42)` once, and exports
`result = 42`.

The [initializer-exchange fixture](fixtures/initializer_exchange/) first moves
`scale` into a new module. It then extracts `const code = 1` so it runs before
`const answer = scale * 7`. The entry still calls `report(42, 1)` once and
exports `result = 43`.

The [computed-keys fixture](fixtures/computed_keys/) moves
`var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: "six", [null]: true }`
ahead of `report("sizes")`. A computed key may be a primitive literal,
literal arithmetic, or a read of a binding that holds a primitive other than a
symbol: as linked, or from its declarer's literal initializer. `ToPropertyKey`
on an object runs user code, so a key binding holding an object is refused.
Key reads count as reads, so the crossed units cannot write them.
The linked projection also handles a computed key whose own record property
has a known string value. Its proof preserves the cost of evaluating the read
and the order of the property's key evaluation and value evaluation.

The [opaque-initializer fixture](fixtures/opaque_initializer/) extracts a call
to `registry.make(seed)` and a read of `registry.current`. The host records
the method lookup, receiver, argument and getter order. A retained block
observes the two exports referencing the object allocated by the factory.

A move that extracts `export const first = …` and `export const second = …`
together with `first.current = first` can be refused when the generated entry
cannot resolve both public names to their original cells. Declaring `first`
and `second` locally and writing `export { first, second }` gives the checker
an export list to keep in the entry.

The [named-export fixture](fixtures/named_exports/) moves a closure with two
public aliases. The unchanged consumer calls both and checks their identity. The entry imports the helper and publishes each alias from the
same binding. Export lists occupy original source ordinals, including empty
lists and lists before their declarations. Move requests select executable
units. Every move checks the original public names and their live cells.

If the entry imports the new module and the new module imports a captured
binding from the entry, the move creates a cycle. A cyclic plan can pass if,
for example, the entry already exports the binding a moved function captures. A refused one reports
`move would create an import cycle between <importer> and <provider>` ahead of
the failed check.

The [simple move fixture](fixtures/simple_move/) pairs an entry module with the
operation that moves its first declaration, `helper`, into `elements.mjs`.
Run the file-to-file command from the repository root. Give it the original
JavaScript, the operation file, and a fresh output directory.

```sh
p=devinfra/js/debundle
fixture="$PWD/$p/cli/fixtures/simple_move"
bb run "//$p:debundle" -- "$fixture/entry.mjs" "$fixture/operation.json" "$PWD/split-output"
```

Lean constructs the output module graph. Its source-unit assignments and
import/export bindings drive the shared ESTree printer. The command reparses
the staged modules and checks that they lower to the constructed CoreJS graph
before publishing the output directory. The two-argument form checks an
annotated ESTree file and an operation file and prints the verdict.

The Node tests run the file-to-file command on checked-in JavaScript and moves.
The [retained-call fixture](fixtures/retained_log/) moves `count` and `peer`
to a new module while the entry still runs `console.log("count", peer)` and
exports `result`. The test compares original and split modules in fresh Node
processes. It checks stdout and exports with Node’s usual console and checks
lookup order, receiver, arguments, and the exception with a replacement logger.

The checker gives each opaque unit a stable identity from its source
ordinal and records the module bindings it captures. The output check reparses
the emitted unit, compares its syntax and scope annotations with the
original, and checks its captures against the constructed module graph. In
CoreJS the same world interprets the unit on both sides of the move. It
receives the declaration's own cell as well as any captures. A world can read
captured cells, initialize the declaration, return, or throw and stop module
evaluation. The indexed linking proof covers each outcome for every modeled
world. JavaScript's internal evaluation of the unit is delegated to that world.

The [computed-call fixture](fixtures/computed_call/) moves `const n = 7`
and retains `foo[key()](n); export const result = n;`. The Node tests observe
the receiver lookup, key call, method getter, receiver identity, argument, and
final export. A throwing `key()` stops both programs before the getter runs.
The [ambient-call fixture](fixtures/ambient_call/) exercises
`foo.bar(1234, xyzzy)` with both names supplied, with the receiver missing,
and with the argument missing.

The reference world stops at the first lookup of `console` or `foo`.
The [tests](tests/bindings/retained_entry_test.mjs) require that refusal and an absent
output directory before running those Node comparisons on a placement preview.

The [retained control fixture](fixtures/retained_control/) moves a constant
into a new module while the entry keeps an `if`, a block, and a `try` statement.
A callback registered in the branch still reads the extracted binding. The
block and catch clause each write to a shadowing local of the same name.
Here the CLI certifies startup. The original and emitted entries record
`2` in the block, `5` in the catch, then `7` in both the finalizer and
the callback. The [lexical block tests](tests/bindings/lexical_block_test.mjs) also
check the early read of an uninitialized local. Nested `var` declarations
and block functions still stop in these examples. In particular,
`catch (x) { var x = 5; }` declares a module binding but writes to the
catch parameter.

The [refusal fixture](fixtures/hoisted_throw/) prints before evaluating
`const broken = broken`. Extracting that initializer into the new module would
throw before the log. The checker reports the changed source order and leaves
the output path absent.

```sh
bbr test //devinfra/js/debundle/checker:all
```

Add a fixture pair when a new operation capability has an observable behavior
worth exercising in Node. Use focused checker tests for variations of the same
rule.

The state may eventually carry the correspondence facts that later operations
need, including public exports, live cells, observable effects, loaders, and
module evaluation facts. These facts are part of the proof state rather than
an implicit assumption of the operation implementation.

## Uncaught exceptions

Every accepted move preserves both kinds of outcome ([`Equivalent .endings`](../EsmSplit/CoreJS/Equivalence/SuspendingEquivalence.lean)), and the
guarantee composes across chained moves:

- **Normal completion.** In each modeled host, if either program finishes
  normally, the other finishes with the same final state, including output and
  host effects.
- **Uncaught exceptions.** If either program lets an exception escape module
  evaluation, the other lets the same thrown value escape, with the same output
  and host effects at that point. The heap the host can reach then is the same:
  every object and binding reachable from the thrown value or from objects
  already handed to the host (`View`).
- **Stops**, at level `up-to-stop` or `all-outcomes`. A run that reaches code the model
  does not define ends `unknown`. If either program stops, the other stops with
  the same output, host effects and heap reachable from handed objects
  (`StopEquivalent`). Nothing after a stop is modeled, so nothing after it is
  claimed. `Preserves` alone says nothing about runs that stop.

The verdict's `guarantee` names what the published output's check established
against the original (`Strength`); `guarantees` lists it per accepted move or batch:

| Level          | Established                                                   | Rule                                                  |
| -------------- | ------------------------------------------------------------- | ----------------------------------------------------- |
| `all-outcomes` | equal runs at every bound and in every world, states included | exact order or exact exchanges                        |
| `up-to-stop`   | `Preserves` and `StopEquivalent`                              | linked pivot moves and capture-group rotations        |
| `endings`      | `Preserves` only                                              | a rotation whose units are not all proven to complete |

Two moves can both establish `all-outcomes` and give Lean clients different
evidence. In the [linked schedule test](../checker/Checker/Graph/Test/TraceTest.lean),
moving an inert `var` declaration past two initializers keeps the executable
order. The checker returns `OrderedLinks` for the original and split programs,
even when exchanges are allowed. Reversing the two independent initializers
requires an exact exchange. It proves equal runs without preserving order.

With exchanges disabled, the same reversal fails at executable position 0.
The checker's `scheduleDifference` identifies the two unit IDs. Restoring
the original order and importing the other provider's cell as `a` gives a
binding mismatch at position 2, even though both cells hold `7`. These
positions count only executable units, starting at zero. Both checks refuse
the changed capture.

A capture-group rotation ([capture group test](tests/bindings/capture_group_test.mjs)) reaches
`up-to-stop` when every rotated unit passes the completion check and the units
before the group cannot reach their regions: the group then never stops, so a
stop lies before or after it in both orders. Otherwise a rotated unit may stop,
its local frame says nothing about a run that stops, and the move gets `endings`.

For an allocating pivot Lean proves normal completion at the new position.
A subclass or enum IIFE can run ahead of several independent declarations
when the checker proves the reverse move of each declaration. Each check
uses the prefix left by the preceding exchange. Enum assignments can still
invoke inherited setters or throw. An initializer that reads one of the
crossed declarations can observe its TDZ and fails the reverse check. [Completion proof](../checker/Checker/Machine/Compose.lean)
and [adjacent exchange tests](tests/scheduling/adjacent_exchange_test.mjs).

An ordinary string enum such as `var Kind = (r => (r.first = "one", r.second = "two", r))(Kind || {})`
can also cross an observable call. Supply `--host-promise object-prototype-own-absent:first`
and `--host-promise object-prototype-own-absent:second` when the deployment meets both
conditions. The checker resolves `Kind` to its linked mutable cell, verifies that it
starts undefined, and proves neither prefix can reach its region. It checks the
null-terminated intrinsic prototype and every distinct first-written key at link
time and carries just those observations through the crossed units. The original
arrow, argument, parameter cell, data properties and returned identity are preserved.

The same rule accepts numeric pairs such as `r[(r.high = 4)] = "high"`.
The inner assignment writes the number to `high`. The outer assignment uses
that number as the property key and writes the string `"high"` to `"4"`.
Supply the prototype-absence promise for each of those keys. One initializer
can mix numeric pairs and string fields. All keys must be distinct after
number-to-string conversion, including across both kinds of assignment.
[Enum proof](../EsmSplit/CoreJS/Machine/MachineEnumBody.lean)

If each unit can throw, reordering them can change which exception escapes.
The checker refuses this move of unit 1 (`second`) into `second.mjs`:

```js
const first = first;
const second = second;
export const result = second;
```

The original throws a `ReferenceError` naming `first`. Running `second` first
would throw one naming `second`.

Without a completing pivot on either side, initializers keep their order.
Examples outside the completion fragment include `!binding`, an object literal with duplicate keys, or
a class whose static field reads a binding.

## Reference run

The verdict's `reference` runs the original once, in one concrete world, and
reports where it stops (`end`: `normal`, `threw` or `stopped`). For a throw or
stop in a source unit, use `text.slice(...reference.range)` on the original
`reference.module` to see the statement or individual declarator. This
half-open UTF-16 range is absent when no source span is available.

A stop names the
module, the unit's ordinal, its `position` in the linked schedule, and a typed
`cause`:

- `model`: the evaluator reached code CoreJS does not define, after answers
  like the reference world's. Every world answering alike stops there, a browser
  among them.
- `reference-world`: the reference world declined a request. Another world may
  continue.
- `fuel`: the unit ran out of the machine bound (1,000,000 steps). Each
  transition, including the frames for expressions inside loops, costs a step.
  Nested calls run at the remaining bound, limiting recursion depth.
- `engine-error`: an error the engine raised (a `TypeError` from calling a
  non-function, say) went uncaught. CoreJS's message for it is model text, not
  the engine's operand-specific one, so no certificate equates two such throws.
  `end: threw` is left for values the program throws.
  An uncaught [allocated error object](../model/README.md#error-identities)
  gives `end: threw`, including the supported Node `BigInt` failures.

When a host reference goes unanswered, `cause` stays `reference-world` and
`reference.unansweredHostRef` identifies the request: a `binding` with a
`name`, a `property` with a `receiver` and `key`, or `import-meta` with a `key`.
Other stops omit this field. An unanswered lookup does not establish that
the binding is absent. For example, an answer of `"undefined"` to `typeof x`
allows evaluation to continue but does not supply a value for a later read of `x`.

The cost of a step varies and fuel is local to each unit and activation,
so the run also has a wall-clock budget,
`--reference-budget-ms N` (0 to 4294967295 inclusive, default 20000).
A run that exceeds it reports
`end: budget`, and coverage for any moved units is `unknown`. Near the budget the
verdict depends on timing; below it, it does not.

The reference world ([`Reference.lean`](../checker/Checker/Reference.lean))
answers host binding, property and type reads from the selected promises. For
example, `--host-promise ecmascript` supplies the binding `Object → %Object%`.
Without a matching premise the world declines ambient reads. It runs the
modeled integer typed arrays with little-endian backing memory. Each new
buffer has a 4 MiB allocation budget across all element types. Exceeding
that budget stops the reference world without raising a JavaScript exception.
Views over existing buffers share their storage. The world answers native
requests with an implemented reference model. It declines opaque code, including
whole [stand-ins](#untouched-modules-as-opaque-stand-ins) and individual
initializers in a selectively lowered field-helper provider. Running stand-ins
as JavaScript would need a world that executes their source.

Coverage follows the stand-in premise's reading (i) ([SPEC § Acceptance](SPEC.md#acceptance)):
a faithful world runs a stand-in as its JavaScript and calls back the lowered
functions it is handed, so it stops no later than the first stop on that path.
The reference world declines each opaque unit, so it stops at or before the
faithful world's first stop. The reported prefix is therefore a lower bound on
the prefix covered by worlds that agree with the reference execution through
that stop. An `after-stop` unit may be covered in a world that runs further.

Each `guarantees` entry reports `coverage` for the selected units.
An empty selection gets `not-applicable`. A missing unit or an expired
wall-clock budget gives `unknown` for a nonempty selection.

With all selected units located, `covered` means that every module unit
completed. A later job can still stop the run. For example, the
[reference stop test](tests/runtime/reference_stop_test.mjs) reaches an unanswered
lookup in a promise reaction and reports `covered` while refusing
publication. A startup witness requires a normal drain and an admitted world.

If module evaluation stops, the entry reports `before-stop` when every
selected unit completed, `after-stop` when none did, and `straddles-stop`
otherwise. A move marked `after-stop` has no modeled behavior in this
world after the stop, whatever its level.

### Fresh global properties in the reference run

Use `--reference-fresh-global KEY` (repeatable) to exercise startup in a
fresh ECMAScript realm with writable scratch properties on `globalThis`.
For example, `--reference-fresh-global __cache` lets startup observe that
`"__cache" in globalThis` is false, install an object and read the same
object back. Assigning `undefined` leaves the property present. The verdict
lists these keys in `referenceFreshGlobals`. This selects a startup witness;
it does not promise that the property stays absent or describe a preloaded
host. Check initial absence in the intended realm before using this witness.

Keys must start with `__`, contain only ASCII letters, digits and underscores,
and end in a letter or digit. These names exclude standard globals and legacy
Object.prototype accessors. Adding a selected key to Object.prototype stops
startup. Other global properties still need independent evidence. This option
cannot be combined with a deployment and grants no string
compilation permission.

A bare identifier read can return a stored number or an explicitly stored
`undefined`. Missing identifiers and values the binding protocol cannot
represent stop the run. Read objects and functions through `globalThis` to
preserve their identity. For selected names, `typeof` follows the latest
write, including whether an object is callable. The permitted host promises
are `ecmascript`, `native-object-freeze` and, alongside `ecmascript`,
`ecmascript-global`. Stable observations may not override a selected name.

When the isolated reference realm permits string compilation, select both
`ecmascript` and `ecmascript-global` and explicitly pass
`--reference-string-compilation`. A supported function returning `this`
then sees the same writable slots and absent names as `globalThis`.
Omitting compilation permission still stops a Function constructor call.

For a clean realm that lacks an optional host global, use
`--reference-absent-global NAME` (repeatable). This selects an absence
condition for `navigator`, `window`, `document`, `process`, `global`, `self` or
the exact property key `__core-js_shared__` in the reference run only.
The verdict lists the selected names in `referenceAbsentGlobals`.
Check the intended realm: a fresh Node VM context may lack `navigator`
even when an ordinary Node ES module can read it.

For a selected name, `typeof` yields `"undefined"`, property access on
`globalThis` yields `undefined`, and `in` returns false. A direct identifier
read stops the run. Assigning the property, even to `undefined`, or adding
it to Object.prototype also stops the run. The same host restrictions apply
as for writable scratch properties; the two sets of names are disjoint.

## Host promises

Without promises, every guarantee holds in every modeled host: ambient names
such as `Math` lower as reads from the world, which may return anything and
have effects. A host promise is one named assumption about the host, and all
promises sit in one flat list. A bundle such as `ecmascript` is itself a
promise that implies finer ones. `--host-promise ID` (repeatable, a leading
flag in every mode) puts a promise and what it implies in force
([`HostPromise.lean`](../EsmSplit/CoreJS/Host/HostPromise.lean)). Each accepted
move then preserves normal completion **and** uncaught exceptions
([Uncaught exceptions](#uncaught-exceptions)) in every host that satisfies
them: they are the hypothesis `HostPromise.Worlds`, not axioms. Neither
guarantee is weakened. Refused: an unknown id; a promise given twice,
directly or through an implication; two promises that fix one host read to
different results.

| Promise                                                                 | Statement                                                                                                                                                        | What it admits                                                                                                                           |
| ----------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| [`ecmascript`](../EsmSplit/CoreJS/Runtime/ECMAScript/Premises.lean)     | The listed ECMAScript global and intrinsic types and data reads stay stable. Includes the unreplaced Symbol, Math and collection bindings.                       | The checker derives facts for initializers such as `Math.PI / 12` and `Symbol.for("key")` from the same reads the reference runner uses. |
| [`window-startup`](../EsmSplit/CoreJS/Runtime/Web/Window/Premises.lean) | The listed Window bindings, method identities and types stay stable. Does not supply deployment-dependent observations such as Worker or clipboard availability. | Supplies Window observations to an executable world without callbacks from an application-specific runner.                               |

A modeled deployment can extend its executable world with
[`WindowEnvironment`](../EsmSplit/CoreJS/Runtime/Web/Window/Environment.lean): the top window,
viewport scale, current-event observation, Navigator strings, Worker type and clipboard capabilities
that one deployment measured. A read it does not state stays with the underlying world. Its stable
reads are given as `HostPremises`, so a page built from the environment satisfies them. It is not a
host promise: a placement is still proved against the promises its spec invocation declares, and the
Excalidraw fixture rechecks its choices against Chromium.

`--host-promise window-property-undefined:<name>` promises that reading
`window.<name>` yields `undefined` without side effects during initialization.
This covers the property read. Presence tests and ambient binding lookups
have their own observations.

`--host-promise typeof-undefined:<name>` supplies the effect-free ambient
observation that `typeof <name>` returns `"undefined"` throughout initialization.
Repeat the flag to name each such observation the deployment supports. Other
ambient names, direct binding reads, and locally declared bindings keep their
ordinary semantics. The fixed `--host-promise typeof-require-undefined` spelling
supplies the same observation for `require`.

`--host-promise ecmascript` states that, throughout initialization,
the global binding `Object` returns the intrinsic and its own data property
`defineProperty` returns the native method. Both reads have no observable
effects. The property is writable, so both reads are part of the promise.
For a declaration that captures the method, Debundle also checks its order in
both linked schedules. Inert declarations, literal initializers and closure
creation cannot change the method. For any other crossing, the schedule must
check without stable host reads: a call or write through an alias may replace it.
A refusal reports the step that failed. It names the method only if that step
involves a unit that reads it.
See the [runnable example](fixtures/writable_intrinsic/README.md).

When startup installs a stable host property read, it declines a write to
the same key on that handle or another handle the world identifies as the
same object. Otherwise the stable answer could hide a successful replacement.
A binding or `typeof` observation by itself adds no such restriction.

Use `--host-promise ecmascript-global` alongside `ecmascript` for an isolated
realm whose `globalThis` binding and standard global object properties retain
their [initial identities](../EsmSplit/CoreJS/Runtime/ECMAScript/Premises.lean).
The profile also observes the initial `Symbol.prototype.toString` and
`valueOf` methods. These are separate observations from reading the
corresponding identifiers.
Use these promises in the reference world or the [isolated Node VM](#isolated-node-vm).
They conflict with the pinned Node source and Window deployments and the
`window-startup` promise.

Reading the global object gives no evidence that the host permits string
compilation. Only add `--reference-string-compilation` when the reference
realm also permits `HostEnsureCanCompileStrings`. It requires both promises
above and appears as `referenceStringCompilation: true` in the verdict.
This is an explicit choice of startup witness, not a claim about other hosts.
The
[Function constructor](../EsmSplit/CoreJS/Runtime/ECMAScript/Function/Dynamic.lean)
accepts exactly one primitive string: `""` or a single non-strict return
statement whose expression is `this`, `true`, `false` or `null`. Calling or
constructing the original `Function` creates a fresh function. An empty
body returns `undefined` when called. A plain call of a function with
`return this` returns the realm's global object. Omitted bodies, parameters,
effectful source conversions, extra statements and construction through the
result remain unsupported.

With `ecmascript-global`, add `--host-promise global-property-undefined:<key>`
only when reading that property of the global object has no effects and
returns `undefined` throughout startup. This gives no answer for an identifier
lookup or an `in` check. The reference run guards against adding the key to
`Object.prototype`. Writes to the host object
itself stop startup, including through aliases and calls. These checks do
not establish the initial host state. An absent property before and after
initialization alone cannot rule out a temporary mutation.

The value of `%Math%.PI` is not a premise. ECMAScript defines it as a
non-writable, non-configurable data property holding π, so CoreJS defines that
read (`intrinsicConstant?` in [`Runtime/Host/Properties.lean`](../EsmSplit/CoreJS/Runtime/Host/Properties.lean)):
the binary64 value `0x400921fb54442d18`, without effects. The binding promise identifies the receiver as `%Math%`. Reading a writable method observes the actual receiver and key.
For example, `ecmascript` supplies both the `Math` binding and an effect-free read of `%Math%.min`.
A deployment can select just those two observations with `--host-promise native-math-min`.
The same ECMAScript table records the standard values of the writable static methods on
[Object](https://tc39.es/ecma262/#sec-properties-of-the-object-constructor),
[Math](https://tc39.es/ecma262/#sec-function-properties-of-the-math-object) and
[String](https://tc39.es/ecma262/#sec-properties-of-the-string-constructor) used during startup.
The native call catalog (`hostNamespaces`) supplies behavior once a lookup returns a known function.

The reference realm supplies `Math.atan2`, `Math.cos`, `Math.sin` and `Math.sqrt`
without promising stable property reads. Assigning a primitive or a modeled object
to one of those slots changes subsequent reads through every alias of that Math
object. A [computed write through an alias](tests/runtime/math_member_test.mjs) replaces
`sqrt` twice while a saved reference still calls the original function.

The current checker assumes the reads in the premise table stay stable throughout initialization.
For example, JavaScript allows `Object.defineProperty = replacement`. A host
where a later read returns the replacement does not satisfy the promise.
The schedule checker drops the observation for a property when the linked source has a top-level assignment or deletion through its global or a copied lexical alias. A computed key can invalidate every observed property on that receiver. Assignment to a global binding does not lower; an unmodeled host-property
write stops replay as `unknown`, not as a JavaScript exception. Opaque code
and [stand-ins](#untouched-modules-as-opaque-stand-ins) must also respect the
declared reads. An accepted move is conditional on that assumption: the
checker does not prove that every imported script leaves the realm untouched.

TODO: initialize writable bindings and property descriptors in realm state.
After a write, subsequent reads (including through aliases) must see the new
value, while saved references keep their original identity. Before moving a
read across other code, prove that code preserves the binding and property,
or refuse the move. Cover both a direct write and a write through an opaque
call before relaxing today's stable-read premise.

`%Symbol%.for` is writable, so `unreplaced-Symbol` premises both reads. What
the intrinsic returns is ECMAScript's, not a premise: the GlobalSymbolRegistry
holds one symbol per string for the whole agent, so CoreJS makes a registered
symbol a function of its key (`SymbolId.registered`). `Symbol.for` reads and
writes no state, and which unit registers a key first is unobservable. The
[symbol registry fixture](fixtures/symbol_registry/) moves two
`Symbol.for("app.element")` declarations, together and the second alone, into
modules that run first; an object key, which ToString converts with user code,
stays refused. One declaration is a `var`, as in React's bundles, the other a
`const`.

`--host-promise native-object-freeze` applies when reading the global `Object`
binding and its `freeze` property has no observable effects and returns the
native constructor and method in every host state during initialization.
Before selecting it, check preload scripts, opaque units and imported modules
for replacements or getters. The promise must be selected separately from
`ecmascript`.

With this promise the scheduler can advance `const options = Object.freeze({
enabled: true })` when the fresh object literal completes using only local
allocation and has no immediate binding or property-key reads. Native freeze
returns that same object, prevents extensions and makes every own property
non-configurable and every own data property non-writable. The
[Object.freeze test](tests/runtime/object_freeze_test.mjs) also exercises a locally bound
`Object` and freezing an existing object that an earlier statement writes.

Before selecting either Object promise, check that prior code, preload scripts,
imported modules and opaque units leave the relevant binding and own property
intact throughout initialization.

Each call to `Symbol(<string literal>)` allocates a fresh identity in the running
unit's region. The schedule check requires every crossed unit to be isolated
from that region. The [fresh symbol fixture](fixtures/fresh_symbol/) moves
declarations with the same description and checks that their exports keep
distinct identities and property keys.

| Promise                  | Statement                                                                                                                                                                                                                                                                                               | What it admits                                                                                                                                                                     |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `import-meta-absent-env` | Throughout the run, no module's `import.meta` has an own property `env`. Its prototype is `null` (ECMA-262), so `import.meta.env` is `undefined` without effects in every module. HTML hosts provide only `url` and `resolve`; Bun (`import.meta.env` is `process.env`) and a Vite dev server break it. | A unit whose only `import.meta` uses are `import.meta.env` reads moves, in a module whose code cannot add `env` (below). Bundled jotai and zustand guard dev code with such reads. |

Under `import-meta-absent-env`, `import.meta.env` lowers to one host read,
`HostRef.importMeta "env"`, the same in every module, and the promise is the
hypothesis `w.StableRead (.importMeta "env") .undef`. That lowering is
faithful only because every module's read agrees, which the promise states.
Opaque units and stand-ins that read it rely on it the same way. It applies
to a module only when every `import.meta` there is a non-optional
`import.meta.url`, `.resolve` or `.env` read, never an assignment, update or
`delete` target (`ModuleLocation.importMetaSealed`), so no code can add `env`
to its metadata object. Otherwise its readers stay pinned. The
[`import.meta.env` test](tests/publication/import_meta_env_test.mjs) moves a jotai-style
`atom` and a top-level `env` read, and refuses the move without the promise,
for an `import.meta.url` reader, and when the module writes, destructures
into, updates, deletes or leaks its metadata.

### Native array iteration

`native-array-iteration` promises that initialization starts with the native
own data properties on `%Array.prototype%[Symbol.iterator]` and
`%ArrayIteratorPrototype%.next`, and both prototype objects stay unchanged.
The promise is independent of `ecmascript`.

The scheduler can advance an array literal whose elements are strings or
spreads of bindings holding dense string arrays. It checks the native
descriptors and the linked source-array records at both positions. The
evaluator frame preserves the own descriptors of these sealed prototypes
across each unit. An unproved prefix step discards array values, so the
schedule has to establish them again from a later producer. The sufficient-fuel
proof compares a spread with its flat literal, including `[]`, at a depth where
both allocate the same array. Linked string concatenations and template conversions
can likewise use an unpadded string. Fuel monotonicity carries any observed
completion, throw or stop to a common depth. An `all-outcomes` exchange still
checks equality at every evaluator depth, including exhaustion. Emitted JavaScript
retains the original initializers.
[Array spread fixtures](fixtures/array_spread/)

### Own keys on the ordinary-object root

`--host-promise 'object-prototype-own-absent:<key>'` promises that
`%Object.prototype%` has a null prototype and lacks the exact named own string
property throughout initialization. Give each key separately. The reference
world installs a write guard for each requested key.
[Startup admission](../EsmSplit/CoreJS/Host/HostAdmission.lean) checks both the
named guard and the linked root. A supplied world must already have the
guard. A read returning `undefined` cannot establish absence. Defining a
property with that value, even temporarily through an alias, violates the
promise. This guard leaves other keys alone.

The verdict adds `hostPromises`: every promise in force, each with `id`,
`text` and `impliedBy` (the given promise that implies it, or `null` for a
given one). It lists the promises offered to every move, not which moves
needed them. The [host promise test](tests/runtime/host_profile_test.mjs) moves
`const ANGLE = Math.PI / 12` and `var HALF = Math.PI / 2` ahead of a logging
prologue: each is refused without promises, accepted with `ecmascript`,
and the consumer prints the same output. Other arithmetic over promised reads
and primitive literals, such as `2 * Math.PI`, moves the same way. Comparisons,
object operands and operations that throw do not. A fact a bundle implies, such as
`unreplaced-Math`, is listed in the verdict but cannot be given on its own.

## Import order

A module's static imports, in order, are part of the layout. A move's
`importOrder` declares its target's list; a request's `imports` object
(`{"<module>": [...]}`, on a move, batch or phases request) declares the lists of modules
that exist before it, replacing earlier declarations. A declared list:

- orders the module's imports; an entry the module reads no binding from is a
  bare `import "./x.mjs"`, so a list can choose the module evaluation order;
- may name a module that a later move of the same batch creates;
- stays with the module. Every later operation keeps it, and refuses a layout in
  which the module needs a dependency its list omits
  (`<module>: imports: missing <dependency> (read by units […])`), lists an
  entry twice, lists itself, or names no current module
  (`<module>: imports: <entry> is not moved`). A list is never extended or
  reordered: redeclare it with `imports`.

The checker derives the binding names and checks that the resulting
execution schedule preserves normal completion and uncaught exceptions, so a
list can only choose among checked layouts.

Raw logs must declare `importOrder` for each target and an `imports` row
for the entry and each pre-existing source in every move, batch or phases
request. Use `[]` for a module with no requests. An absent row rejects the
log before execution, even with `--keep-going`. An empty row is a declaration:
if the module needs a binding, the checker reports the missing dependency.

The [lazy cycle fixtures](fixtures/lazy_cycles/) use lists to order an
import cycle between moved modules. In `two_module`, `a.mjs` and `b.mjs`
read each other only inside arrows. The entry declares
`["b.mjs", "a.mjs"]`, so it enters the cycle at `b.mjs`, whose first
import is `a.mjs`, and `a.mjs` runs first as in the source. Declaring
`["a.mjs"]` instead runs `b.mjs` first, which the schedule check refuses.

## Import depth

**Premise (host).** The host links and evaluates the emitted modules in
ECMA-262 order, with enough stack for the output's import depth: the most
modules on the linker's depth-first stack at once, entry included. The model
has no stack limit, so a host that throws a `RangeError` while linking a deep
graph falls outside every guarantee. An import cycle of N modules evaluated in
a chosen order needs depth at least N ([import cycles](../docs/import_cycles.md#depth)).

`--max-import-depth N` (a leading flag in every mode) refuses to emit an output
deeper than N, outside the proof: the refusal names the depth and the deepest
chain (`output import depth D exceeds --max-import-depth N: entry.mjs → … `).
It is off by default. Measured limits for a cyclic chain
([`debug/module_depth/`](debug/module_depth/)):

| Host                         | Passes | Throws `RangeError` |
| ---------------------------- | ------ | ------------------- |
| Chromium 159, default stack  | 2,500  | 3,000               |
| Node v24.22.3, default stack | 735    | 740                 |

Use about `--max-import-depth 2000` for a spec deployed to browsers. A Node
harness that runs a deeper output passes `--stack-size` (e.g.
`--stack-size=4000` loads 2,000). Firefox and Safari are not measured.

## Output printer

The Lean printer emits generated imports and export lists. It uses source
ranges to retain the spelling of executable statements and declarators,
applying binding renames and rebasing dynamic import requests within those
ranges. Lean reparses and checks the staged JavaScript before publication.

## Renaming bindings

`{"op": "rename", "module": "entry.mjs", "binding": "b", "to": "count"}`
respells a module-scope declaration. `module` names a current module that holds
the declaration, and `binding` names the binding as it is currently spelled. A
move entry may also carry `"op": "move"`.

A rename never changes the checked CoreJS program: a binding's identity is its
spelling in the original module. Each original module has a display table
shared by every module split from it. The printer spells every reference
through that table, including inside the function and class source text it
copies. Names that generated modules export to each other follow the table.
An original module's public names do not: the printer writes `export { count as b }`.
Before the reparsed output is compared with the constructed program, each
printed spelling that scope analysis resolves to a module binding is mapped
back to its identity. A capture, or a printed name that resolves elsewhere,
fails that comparison, and the output is not published. Renames and moves
compose in either order. The [rename fixture](fixtures/rename_binding/) moves
a table, respells it and two other bindings, then moves a counter and the
function that writes it. Its consumer sees the same values in both trees.

JavaScript exposes a binding's spelling as the `name` of a function or class
named after it, in `Function.prototype.toString`, and in engine error text.
CoreJS reads such a `name` from the display table (`State.display`), and every
certificate holds under every table. A rename therefore changes the `name`
in the model as in JavaScript: the guarantee compares the output with the
input under the output's display table. It equals the input as spelled only
if the input does not depend on those names. This is the intended contract, not a gap: a rename
is a change of presentation, and it is not refused because a name might be read
([SPEC § Renamed spellings](SPEC.md#acceptance)). The
[named rename fixture](fixtures/rename_named/) renames a function, a class, an
arrow and an assigned function; its consumer sees the new `name`s. A
function's source text shows the new spelling, like a rewritten `import()`
specifier. Calling `Function.prototype.toString` on a program function stops
CoreJS with `unknown`, even with [pinned builtin observations](#pinned-node-function-source).
A refusal names the operation. The check
refuses a binding when:

- it is not a module-scope declaration of the module, such as an import or a
  parameter;
- opaque code may name a function or class after it: it names a function or
  class and an opaque statement can mean it, or a function or class body
  assigns an anonymous function or class to it. Opaque code names functions
  by their spelling;
- an inline export publishes it, so its public name would change;
- it appears in a shorthand property or pattern, whose key would change;
- `to` is not a valid binding name or is a reserved word;
- `to` is occupied by a module binding, import, global reference or alias
  in the same original module. After `x → y`, a different binding `z`
  can take the vacated `x` if it has not already been renamed. Restoring
  `y → x` then fails because `z` now displays as `x`;
- `to` names a nested binding in a source unit that
  declares or uses the identity being renamed. Moving a use to another file
  does not exempt it. An unrelated unit can have a parameter named `scale`
  when `a` becomes `scale`; sibling scopes in a single unit still conflict; or
- syntax the frontend does not model mentions either name.

Direct `eval` refuses the module before any operation, and modules cannot use
`with`. CoreJS engine error text (`cannot access 'b' before initialization`)
keeps the identity, so the thrown values the guarantee compares do not show
the new spelling; the model already lets no program read that text.
[Remaining work](plans/binding_identities.md)

## Certificates for expensive transitions

The checker should first handle small operations by deriving their transition
evidence directly. If planning or proof construction becomes expensive, the
same operation can carry a certificate that supplies the expensive result.

The certificate belongs to the transition:

```text
current proven CoreJS
  + operation
  + optional certificate
  -> next proven CoreJS
```

The certificate is checked against the actual current CoreJS state and the
requested operation. It does not need to contain a bundle digest. The bundle
is an explicit checker input, and a certificate is accepted only when its
witnesses validate against that input. Certificates can therefore avoid
repeating expensive search or proof construction while preserving the same
acceptance theorem as the direct path.

The intended composition rule is:

```text
baseline ≃ current
current  ≃ next
----------------
baseline ≃ next
```

Because every accepted transition produces a proven state, a sequence of
accepted operations yields a proven final state by transitivity. Checks that
span the existing graph, such as cycle formation or an early read exposed by
combining moves, become preconditions of the transition that would introduce
them. A final audit may still be useful as a defensive check, but semantic
acceptance does not depend on postponing all checking until the end.

## Further coverage

A further runtime fixture could exercise two generated modules whose
requested import order changes which initializer runs first.

Later operations may cover reordering, re-exports, moving dynamic imports, lazy
boundaries, loaders, and caches. This approach owns its operation syntax,
state machine, diagnostics, and future operation-log serialization. It should
reuse CoreJS semantics and shared graph and proof rules.

### Diagnostic frames after a split

Pass `--frame-map` to Debundle (or set `frame_map = True` on
`lean_debundle`) to include `frameMap` in a successful file-output verdict.
For each changed input, the checker uses the placement's original unit ID
and checks the ordered syntax after restoring binding spellings. It pairs
constructor occurrences within that unit using the physical files' one-based
lines and UTF-16 columns. A mismatch refuses publication. Unchanged verbatim
scripts use their deployed locations directly.

Pass the map to `reporterParser(parse, frameMap, {source, output})` from
[reporter_parser.mjs](reporter_parser.mjs). Each resolver takes a module
path and returns its deployed URL as `url` and its independently measured
`sha256`. Use the returned parser for **both** exception frames and stack
keys in the debug-ID registry, before the reporter looks up IDs by filename.
Distribute the verdict with the build: artifact hashes detect stale bytes,
but do not authenticate edits to the map itself.

The adapter translates exact constructor coordinates. For a top-level
function with no nested callable it also translates the matching declaration
name. Other labels and unrecognized frames pass through. This opt-in check
does not establish that a constructor is the built-in Error, that a site is
reached, or that arbitrary stack observations are equivalent.

### Timing graph checks

Set `DEBUNDLE_PROFILE=1` to record elapsed nanoseconds on stderr, one
`debundle-profile STAGE N ns` line per completed or failed stage. Compare
runs with the same input, options and `proofRoute`. Raw `log` includes
`link` and `startup`; authored runs time `select` per chunk, then `plan`,
`link`, `execute` and `startup` separately. Both time entry parsing,
discovery and `publish` (including staged readback). Publication also reports
`publish-write`, `publish-readback` (including reparsing emitted modules), and
`publish-verify` (the graph checks over that readback). These are nested within
`publish`. Durations include waiting for I/O; don't sum nested measurements.

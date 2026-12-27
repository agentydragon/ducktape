# Certified startup

By default, Debundle also runs the input once in a modeled host, up to the end of its job queue, and
publishes only if that run ends normally. Since [both statement orders are equal](ALGORITHM.md), the run also describes
the split. With [renames](README.md#renaming-bindings), this reference run uses the **output spellings**.
Check `comparisonBasis`: for `input_with_output_spellings`, even a normal startup does not establish that
the input as written starts normally. The run does not cover later calls, timers or the browser's event loop.

Most real bundles stop early in such a run, because the model cannot answer for their host. Use
[`--equivalence-only`](README.md#modes) for them.

An accepted verdict has `mode: "certified_startup"`, `scope: "files"` and
`certificateStartup`.

## Reference run

`reference` says where the run ended (`end`: `normal`, `threw`, `stopped` or `budget`). For a throw or stop it names
`module`, unit, `position` in the order and, if known, the source `range`. `phase: "jobs"` means that it stopped in a
queued job. A stop has a `cause`:

| `cause`           | Meaning                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `model`           | CoreJS does not define this code. Every host that answers alike stops here.                                                                                                                       |
| `reference_world` | The modeled host could not answer. `unansweredHostRef` names the read, and `missingHostLines` the [`host` lines](README.md#host-section) that would answer it. They may not be true of your host. |
| `resource_limit`  | One operation exceeded a local [evaluation budget](#evaluation-budgets).                                                                                                                          |
| `fuel`            | The run used 1,000,000 steps.                                                                                                                                                                     |
| `engine_error`    | An error that the engine raised was not caught. CoreJS does not know the engine's message.                                                                                                        |

`startupBlocker` gives the reason for a refusal. A stop of the original is reported before a refused layout.

| `startupBlocker`                                   | Meaning                                                             |
| -------------------------------------------------- | ------------------------------------------------------------------- |
| `missing_semantics`, `reference_world`             | The model lacks a rule, or its host could not answer.               |
| `resource_limit`                                   | One operation exceeded its local bound.                             |
| `machine_fuel`, `reference_timeout`                | Out of steps or time.                                               |
| `source_throw`, `engine_error`, `promise_violated` | The original threw, raised an engine error or broke a host promise. |
| `world_admission`                                  | The modeled host does not keep the promises.                        |

Each entry of `guarantees` has a `coverage` for its units: `covered`, `before_stop`, `after_stop`, `straddles_stop`,
`unknown` or `not_applicable`. It is a lower bound. The modeled host declines [stand-ins](README.md#untouched-modules-as-opaque-stand-ins), so a
real one can get further.

### Evaluation budgets

A `resource_limit` stop includes `reference.resource`. For example,
`{"operation":"typed_array_allocate","limit":4194304,"requested":4194308}`
means the model declined to allocate 4,194,308 bytes. JavaScript cannot
catch the stop. `requested` is present only when the size is known up front.
The source site is the enclosing statement (`module`, `ordinal`, `range`,
`position`), when available. A stop during the job drain reports `phase: "jobs"`
instead of blaming the statement that queued the job.

| Operation                                                                    | Counted work (default limit)                                                                                               |
| ---------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| `string_replace_input`, `string_replace_template`, `string_replace_output`   | UTF-16 units in the input, template or complete output (65,536 each)                                                       |
| `string_replace_search`                                                      | Product of input and needle lengths, each plus one (1,048,576)                                                             |
| `proxy_get`, `proxy_set`                                                     | Nested Proxy dispatches per path (32)                                                                                      |
| `proxy_own_keys`                                                             | Entries in the array-like trap result (1,024)                                                                              |
| `typed_array_allocate`, `typed_array_copy`                                   | Bytes in a new backing store (4,194,304)                                                                                   |
| `for_in_depth`                                                               | Objects in the prototype chain for enumeration (32)                                                                        |
| `array_snapshot`                                                             | Indices in a snapshot under the native iterator guards (stored property count plus 4,096)                                  |
| `bigint_shift`, `bigint_multiply`, `bigint_exponentiate`, `bigint_magnitude` | Magnitude bits (1,048,576). The first three reject definite overflow before allocation; the last checks a computed result. |

An unsupported `Symbol.replace` lookup still reports `model`. An invalid
typed-array length can throw a RangeError. Increasing the reference time
budget cannot raise an operation limit. A guard that declines a fast path
can still pass the request to a host. For example, a declined RegExp
replacement [falls back to the world](../corejs/Runtime/ECMAScript/String/ReplaceProof.lean);
an unanswered call there reports `reference_world`.

## Configure the run

These flags describe the host of this one run. They do not change what is proved. None works with
`--equivalence-only` except the budget, and only the budget works with `--deployment`.

| Flag                                     | Effect                                                                                                                                       |
| ---------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `--reference-budget-ms N`                | Time limit, 20000 by default. Close to it the verdict depends on timing.                                                                     |
| `--reference-fresh-global KEY`           | `globalThis.KEY` starts absent and can be written. `KEY` starts with `__`, has only letters, digits and `_`, and does not end in `_`.        |
| `--reference-absent-global NAME`         | `navigator`, `window`, `document`, `process`, `global`, `self` or `__core-js_shared__` is absent. Reading it directly or assigning it stops. |
| `--reference-error-realm node\|standard` | Whose properties a new error object has.                                                                                                     |
| `--reference-string-compilation`         | `Function` compiles `""` and `return` of `this`, `true`, `false` or `null`. Needs `builtins: [ecmascript]`.                                  |

With a fresh or absent global, the [`host` section](README.md#host-section) may have only `builtins: [ecmascript]`.

## Deployment files

`--deployment FILE.json` describes a host for the run more fully. Each has `"version": 1` and a `profile`. An unknown
field is an error. The verdict repeats the file under `deployment`. Debundle cannot check that your host matches it.

### Standalone ECMAScript deployment

`{ "version": 1, "profile": "standalone_ecmascript" }` is a fresh realm where `Array`, `String`, `Math`, `Uint8Array`,
`Uint16Array`, `Int32Array` and `Uint32Array` are writable globals that all modules share. A read of any other global
stops the run. It takes no `builtins` or `globals` lines, and only the default mode.

### Node profiles

Both record what [tests](../integration/library_splits/native_source_test.mjs) measured in Node 22.23.5, and both need
`builtins: [ecmascript]`. The file must equal the pinned record
([`DeploymentRequest.lean`](../checker/Startup/DeploymentRequest.lean)).

- `node_native_source`: `Function.prototype.toString` returns the recorded text of
  `Object.prototype.hasOwnProperty`. Refuses `window` and `--reference-string-compilation`.
- `node_isolated_vm`: the same in one fresh VM context, which also permits `Function` to compile strings.

```json
{
  "version": 1,
  "profile": "node_isolated_vm",
  "node": "22.23.5",
  "codeGeneration": { "strings": true },
  "callee": "%Function.prototype.toString%",
  "receiver": "%Object.prototype.hasOwnProperty%",
  "source": "function hasOwnProperty() { [native code] }"
}
```

`node_native_source` has no `codeGeneration`. Optional fields record more. Each covers only the built-in that it names,
even through an alias, and stands alone unless noted:

| Field                                                                            | Records                                                                                                             | Profile       |
| -------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- | ------------- |
| `weakMapSource`                                                                  | source text of `WeakMap`                                                                                            | both          |
| `objectSource`, `definePropertySource`, `createSource`, `mapSource`, `setSource` | source text of `Object`, `Object.defineProperty`, `Object.create`, `Map`, `Set`                                     | `isolated-vm` |
| `tagLookup`                                                                      | `WeakMap` has no own `Symbol.toStringTag` and inherits from `Function.prototype`                                    | both          |
| `definePropertyTag`                                                              | the same for `Object.defineProperty`; `own` says whether it has its own tag, `ordinaryCallable` that it is no proxy | both          |
| `createTag`, `mapTag`, `setTag`                                                  | the same for `Object.create`, `Map`, `Set`                                                                          | `isolated-vm` |
| `inheritedCall`                                                                  | `Object.prototype.toString.call` is the inherited `Function.prototype.call`                                         | both          |
| `weakMapToString`                                                                | `Object.prototype.toString.call(WeakMap)` is `[object Function]`; needs `tagLookup`                                 | both          |

### Window deployment configuration

```json
{
  "version": 1,
  "profile": "window",
  "origin": "https://editor.example",
  "devicePixelRatio": 1.25,
  "navigator": { "userAgent": "ExampleBrowser/1.0", "platform": "Linux x86_64" },
  "features": { "clipboard": false, "topLevel": true, "openFilePicker": true }
}
```

Everything after `profile` is optional, and what you omit stays unanswered. With `builtins`, this profile needs
`window` in the list. `console` exists, but its methods do not.

| `features` field    | Answers                                                                                                                         |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `clipboard`         | `"clipboard" in navigator`; or an object with `available` and presence of `readText`, `writeText`, `write`, `item` and `toBlob` |
| `topLevel`          | whether `top` is this window                                                                                                    |
| `openFilePicker`    | `"showOpenFilePicker" in window`                                                                                                |
| `windowPresence`    | `in` checks of other window properties, as a map to booleans                                                                    |
| `outsideEvent`      | `window.event` is `undefined`                                                                                                   |
| `stringCompilation` | `"allowed"`: like `--reference-string-compilation`. `"blocked"`: `Function` throws an `EvalError` for string arguments.         |

`dom` has `windowInterfaces` (names), `documentPresence` and `inlineStylePresence` (maps to booleans) and
`nativeReplaceChildren`.

`startup` holds recorded inputs, such as `now`, `random`, `arraySorts` and `numberFormatting`, and page state, such as
`rootId`, `windowStrings` and `expandos` ([parser](../checker/Startup/Deployment.lean)). It needs a spec. Debundle then
replays the original with these inputs, which it must use exactly. In a preview, which then needs `--lower-all`, it
replays the split as well. A failed replay publishes nothing.

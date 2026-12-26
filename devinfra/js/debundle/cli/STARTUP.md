# Certified startup

By default, Debundle also runs the original program once in a modeled host, up to the end of its job queue, and
publishes only if that run ends normally. Since [both statement orders are equal](ALGORITHM.md), the run also describes
the split. It does not cover later calls, timers or the browser's event loop.

Most real bundles stop early in such a run, because the model cannot answer for their host. Use
[`--equivalence-only`](README.md#modes) for them.

An accepted verdict has `mode: "certified-startup"`, `scope: "files"`, `agreement: "all-budget-checkpoints"` and
`certificateStartup`. A check of an AST file has `agreement: "reference-checkpoint"` instead.

## Reference run

`reference` says where the run ended (`end`: `normal`, `threw`, `stopped` or `budget`). For a throw or stop it names
`module`, unit, `position` in the order and, if known, the source `range`. `phase: "jobs"` means that it stopped in a
queued job. A stop has a `cause`:

| `cause`           | Meaning                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `model`           | CoreJS does not define this code. Every host that answers alike stops here.                                                                                                                       |
| `reference-world` | The modeled host could not answer. `unansweredHostRef` names the read, and `missingHostLines` the [`host` lines](README.md#host-section) that would answer it. They may not be true of your host. |
| `fuel`            | The run used 1,000,000 steps.                                                                                                                                                                     |
| `engine-error`    | An error that the engine raised was not caught. CoreJS does not know the engine's message.                                                                                                        |

`startupBlocker` gives the reason for a refusal. A stop of the original is reported before a refused layout.

| `startupBlocker`                                        | Meaning                                                             |
| ------------------------------------------------------- | ------------------------------------------------------------------- |
| `missing-semantics`, `reference-world`                  | The model lacks a rule, or its host could not answer.               |
| `machine-fuel`, `reference-timeout`, `transfer-timeout` | Out of steps or time.                                               |
| `source-throw`, `engine-error`, `promise-violated`      | The original threw, raised an engine error or broke a host promise. |
| `world-admission`                                       | The modeled host does not keep the promises.                        |
| `schedule-proof`, `startup-transfer`                    | The original ended normally, but the layout or the transfer failed. |

Each entry of `guarantees` has a `coverage` for its units: `covered`, `before-stop`, `after-stop`, `straddles-stop`,
`unknown` or `not-applicable`. It is a lower bound. The modeled host declines [stand-ins](README.md#untouched-modules-as-opaque-stand-ins), so a
real one can get further.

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

`{ "version": 1, "profile": "standalone-ecmascript" }` is a fresh realm where `Array`, `String`, `Math`, `Uint8Array`,
`Uint16Array`, `Int32Array` and `Uint32Array` are writable globals that all modules share. A read of any other global
stops the run. It takes no `builtins` or `globals` lines, and only the default mode.

### Node profiles

Both record what [tests](../integration/library_splits/native_source_test.mjs) measured in Node 22.23.5, and both need
`builtins: [ecmascript]`. The file must equal the pinned record
([`Request.lean`](../checker/Checker/Deployment/Request.lean)).

- `node-native-source`: `Function.prototype.toString` returns the recorded text of
  `Object.prototype.hasOwnProperty`. Refuses `window` and `--reference-string-compilation`.
- `node-isolated-vm`: the same in one fresh VM context, which also permits `Function` to compile strings.

```json
{
  "version": 1,
  "profile": "node-isolated-vm",
  "node": "22.23.5",
  "codeGeneration": { "strings": true },
  "callee": "%Function.prototype.toString%",
  "receiver": "%Object.prototype.hasOwnProperty%",
  "source": "function hasOwnProperty() { [native code] }"
}
```

`node-native-source` has no `codeGeneration`. Optional fields record more. Each covers only the built-in that it names,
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
`rootId`, `windowStrings` and `expandos` ([parser](../checker/Checker/Deployment/Basic.lean)). It needs a spec. Debundle then
replays the original with these inputs, which it must use exactly. In a preview, which then needs `--lower-all`, it
replays the split as well. A failed replay publishes nothing.

# Debundle CLI

`debundle` moves top-level statements of a JavaScript bundle into modules that you name, and checks that the split
runs like the original. [SPEC](SPEC.md#acceptance) holds the contract, [ALGORITHM](ALGORITHM.md) says which moves pass
and how to read a refusal, and the [glossary](../docs/glossary.md) defines the terms.

## Try a YAML split

From the repository root, run the [plain trust example](examples/plain_trust/).
Its [selectors](examples/plain_trust/modules/lib/cell.yaml) move the variable
`left` and its writer `writeLeft` from `provider.mjs` into `provider/cell.mjs`.

```sh
example="$PWD/devinfra/js/debundle/cli/examples/plain_trust"
out="$(mktemp -d)/split"
bb run //devinfra/js/debundle -- --equivalence-only \
  --spec-config "$example/config.yaml" --modules-root "$example/modules" \
  --chunk main=entry.mjs --chunk provider=provider.mjs --chunk relay=relay.mjs \
  "$example/input/entry.mjs" "$out"
```

Look for `"status":"accepted"` in the JSON verdict. Then exercise the emitted entry:

```sh
node --input-type=module - "$out/entry.mjs" <<'JS'
const api = await import(process.argv[2]);
api.setFirst(7);
console.log(api.first, api.second, api.snapshot);
JS
```

Expect `7 0 0`. The re-exported binding tracks the write through the new module.
The other binding and the snapshot taken at startup stay at zero.

## Usage

```sh
debundle [FLAGS] --spec-config CONFIG.yaml --modules-root DIR [--chunk ID=MODULE]... ENTRY.js OUT
debundle [FLAGS] SOURCE.js OPERATIONS.json OUT
debundle [FLAGS] AST.json OPERATIONS.json
```

The first form reads a [selector spec](#moves-from-authored-selector-ownership) and is the one for real bundles. The
second reads an [operation log](#operation-logs). The third checks one annotated ESTree file and publishes nothing.
Flags come first. The binary is `//devinfra/js/debundle`; run it with `bb run "//devinfra/js/debundle" -- …`. The Bazel
rule is [`lean_debundle`](materialize.bzl).

`OUT` must be a new path. Debundle writes to a staging directory, parses the staged files again, checks that they mean the
program that it proved equal, and only then renames the directory to `OUT`. Publication fails if `OUT` already exists,
even if another process created an empty directory during verification. The filesystem must support an atomic
no-replace rename. Debundle removes its staging directory on failure and leaves the existing path alone. Untouched
modules are copied byte for byte. Changed statements keep their source text, apart from renames and rebased
`import()` paths.

## Modes

| Flag                 | Statement orders compared | Original run once | Can publish       |
| -------------------- | ------------------------- | ----------------- | ----------------- |
| `--equivalence-only` | yes                       | no                | yes               |
| none                 | yes                       | yes, must succeed | yes               |
| `--placement-only`   | yes                       | yes, may stop     | yes, as a preview |

Use `--equivalence-only` for real bundles. The default mode is for programs that a modeled host can run to the end:
see [certified startup](STARTUP.md).

### Equivalence without a startup witness

An accepted `--equivalence-only` verdict means that there is [no observable difference](SPEC.md#acceptance) between the
original and the output in any CoreJS world that keeps the assumptions in the [`host` section](#host-section). That
includes throws and stops. Two programs that are equal can both fail to start, so run the emitted entry too.

This mode needs an output directory or a [trial](#trials). It refuses `--deployment`, `--keep-going` and every
`--reference-*` flag except `--reference-budget-ms`.

### Uncaught exceptions

The split throws the same value at the same point as the original, with the same memory, output and pending jobs. It
also stops at the same statement when a run reaches code that the model does not define. Nothing after a stop is
claimed. Two statements that can throw must therefore keep their order. Here `second` cannot move ahead of `first`,
because a different `ReferenceError` would escape:

```js
const first = first;
const second = second;
export const result = second;
```

### Placement preview

`--placement-only` checks the layout in the same way and publishes it even if the run of the original stops. Untouched
modules enter as [opaque stand-ins](#untouched-modules-as-opaque-stand-ins); `--lower-all` lowers them too, as the other
modes always do. A preview is not a verified split.

## Moves from authored selector ownership

The spec says which code belongs in which module. [Spec layout](../docs/spec_editing.md) describes its files and
[selectors](../docs/selectors.md) how to name code. Debundle resolves each selector against the original chunks. It
never chooses between candidates, and it
[never invents a placement](../SPEC.md#placement-planning-is-out-of-scope).

- **Chunks.** Each chunk needs a file, from `file` in its block of the config or from `--chunk ID=MODULE`, but not
  from both. The path is relative to the [graph root](#entry-in-a-subdirectory).
- **Files.** The owner `view/widget` of chunk `main` becomes `main/view/widget.mjs` in the chunk's directory. Owner
  paths are lowercased.
- **One step.** All owners of a chunk move together, in the order of `import_order`. If one is refused, nothing is
  published. To check a smaller split, write a spec for it.
- **Import lists.** Every emitted owner and every chunk entry needs an [`imports` list](#import-order), `[]` if empty.
  `import_order` lists owners and does not supply imports. An owner without units has no output file, so it may not
  list imports.
- **Unclaimed code.** `inline_in_entry` leaves it in the entry. `catchall_file` moves it to `target` (default
  `residual/unhandled`). List that owner in `import_order` and give it a YAML file with `imports:`. Its move is checked
  like any other.
- **Modules manifest.** `--modules-manifest FILE.json` names the module files instead of searching `--modules-root`.

### Trials

A trial checks a layout without writing it. Trials need `--equivalence-only`, which `--repl` implies, and
report `status: "provisional"` on success. Only a full run with `OUT` gives a verdict on files.

| Command                                   | Checks                                    |
| ----------------------------------------- | ----------------------------------------- |
| `--trial-only --spec-config …` (no `OUT`) | one spec                                  |
| `--trial-batch layouts.json ENTRY.js`     | several specs against one parsed entry    |
| `--selector-batch layouts.json ENTRY.js`  | only that selectors resolve, without plan |
| `--repl ENTRY.js`                         | specs sent one at a time                  |

These flags come after all others. They refuse `--frame-map` and `--max-import-depth`.

### Try authored layouts before publishing

`layouts.json` is an array of argument lists. Each starts at `--spec-config` and ends before the entry:

```json
[
  ["--spec-config", "a.yaml", "--modules-root", "a", "--chunk", "main=main.js"],
  ["--spec-config", "b.yaml", "--modules-root", "b", "--chunk", "main=main.js"]
]
```

All specs must have the same `host` section, because it decides how the graph is read. Debundle prints one JSON line
per layout in order, continues after a refusal, and exits 1 if any layout was refused.

A row of `--selector-batch` has `scope: "selectors"` and a `selection` array. Each record names one claimed unit:
`chunk`, `owner`, `kind` (`member` or `source_match`), `selectorIndex` (from 0), `file`, `unit`, `binding` and the
readable `name` (null for a statement). Private helpers are not listed. A layout that passes here can still fail later.

### Try layouts interactively

Use `--repl` when the next edit depends on the last verdict. `--host FILE.yaml`, `--graph-root DIR` and `--renames=on`
go before `--repl` and apply to every trial. If the specs have a `host` section, pass one of their configs as
`FILE.yaml`. The entry and its dependencies are read once, so restart after changing them.

The first line on stdout is `{"event": "ready", "version": 1, "snapshot": "snapshot-123"}`. Then send each
request as one line (wrapped here). `manifest` is optional:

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

Each request reads the YAML again, starts from the original graph, and gets one `result` line with its `id`. `status`
is `provisional`, `rejected` or, for a malformed request or stale snapshot, `error` with a `reason`.

Progress and findings go to stderr as JSON lines, here and in the other modes: `progress` names the stage that starts,
`finding` has the `kind` `proof`, `warning` or a kind of refusal, and `proposal` ends one layout of a batch.
A `duplicate_unit_claim` finding lists the selectors that claim one unit for different modules.

### No back edges

A moved module should not import from the chunk that it left: bundlers emit dependencies first, so such an import
misstates the original structure. Move the binding too. The checker refuses the import only if the chunk would have to
export a private binding for it. If the chunk already exports the binding, the split can pass with a back edge
([test](tests/bindings/closure_test.mjs)), so look at the generated imports.

`refusal.missingDependencies` has a row per binding and reading module:

| Field                                        | Meaning                                                   |
| -------------------------------------------- | --------------------------------------------------------- |
| `readerModule`, `readerChunk`, `readerOwner` | the moved module that reads the binding                   |
| `readerUnits`                                | its units that read it                                    |
| `binding`, `readable`                        | the name in the source, and the name in the spec if any   |
| `chunk`, `module`, `declaringUnit`           | where the binding stays                                   |
| `status`, `owner`                            | `unclaimed` (a gap in the spec), or `owned` by that owner |

For an operation log the rows have only `module`, `publicName`, `binding`, `declaringUnits` and `readers`.

## Operation logs

A log is a nonempty JSON array of operations, applied in order. The whole log is decoded first, and an unknown or
misplaced field refuses it.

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

```sh
fixture="$PWD/devinfra/js/debundle/cli/fixtures/simple_move"
bb run "//devinfra/js/debundle" -- --equivalence-only "$fixture/entry.mjs" "$fixture/operations.json" "$PWD/split-output"
```

The [ledger example](examples/ledger/README.md) has moves and renames.

### Individual operations

`op` is `move` if omitted.

- **`move`** takes `units` out of their current module `source` into the new module `target`. Units are ordinals from 0
  of the top-level statements in the _original_ file. Each declarator of a declaration list counts, and so do imports
  and export lists. A unit keeps its number when it moves again. Targets must end in `.mjs`.
- **`batch`** (`moves`, `imports`) applies several moves as one step. Only its last layout is checked, so it may pass
  through layouts that would be refused. It declares `imports` itself, not on its moves.
- **`phases`** (`source`, `phases`, `imports`) is a batch that must keep the exact order in which all units run. A
  phase has `target`, `units` and `importOrder`. Even an exchange of two literals is refused
  ([test](tests/runtime/factory_order_test.mjs)).
- **`rename`** (`module`, `binding`, `to`) [respells a binding](#renaming-bindings).

Every step is compared with the original program, not with the step before it.

### Keep going past refusals

`--keep-going` skips each refused operation of a log. It needs an output directory and is not available with a spec or
with `--equivalence-only`. The verdict lists operation numbers from 1 in `accepted`, and `operation`, `request` and
`reason` in `refused`. An operation that depends on a skipped one is refused too. Running only the accepted operations
gives the same result ([proof](../checker/Graph/Transition.lean), `applyKeepGoing_replay`), if the refused ones did not
decide which files are [stand-ins](#untouched-modules-as-opaque-stand-ins).

## Input graph

Debundle follows the static imports of the entry. It takes side-effect, named and default imports of `.js` and `.mjs`
files. `export … from` and `export *` are not supported. Rewrite the first as an import and a local export list. The
host must load every file as an ES module, for example under `"type": "module"`.

A graph can have import cycles, in the input or in the output. A cycle that reads a binding too early is refused like
any other reordering. A new module can read a binding of an original module only if that module exports it.

**Facade.** If functions read private bindings that stay behind, first move the whole movable body into a new module,
say `main.mjs`. Then split that module. Its exports are free, so the original module gains none
([fixture](fixtures/import_cycles/facade/)).

### Entry in a subdirectory

All module names are relative to the graph root, and imports of files above it are refused. With a spec, the root
follows from the main chunk's path: `workers/entry.mjs` puts it above `workers/`. For a log it is the entry's directory,
unless `--graph-root DIR` names one above it ([test](tests/publication/graph_root_test.mjs)).

### Untouched modules as opaque stand-ins

In `--placement-only` mode, a dependency that no operation names is not lowered. It enters as one unknown statement with
the cells that it declares and imports ([`StandIn.lean`](../corejs/Opaque/StandIn.lean)). Providers of esbuild's
public-field helper are an exception: the helper's initializers are lowered. A module with a direct `eval` is refused.

**Premise.** Running the module and calling its functions reads and writes only its own bindings, its imports, and
objects that are reachable from them or were handed to the host.

### What can move

A unit is a whole top-level statement or one declarator. Any unit can move if the order check passes, including calls,
classes, destructuring, loops, `if`, `try` and `throw`. A statement that the model cannot run still moves as unknown
code. The limits:

- A module that assigns to a binding must contain its declaration, so writers move with it.
- An inline `export` moves only if the entry can still publish the same cells. A local declaration with
  `export { name }` is easier to move. `export default` stays.
- The methods of one object literal are one unit. So are all declarators of a destructuring declaration's pattern.
- Nothing passes an unknown statement, not even `const limit = 5`: if the statement throws, only one program has set
  `limit`.
- A direct `eval` or a top-level `await` refuses the module.
- Code that uses `import.meta`, or `import()` with a computed path, [stays](#dynamic-imports-and-importmeta).

[CoreJS coverage](../model/README.md) lists the syntax that the model runs. The [fixtures](fixtures/) and
[tests](tests/) show each case.

## Host section

The optional `host` section of a spec's config states what the program may assume about its host at the start. Without it
the checker assumes nothing. Add a line only when a refusal needs it, and only if it is true of your host.

```yaml
host:
  builtins: [ecmascript]
  globals:
    process: absent
  import_meta:
    env: absent
    resolve: by_path
    require: same_in_every_module
  modules:
    - node:fs
    - ws
  root_url: /$bunfs/root/
```

| Line                                        | Fact                                                                                                                                                                    |
| ------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `builtins: [ecmascript]`                    | The standard built-ins start with their standard properties, in a realm whose `globalThis` is an ordinary global object.                                                |
| `builtins: [ecmascript, window]`            | The program also starts in a page whose [standard globals](../intrinsics/README.md#globals-of-a-page) have their standard identity and type.                            |
| `globals.X: absent`                         | `typeof X` is `"undefined"`. With `builtins`, reading `globalThis.X` gives `undefined` too. It says nothing about reading `X` directly or about `"X" in globalThis`.    |
| `import_meta.K: absent`                     | No module's `import.meta` has the property `K`. Bun and a Vite dev server have `env`.                                                                                   |
| `import_meta.require: same_in_every_module` | `import.meta.require` with an absolute path does the same whichever module calls it. True of Bun for ES modules. A CommonJS file can see its caller in `module.parent`. |
| `import_meta.resolve: by_path`              | `import.meta.resolve` of a relative path [returns that file's URL](#dynamic-imports-and-importmeta). Needs `--equivalence-only`.                                        |
| `modules`                                   | The host supplies [these modules](#host-modules).                                                                                                                       |
| `root_url`                                  | The host serves the graph root [at this path](#absolute-import-paths).                                                                                                  |

Any other key or value is an error. For an operation log, `--host FILE.yaml` reads the same section from a file. It is
refused beside a spec. [Parser](../checker/Spec/Host.lean),
[test](tests/selectors/host_section_test.mjs)

### Host promises

Each line becomes one or more promises, the hypotheses of the proof
([`Promise.lean`](../corejs/HostContract/Promise.lean)). The verdict reports:

- `hostPromises`: every promise in force, with `id`, the exact `text`, and `impliedBy`.
- `hostPromisesUsed`: whether the proof needed any.
- `hostEntries`: every line, with `used: false` if the check would have gone the same way without it. A
  `host_lines_unused` warning names those. Without `--equivalence-only`, `builtins` and `globals` always count as used.

**`ecmascript` is about the start.** No code that ran before the program, such as a polyfill or a browser extension,
may have changed the built-in objects or the global names bound to them. The checker uses a promise only
[up to the first statement that it cannot follow](ALGORITHM.md#host-promises). If statements come after that one, a
warning names it. Up to there the checker treats the promised reads as fixed, so it refuses or stops at a program's own
write to one. It should follow the write instead: see [patches to built-ins](../plans/checker_steps.md#patches-to-built-ins) and the
[example](fixtures/writable_intrinsic/README.md).

Some facts need no promise, because ECMAScript fixes them: `Math.PI` is constant, and `Symbol.for` returns one symbol
per key.

### Host modules

`modules` names modules that are not files of the graph: `node:path`, `bun:ffi`, or a bare specifier such as
`fs/promises`. An entry that ends in `/`, such as `"@scope/"`, covers everything below it. An import of any other such
module is refused.

**Premise.** The host resolves the specifier to the same module whichever file asks. Evaluating it runs no file of the
graph, and it exports every name that the graph imports.

The checker treats the module as one unknown statement, and its exports as cells that later unknown code can write. The
default mode stops at it. An import list names `node:` and `bun:` modules by specifier and a bare one as
`host:fs/promises`. Namespace imports work only for host modules. [Test](tests/publication/host_modules_test.mjs)

### Absolute import paths

Bun writes imports of the bundle's own files as absolute paths such as `/$bunfs/root/chunk.js`. With
`root_url: /$bunfs/root/` the checker reads them as requests for files of the graph. Changed files import by relative
path. An absolute import outside the root URL is refused. [Test](tests/publication/base_url_test.mjs)

**Premise.** The host serves the input's and the output's directory at that path, so the absolute and the relative
request for a file load one module.

## Dynamic imports and `import.meta`

A unit whose location matters stays in its module:

| Use                                                                                                    | Can move                                                                              |
| ------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------- |
| `import("./path.mjs")`, a literal relative path                                                        | yes; the emitted path is rebased                                                      |
| `import()` of a literal path below `root_url`                                                          | yes                                                                                   |
| `import()` of a [listed host module](#host-modules), or of a template that starts with a listed prefix | yes                                                                                   |
| `import()` of any other computed path, or with options                                                 | no                                                                                    |
| `import.meta.url`                                                                                      | with `import_meta.resolve: by_path`; it becomes `import.meta.resolve("../entry.mjs")` |
| `import.meta.K`                                                                                        | with `import_meta.K: absent`                                                          |
| `import.meta.require("/absolute/path")`, a literal                                                     | with `import_meta.require: same_in_every_module`                                      |

The last three also need a module in which every use of `import.meta` is a plain read of `url`, `resolve` or a property
that the `host` section names. Code that writes to `import.meta` or passes it on could change it. In a browser without
an import map, a bare name that the browser rejects may be listed under `modules`, because the rejection is the same in
every file ([test](tests/publication/unresolved_dynamic_import_test.mjs)).

**Premises** for a graph that uses `import()` or `import.meta`:

- The output is served at the input's base URL, with the other files of the input directory unchanged.
- No request at run time names a file that only the split creates. Debundle checks this for literal paths and refuses
  such a target. Computed paths and lazily loaded files rely on the premise.
- Loading, timing and failures of modules are the same in both deployments.
- A moved function's source text may show its rebased path.

**`import_meta.resolve: by_path`** also promises that every original path keeps its exact URL, without redirects, query
strings, import maps or custom loaders, and that `import.meta.resolve` returns the URL of each relative path
synchronously, without throwing. The verdict records `importMetaResolve: by_path`. The checker cannot test either.

## Import order

A module's static imports, in order, are part of the layout, because they decide the order in which modules run. A
spec's `imports` lists and a log's `importOrder` (for the target) and `imports` (for modules that exist already) declare
them. Each list:

- is required, `[]` if empty. A log needs a row for the entry and for each existing source in every operation;
- may name a module from which nothing is read. That becomes a bare `import "./x.mjs"`;
- is never extended, reordered or repaired. A layout that needs a module missing from the list is refused, and so are
  duplicates, unknown modules and the module itself;
- stays with its module until an operation declares it again.

To run modules of a cycle in a chosen order, choose where the walk enters it. If `a` and `b` import each other, the
entry's list `[b, a]` enters at `b`, whose first import is `a`, so `a` runs first ([import cycles](../docs/import_cycles.md),
[fixtures](fixtures/lazy_cycles/)).

### Import depth

**Premise.** The host links and runs modules in ECMA-262 order with enough stack for the import depth: the most modules
on the linker's stack at once. A cycle of N modules in a chosen order
[needs depth N or more](../docs/import_cycles.md#depth).

`--max-import-depth N` checks the final graph in both file and annotated AST mode. It refuses a deeper graph
and names the deepest chain. It is off by default. Measured for a cyclic
chain ([probe](../debug/module_depth/)):

| Host                         | Passes | Throws `RangeError` |
| ---------------------------- | ------ | ------------------- |
| Chromium 159, default stack  | 2,500  | 3,000               |
| Node v24.22.3, default stack | 735    | 740                 |

Use about 2000 for browsers. Node needs `--stack-size=4000` to load 2,000. Firefox and Safari are not measured.

## Renaming bindings

`--renames=on` gives each moved binding the readable name from its spec. It is off by default. A log uses
`{"op": "rename", "module": "entry.mjs", "binding": "b", "to": "count"}`, where `binding` is the current spelling. Public
export names never change: the printer writes `export { count as b }`.

A rename changes presentation, not the checked program. JavaScript shows a spelling in the `name` of a function or class,
in its source text and in engine error messages. The output behaves like the input _written with the new names_
([contract](SPEC.md#acceptance)).

One refused rename refuses the whole run. A rename is refused if

- the binding is an import or parameter, not a top-level declaration of the module;
- an inline `export` publishes it, or a shorthand property uses it, because the public name or the key would change;
- opaque code may name a function or class after it;
- a `var` declaration would [redirect a write](ALGORITHM.md#refusals) from a catch parameter to the module binding;
- `to` is reserved, or already names a top-level binding, import, global or alias of the original module, wherever its
  parts are now;
- `to` names a nested binding in a unit that declares or uses the renamed binding; or
- syntax that the frontend does not model mentions either name.

[Remaining work](../plans/binding_identities.md)

## Verdict

The verdict is one JSON object on stdout.

| Exit | `status`                    | Meaning                                                      |
| ---- | --------------------------- | ------------------------------------------------------------ |
| 0    | `accepted` or `provisional` | published, or a trial that passed                            |
| 2    | `partial`                   | published without the operations that `--keep-going` skipped |
| 1    | `rejected`                  | nothing published; see `reason`                              |

- `mode` is `equivalence_only`, `certified_startup` or `placement_only`. `scope` is `files`, `ast`, `layout` or
  `selectors`. `guarantee` is always `all_outcomes`.
- With a spec, `moves[]` lists each owner's `units` and `members`, a map from unit to the original and readable names,
  and `renames[]` the renames. `checks[]` has the operations as they were checked.
- `warnings[]` names statements after which promises no longer hold, and unused host lines.

A refusal has:

| Field                         | Meaning                                                                                                               |
| ----------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `refusal.primaryCause`        | `unclaimed` (a gap in the spec), `owned_dependency` (the binding belongs to another owner), or `direct`               |
| `refusal.blocker`             | `export_mismatch` (public names or cells would change), `schedule_proof` (the orders are not proved equal), or absent |
| `refusal.missingDependencies` | [bindings left behind](#no-back-edges)                                                                                |
| `refusal.scheduleFailure`     | [which statements swapped and how the programs could differ](ALGORITHM.md#refusals)                                   |
| `refusal.implicated`          | positions from 1 of the batch's moves that the refusal names; a lead, not a complete list                             |
| `selectorFailure`             | [outcomes](../SPEC.md#outcomes) of the selectors that did not resolve, with `candidates`                              |
| `batchCheck`, `batchMoves`    | the step of a spec that failed                                                                                        |

To see a unit in a minified file, use `text.slice(...unit.source.range)` in JavaScript. Ranges are half-open UTF-16
offsets in the original `unit.source.module`. A unit that Debundle made has none.

For an order refusal, follow each `candidate.module` through `scheduleFailure.candidateOrder` by `firstImporter` to the
entry. This shows which import made the module run when it did. Then change that import list.

## Diagnostic frames after a split

`--frame-map` (`frame_map = True` in Bazel) adds `frameMap`, which maps the constructor calls in each changed file to
their original line and column. Debundle checks the pairs against both files. Pass the map to
`reporterParser(parse, frameMap, {source, output})` from [reporter_parser.mjs](reporter_parser.mjs). `source` and
`output` take a module path and return its deployed `url` and `sha256`. Use the returned parser for exception frames
_and_ for the stack keys of the debug-ID registry. It translates exact constructor positions, and the names of top-level
functions without nested functions. Other frames pass through. The hashes find stale files, but they do not protect the
map itself.

## Timing

`DEBUNDLE_PROFILE=1` prints `debundle-profile STAGE N ns` to stderr for each stage. `publish-write`,
`publish-readback` and `publish-verify` are parts of `publish`, so do not add them to it.

# Moving `import.meta` readers

Paths are relative to `devinfra/js/debundle/lean/`. The owner approved the host promise `import-meta-absent-env` on 2026-12-05. `WorkerPool` is undecided.

## Blockers

Measured on devel `8fd14f9592`, full spec, `browser-page` (bbr [`0d6749be`](https://app.buildbuddy.io/invocation/0d6749be-ebc6-491f-befa-e2ca67d6075a)): 12 owners / 158 units accepted, 49 refused. The spec does not claim these units yet. Once an owner claims them, `ModuleLocation.relocatable` is false and the move is refused (`unit N uses import() or import.meta and must stay`, in `Move.lean` and `Graph.lean`). Readers then cascade through [No back edges](../README.md#no-back-edges).

- **jotai and zustand** (`main.js` units 23–58 and 572–581): `(import.meta.env ? import.meta.env.MODE : void 0) !== "production"`, inside function bodies. `createStore()` runs at initialization. esbuild (`format: "esm"`) leaves the read in place, and a browser yields `undefined`.
- **`WorkerPool.create`** (editor unit 872, `q7`): `if (!import.meta.url || t.toString() === import.meta.url) throw …`. The argument comes from the lazily loaded `subset-worker.chunk.js`.

Neither is proof-internal. A moved reader reads another module's metadata object, and the theorem covers every host and world. [`main.md`](../../../integration/excalidraw/main.md) has the counterexamples for `env`. For `WorkerPool`, `create(<old or new module URL>)` behaves differently after the move. Admitting back edges to pinned jotai would also be wrong: esbuild emits `var J9=0` (`keyCount`), so a module evaluated before `main.js` would mint `atomNaN` keys.

## Host promises

Owner decisions of 2026-12-05:

- **One flat list.** A **host promise** is one named assumption. A bundle such as `standard-globals` is not a separate profile layer: it is a promise that implies finer promises. A run's assumptions are the promises given plus everything they imply.
- **No version suffixes.** Ids are plain names. If a promise's meaning ever changes, it gets a new name.

The pieces:

- **CLI:** `--host-promise ID`, repeatable, as a leading flag in every mode. A request's list of promises is equivalent. The Excalidraw targets pass `--host-promise import-meta-absent-env`.
- **Validation:** unknown ids are refused. A promise given twice, directly or through an implication, is refused. So are contradicting promises, meaning two that fix the same host read to different results.
- **Verdict:** `hostPromises` lists every promise in force, each with `id`, `text`, and `impliedBy`. `impliedBy` is `null` for a promise that was given directly.
- **Lean:** `inductive HostPromise | intrinsic (d : StableIntrinsic) | importMetaAbsent (key : String) | bundle (name : String) (implies : List HostPromise)`. `HostPromise.Worlds ps w` is `∀ p ∈ closure ps, p.Satisfied w`. Each move proves `Preserves (HostPromise.Worlds ps) source output`. Checks that use only stable intrinsics keep their statement and are lifted by monotonicity (`Preserves` is `∀ w, worlds w → …`).
- **Renames:**
  - `browser-page` became `standard-globals` (#22002). It is a bundle promise that implies `unreplaced-Math`, which was `Math.PI@2`: the global `Math` is the unreplaced `%Math%`.
  - Existing suffixed ids lose the suffix: `Math.PI@1` becomes `Math.PI`, `Object.defineProperty@1` becomes `Object.defineProperty`, `native-browser-record@1` becomes `native-browser-record`. Gaffer has no uses.
- A browser/DOM bundle is out of scope: no promise needs one yet.

## `import-meta-absent-env`

**Promise text.** Throughout the run, every module's `import.meta` object lacks an own property `env`. Its prototype is `null` (ECMA-262 `GetImportMeta`), so `import.meta.env` evaluates to `undefined` with no observable effects, in every module. HTML's `HostGetImportMetaProperties` provides only `url` and `resolve`.

**Lean.**

```lean
inductive HostRef | binding (name : String) | property (receiver key : String) | importMeta (key : String)
inductive HostValue | identity (name : String) | number (bits : UInt64) | undef

def HostPromise.Satisfied : HostPromise → World → Prop
  | .intrinsic d, w => d.Satisfied w
  | .importMetaAbsent key, w => w.StableRead (.importMeta key) .undef
```

Only with the promise in force, `import.meta.env` lowers to `readHostRef (.importMeta "env")`, which is the same expression in every module. The promise makes that lowering faithful: every module's actual read and the one modelled read return `undefined` without effects. That is why it is a hypothesis of `HostPromise.Worlds` rather than an axiom. Opaque units that contain the read rely on the same promise through the existing delegation premise. No `sorry`, no axioms.

**Syntactic check (Lean, over the source module, including nested functions).** Every `import.meta` is one of:

- `import.meta.url`;
- the callee object of `import.meta.resolve(…)`;
- `import.meta.env` in read position (not an assignment, update, `delete` or pattern target, and not a callee).

Anything else, such as bare `import.meta` passed as a value or `import.meta.env = …`, keeps readers of `env` in that module pinned. So no code can add `env` to the object. The target is a new module that holds only moved units.

**Relocation.** Under the promise, `ModuleLocation.relocatable` treats these `env` reads like the existing origin-relative `new URL(…, import.meta.url)`. Other `import.meta` uses keep pinning.

**Builds.** The promise holds for Excalidraw (esbuild ESM, no `import.meta.env` define), Tana web (Vite substitutes `import.meta.env` at build time; any leftover read sees `undefined`) and Claude web. It does not hold on Bun (the Claude CLI), which defines `import.meta.env`, or under a Vite dev server.

## `WorkerPool` (undecided)

The owner has not chosen. Nothing is implemented for either option, and the spec and tests assume neither. Today the units are unclaimed (editor 871–880; see `excalidraw-full`'s chain through `J7` and `t3`).

- **2c:** keep `workers.ts` and its readers in the chunk. No new trust.
- **2a:** emit a moved `import.meta.url` as `new URL("<source path from target>", import.meta.url).href`, the way moved `import()` specifiers are rewritten. Needs two promises: `URL` (the global `URL` is the intrinsic, with no effects) and `module-url-plain` (the source module's URL has no query or fragment). The output then keeps a bundling artifact instead of the source's own-URL check.
- A per-site promise about `create`'s argument is rejected: the checker cannot validate it.

## Steps

1. Done: composable premises, `--host-premise` (#22248, merged into #22002). Rebase #22002 onto devel.
2. #22270: `import-meta-absent-env`, with `HostRef.importMeta`, `HostValue.undef`, lowering, the escape check, relocation and fixtures. Rename the id without the suffix.
3. #22269: the Excalidraw targets pass the promise. Record before/after counts once the spec claims the jotai and zustand units (`spec/modules/main/vendor/{jotai,zustand}`).
4. Drop the existing suffixes (small PR off devel).
5. Promise model: one `HostPromise` with implications, `--host-promise` replacing `--host-profile` and `--host-premise`, and verdict `hostPromises`. A follow-up after #22002 and #22270.

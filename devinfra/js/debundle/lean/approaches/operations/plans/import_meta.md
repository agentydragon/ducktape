# Moving `import.meta` readers

Paths are relative to `devinfra/js/debundle/lean/`. The owner approved `import-meta-absent-env@1` as a separate premise on 2026-12-05. `WorkerPool` is undecided.

## Blockers

Measured on devel `8fd14f9592`, full spec, `browser-page` (bbr [`0d6749be`](https://app.buildbuddy.io/invocation/0d6749be-ebc6-491f-befa-e2ca67d6075a)): 12 owners / 158 units accepted, 49 refused. The spec does not claim these units yet. Once an owner claims them, `ModuleLocation.relocatable` is false and the move is refused (`unit N uses import() or import.meta and must stay`, in `Move.lean` and `Graph.lean`). Readers then cascade through [No back edges](../README.md#no-back-edges).

- **jotai and zustand** (`main.js` units 23–58 and 572–581): `(import.meta.env ? import.meta.env.MODE : void 0) !== "production"`, inside function bodies. `createStore()` runs at initialization. esbuild (`format: "esm"`) leaves the read in place, and a browser yields `undefined`.
- **`WorkerPool.create`** (editor unit 872, `q7`): `if (!import.meta.url || t.toString() === import.meta.url) throw …`. The argument comes from the lazily loaded `subset-worker.chunk.js`.

Neither is proof-internal. A moved reader reads another module's metadata object, and the theorem covers every host and world. [`main.md`](../../../integration/excalidraw/main.md) has the counterexamples for `env`. For `WorkerPool`, `create(<old or new module URL>)` behaves differently after the move. Admitting back edges to pinned jotai would also be wrong: esbuild emits `var J9=0` (`keyCount`), so a module evaluated before `main.js` would mint `atomNaN` keys.

## Composable host assumptions

A **premise** is one named, versioned assumption. A **profile** is a named bundle of premises. A run's assumptions are its profile's premises plus any premises given explicitly.

- **CLI:** `--host-profile NAME` (at most once) and `--host-premise ID` (repeatable), as leading flags in every mode. The Excalidraw targets pass `--host-profile standard-globals --host-premise import-meta-absent-env@1` (#22002 renames `browser-page` to `standard-globals`).
- **Validation:** unknown IDs are refused. A premise given twice, or already in the profile, is refused, and so are contradicting premises (premises that constrain the same read differently).
- **Verdict:** `hostProfile` becomes `hostAssumptions`: `profile` (or `null`), and `premises`, each with `id`, `text` and `source` (`profile:<name>` or `flag`).
- **Lean:** `inductive Premise | intrinsic (d : StableIntrinsic) | importMetaAbsent (key : String)`, with `Premise.Worlds ps w := ∀ p ∈ ps, p.Satisfied w`. Each move proves `Preserves (Premise.Worlds ps) source output`. Checks that use only stable intrinsics keep their statement and are lifted by monotonicity (`Preserves` is `∀ w, worlds w → …`).
- A browser/DOM profile is out of scope: no premise needs one yet.

## `import-meta-absent-env@1`

**Premise text.** Throughout the run, every module's `import.meta` object lacks an own property `env`. Its prototype is `null` (ECMA-262 `GetImportMeta`), so `import.meta.env` evaluates to `undefined` with no observable effects, in every module. HTML's `HostGetImportMetaProperties` provides only `url` and `resolve`.

**Lean.**

```lean
inductive HostRef | binding (name : String) | property (receiver key : String) | importMeta (key : String)
inductive HostValue | identity (name : String) | number (bits : UInt64) | undef

def Premise.Satisfied : Premise → World → Prop
  | .intrinsic d, w => d.Satisfied w
  | .importMetaAbsent key, w => w.StableRead (.importMeta key) .undef
```

Only with the premise in force, `import.meta.env` lowers to `readHostRef (.importMeta "env")`, which is the same expression in every module. The premise makes that lowering faithful: every module's actual read and the one modelled read return `undefined` without effects. That is why it is a hypothesis of `Premise.Worlds` rather than an axiom. Opaque units that contain the read rely on the same premise through the existing delegation premise. No `sorry`, no axioms.

**Syntactic check (Lean, over the source module, including nested functions).** Every `import.meta` is one of:

- `import.meta.url`;
- the callee object of `import.meta.resolve(…)`;
- `import.meta.env` in read position (not an assignment, update, `delete` or pattern target, and not a callee).

Anything else, such as bare `import.meta` passed as a value or `import.meta.env = …`, keeps readers of `env` in that module pinned. So no code can add `env` to the object. The target is a new module that holds only moved units.

**Relocation.** Under the premise, `ModuleLocation.relocatable` treats these `env` reads like the existing origin-relative `new URL(…, import.meta.url)`. Other `import.meta` uses keep pinning.

**Builds.** The premise holds for Excalidraw (esbuild ESM, no `import.meta.env` define), Tana web (Vite substitutes `import.meta.env` at build time; any leftover read sees `undefined`) and Claude web. It does not hold on Bun (the Claude CLI), which defines `import.meta.env`, or under a Vite dev server.

## `WorkerPool` (undecided)

Until the owner chooses, the spec leaves `workers.ts` and its readers (editor units 870–874) unclaimed, so they stay in the chunk.

- **2c:** keep `workers.ts` and its readers in the chunk. No new trust.
- **2a:** emit a moved `import.meta.url` as `new URL("<source path from target>", import.meta.url).href`, the way moved `import()` specifiers are rewritten. Needs two premises: `URL@1` (the global `URL` is the intrinsic, with no effects) and `module-url-plain@1` (the source module's URL has no query or fragment). The output then keeps a bundling artifact instead of the source's own-URL check.
- A per-site premise about `create`'s argument is rejected: the checker cannot validate it.

## Steps

1. `Premise`, `--host-premise`, validation and the verdict's `hostAssumptions` (no new premise). Stacked on #22002.
2. `import-meta-absent-env@1`: `HostRef.importMeta`, `HostValue.undef`, lowering, the escape check and relocation. Fixtures: a reader moves with the premise; it is refused without the premise, when its module writes `import.meta.env`, and when its module lets `import.meta` escape.
3. Excalidraw targets pass the premise. Record owner and unit counts before and after, with the spec claiming the jotai and zustand units.

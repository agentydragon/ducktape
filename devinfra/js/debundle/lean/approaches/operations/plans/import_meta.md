# Moving `import.meta` readers (proposal, awaiting owner approval)

Status: **proposal**. Nothing here is implemented. Both blockers need a change to what is assumed (class B); none has a purely proof-internal fix (class A). Paths are relative to `devinfra/js/debundle/lean/`.

## The two blockers

Excalidraw `operations_resolved --host-profile browser-page`, full spec, devel `8fd14f9592` (bbr [`0d6749be`](https://app.buildbuddy.io/invocation/0d6749be-ebc6-491f-befa-e2ca67d6075a)): 12 owners / 158 units accepted, 49 refused. On devel the spec claims neither jotai nor `workers.ts`, so their units are `unclaimed` today: `main.js` units 23–58 (jotai) and 572–581 (zustand, same guard), and editor 870–874 (`H1`, `K7`, `q7` = `WorkerPool`, `$1`, `J7` = `subsetWoff2GlyphsByCodepoints`). Five refusals already cite 861–874 as left-behind bindings. Once an owner claims these units, the pin check below refuses it, and its readers cascade.

### 1. jotai `import.meta.env` (main)

jotai 2.11.0 `esm/vanilla.mjs` and `esm/react.mjs` guard dev-only code with `(import.meta.env ? import.meta.env.MODE : void 0) !== "production"` in 11 places, all inside function bodies: `atom`'s `config.toString`, `createStore` (top-level `createStore()` calls run it at initialization), `getDefaultStore`, `useAtomValue`, `useSetAtom`, and store internals. esbuild with `format: "esm"` leaves `import.meta.env` untouched (our `//devinfra/js/debundle/excalidraw:bundle` defines only `process.env.NODE_ENV`), so `main.js` reads it at run time. In a browser it is `undefined`, so jotai runs its dev-mode branches.

**Refusal.** `MoveOperation.checkSelection` ([`Move.lean`](../../../EsmSplit/Approaches/Operations/Move.lean)) and the graph pin in [`Graph.lean`](../../../EsmSplit/Approaches/Operations/Graph.lean): `unit N uses import() or import.meta and must stay in its original module`. `ModuleLocation.dependent` is true and `relocatable` false because `readsImportMeta` sees `import.meta.env`. The jotai owner stays in `main.js`; every owner that calls `atom(…)` or `createStore()` then reads a binding left in the chunk and is refused by the back-edge rule ([No back edges](../README.md#no-back-edges), `status: refused`).

**Why it is not proof-internal.** `import.meta` is a fresh object per module record. ECMA-262 fixes its shape (`OrdinaryObjectCreate(null)`, then `HostGetImportMetaProperties` and `HostFinalizeImportMeta`), but which keys it has is host-defined, and code holding the object can add getters. Moving a reader changes which object it reads. [`main.md`](../../../integration/excalidraw/main.md) has the counterexamples: a host whose `env.MODE` is a getter over a live export, and a native control where a leaked metadata object gets a getter. The current theorem quantifies over every world, including those hosts, so no proof covers the move.

**What must be true for the move to be correct.** In the source module and the target module, `import.meta.env` evaluates to the same value with no effects at every point the reader can run. In an HTML host it is `undefined`: HTML's `HostGetImportMetaProperties` adds only `url` and `resolve`, the prototype is `null` (ECMA-262), and nothing else can add `env` unless the module itself writes it or lets the object escape.

### 2. Font-subset `WorkerPool` (editor)

Excalidraw `packages/excalidraw/workers.ts`, bundled as editor unit 872 (`q7`):

```js
static create(t, n = {}) {
  if (!t) throw new WorkerUrlNotDefinedError();
  if (!import.meta.url || t.toString() === import.meta.url) throw new WorkerInTheMainChunkError();
  return new WorkerPool(t, n);
}
```

The caller (`subset-main.ts`) passes `WorkerUrl` from the lazily loaded `subset-worker.chunk.js` (`import.meta.url ? new URL(import.meta.url) : undefined`), obtained through `await import("./subset-worker.chunk.js")`. The relative `import()` already moves ([Dynamic imports](../README.md#dynamic-imports-and-importmeta)); the `import.meta.url` comparison does not.

**Refusal.** Same check: `import.meta.url` outside `new URL("<origin-relative>", import.meta.url)` is not `relocatable`. The `workers.ts` owner stays; owners that read `WorkerPool`, its error classes or their readers (subset-main, fonts) cascade through the back-edge rule.

**Why it is not proof-internal.** This is a real behavior change, not a proof gap. After a move `import.meta.url` is the new module's URL. `create(new URL(<old chunk URL>))` throws before the move and succeeds after; `create(new URL(<new module URL>))` the reverse. The argument comes from a lazily loaded module, which the model treats as the world, so every world may pass either URL. Equivalence holds only given a fact about the argument (it is never the source's or target's URL), which needs a premise.

## Classification

| Fix                                                                | Class | Why                                                                                  |
| ------------------------------------------------------------------ | ----- | ------------------------------------------------------------------------------------ |
| Move a reader of `import.meta.env` (jotai)                         | B     | Host premise: the key is absent from every module's metadata object.                 |
| Move a reader of `import.meta.url` comparing it with a world value | B     | Premise about values the world passes, or an output rewrite plus URL premises.       |
| Keep pinned units in the chunk and let moved owners import them    | B     | Changes the owner's back-edge rule (2026-12-04) and, for jotai, is wrong: see below. |

I found no class A extension: each fix needs a statement that some host or caller cannot do what the current worlds may do.

## Proposal 1: `import-meta-absent-env@1` in the `browser-page` profile

### Premise

Add a host-profile premise beside `Math.PI@1`:

> `import-meta-absent-env@1`: throughout the run, every module record's `import.meta` object has no own property `env`, and its prototype is `null`. So `import.meta.env` evaluates to `undefined` with no observable effects, in every module.

The `null` prototype is ECMA-262 (§ 13.3.12.1.1 `GetImportMeta`) and goes into the model. Absence of the key is the host premise: HTML's `HostGetImportMetaProperties` returns `url` and `resolve` only, and `HostFinalizeImportMeta` does nothing. The premise does not cover `import.meta.url` or `resolve`.

Lean shape (the current `StableIntrinsic` returns only identities and Numbers):

```lean
-- Value.lean
inductive HostRef where
  | binding (name : String)
  | property (receiver key : String)
  /-- `import.meta.<key>` in any module of the deployment: one observation, not per module. -/
  | metaProperty (key : String)

inductive HostValue where
  | identity (name : String)
  | number (bits : UInt64)
  | undef

-- ImportMetaPremise.lean
structure MetaAbsent where
  id : String          -- "import-meta-absent-env@1"
  key : String         -- "env"

def MetaAbsent.Satisfied (d : MetaAbsent) (w : World) : Prop :=
  w.StableRead (.metaProperty d.key) .undef

-- The profile's worlds: the existing descriptors plus these.
abbrev HostProfileWorlds (ds : List StableIntrinsic) (ms : List MetaAbsent) (w : World) : Prop :=
  StableIntrinsic.Worlds ds w ∧ ∀ m ∈ ms, m.Satisfied w
```

The `Preserves` statement does not change shape. It is instantiated, as for `Math.PI@1`, at the worlds satisfying the profile.

### Checks

Lowering under the premise:

- `import.meta.env` (static key, read position) lowers to `readHostRef (.metaProperty "env")`, the same expression in every module. Under `Satisfied` it evaluates to `undefined` without effects (a lemma like `StableIntrinsic.evalRead_ok`), so `import.meta.env ? import.meta.env.MODE : void 0` evaluates to `undefined`, and the `MODE` read is never reached.
- `ModuleLocation.relocatable` accepts a unit whose only `import.meta` uses are these reads, with or without the existing relative `import()` requests.

Syntactic side conditions, checked in Lean over the source module and the emitted target, including nested functions:

- Every `import.meta` occurrence is `import.meta.url`, a call `import.meta.resolve(…)`, or `import.meta.env` in read position (not an assignment, update, `delete` or destructuring target, and not a call's callee). So no code can reach a module's metadata object to add `env`. Another module can reach it only if this module lets it escape, which these rules exclude.
- The target is a new module whose only `import.meta` uses come from the moved units.

### Scope and surfacing

- Offered only by `--host-profile browser-page`, which already names an HTML page host. Without it, readers stay pinned as today.
- The verdict's `hostProfile.premises` lists `import-meta-absent-env@1` with the text above, like `Math.PI@1`. As today it lists the premises offered to every move, not which moves needed them. A follow-up could add a per-move `premisesUsed` list. It is not required here.

### Soundness for our builds

- **Excalidraw** (`//devinfra/js/debundle/excalidraw:bundle`): esbuild ESM, browser platform, no `import.meta.env` define. The literal read survives, so the page sees `undefined`. Holds.
- **Tana web** (Vite production build): Vite replaces `import.meta.env` and `import.meta.env.*` at build time, so the published chunks should not contain it. Any that remain run in a browser and see `undefined`. Holds. Check the Tana snapshot with the same census before relying on it.
- **Claude web**: browser. Holds.
- **Claude CLI (Bun)**: does **not** hold. Bun defines `import.meta.env` (an alias of `process.env`). The CLI must not use `browser-page`.

### Risks

- A deployment that serves the output through a dev server injecting `import.meta.env` (Vite dev) breaks the premise. It is not the production deployment of any input above.
- A downstream bundler re-bundling the debundled output may substitute `import.meta.env`. It substitutes the moved and unmoved reads the same way, so the moved code still agrees.
- jotai's dev branch writes `globalThis.__JOTAI_DEFAULT_STORE__` and calls `console.warn`. These are ordinary effects that the schedule checks already handle. The premise does not touch them.

### Alternatives

- **Treat `import.meta.env` as a bundler-substituted constant.** Wrong for this bundle: esbuild did not substitute it, so it is a run-time read. Substitution belongs to the build, and the input already shows its result.
- **Spec side: keep jotai in the leftover chunk.** Costs the 17 cascading `main` owners. Admitting back-edge reads of the pinned `atom` would also be wrong. esbuild turns top-level `let keyCount` into `var`, so a moved owner calling `atom` during initialization, before `main.js` evaluates, would see `keyCount === undefined` and mint `atomNaN` keys.
- **Model per-module metadata objects** (the receiver-cell route in [`main.md`](../../../integration/excalidraw/main.md)). This avoids a premise only for _retained_ readers. A moved reader still reads another object, so it still needs a premise.

### Recommendation

Adopt `import-meta-absent-env@1` in `browser-page`, with the syntactic no-escape check. It is HTML's documented behavior, narrow (one key, one profile) and listed in the receipt. It unblocks jotai without any rewrite of the source.

## Proposal 2: `import.meta.url` readers that move (`WorkerPool`)

### Option 2a: rewrite to the source module's URL (recommended if any)

Emit each moved `import.meta.url` as `new URL("<path of source from target>", import.meta.url).href`, the way moved `import()` specifiers are already rewritten. Premises:

- the existing deployment premise: the output tree is served at the input's base URL;
- `URL@1`, a stable-intrinsic premise: the global `URL` is the intrinsic constructor, and constructing it and reading `href` have no effects beyond returning the resolved string;
- `module-url-plain@1`: the source module's `import.meta.url` has no query or fragment. Resolution drops them, so a module loaded as `chunk.js?v=3` would break the premise.

Lean: under these premises the rewritten expression at the target lowers to the same `.host "import.meta.url <source path>"` value as the original at the source. The output check compares the rewritten syntax as it already does for `import()` specifiers. Function source text (`toString`) shows the rewrite, which is an existing premise for specifiers.

Cost: the emitted `workers.ts` no longer reads like the original (`t.toString() === new URL("../chunk-PN7KOLDJ.js", import.meta.url).href`), and it keeps a bundling artifact (the comparison against the chunk's URL) instead of recovering the source's own-URL check.

### Option 2b: a per-site premise about the argument

Declare in the spec, per unit, that the world never passes the source's or target's URL to this comparison. This is a bespoke trusted fact that the checker cannot validate, since the argument comes from a lazily loaded module through a promise. **Not recommended.**

### Option 2c: spec side, keep `WorkerPool` in the chunk

Exclude unit 872 (`--exclude editor::<workers owner>`, or split the owner). Its readers still cascade under the back-edge rule. Admitting deferred-only back edges into the chunk would need a separate owner decision. A function body reading `WorkerPool` only runs after initialization, so the cycle would be benign here, unlike jotai's.

### Recommendation

Decide 2a or 2c by priority. 2a is general (any moved `import.meta.url` reader, about 300 top-level sites corpus-wide per [`SUPPORT.md`](../../../SUPPORT.md)) and needs three named premises. 2c needs no premise but leaves the font-subset owners in the chunk. Do not adopt 2b.

## Asked of the owner

1. Approve `import-meta-absent-env@1` as a `browser-page` premise, with the no-escape syntactic check.
2. Choose 2a (rewrite plus `URL@1`, `module-url-plain@1`) or 2c (keep `workers.ts` in the chunk) for `WorkerPool`.

# Debundle CLI: acceptance contract

Required contract for `//devinfra/js/debundle`. The
[current CLI](README.md), proof audits and fixtures use the
same suspending machine. The [plan](../plans/checker_steps.md) describes steps not built yet.

## Target

Input: the chunks of one captured deployment and an authored YAML selector spec resolved against those chunks. Output: readable JavaScript modules at the paths declared by the spec. A reviewer can start at an output such as `settings/store.js`, find the source units it owns, and see which check admitted each changed binding or evaluation boundary.

The deployment also defines which public entry URLs clients may use, how their imports resolve, and which loader or host assumptions the claim needs. A claim about a later chunk request needs evidence beyond equality of the two initialization runs. [Public clients and deployment realization](../docs/import_guarantees.md).

### The author chooses the placement

[Placement planning is out of scope](../SPEC.md#placement-planning-is-out-of-scope).
Resolve selectors once. Freeze one layout of whole top-level statements,
including each owner, binding, public name and [ordered request row](../SPEC.md#declared-module-imports).
Require every relevant row, including entry and empty lists (`[]`).
Reject omission, invalid coverage or changed order. A failed
plan does not authorize inference, reordering, serial fallback
or retaining requests for another attempt. Refuse the split without
publication if any required fact is missing.

Resolve the selected moves and module declarations together in
`Resolved.ChunkPlan.layout`. `LinkedGraph.applyLayout` checks that complete
layout against the original graph. Apply readable renames as an ordered suffix
after placement; a rename does not create another placement or acceptance
step. The JSON verdict reports the resolved moves, rename suffix, checks, and
startup guarantees when available.

### What success must mean

The CLI and Bazel action must enforce the same [acceptance checks](#acceptance)
on the actual files. Report the entry, host premises, display, guarantee
and startup witness. For JavaScript, test parsing, lowering, machine and
host behavior against native execution. The proof itself covers CoreJS.

**Default publication gate.** Require machine `all_outcomes` and a normal
source checkpoint followed by a successful FIFO drain at the final display
and chosen budget in an admitted world. Transfer both states to the
reinstalled output in the same world and display, at a bound of its own. Matching stops, throws,
exhaustion or a successful prefix cannot witness normal startup. A timeout
or missing evidence blocks publication. Startup certification makes no
claim about calls or loads after the drain. They need their own evidence.

`--placement-only` explicitly requests the exploratory contract described below. It checks the layout the same way but can publish it with an incomplete reference execution. The Bazel rule defaults to certified publication. [Certified startup](STARTUP.md)

### Extending the guarantee

Equivalence for [later calls](../plans/checker_steps.md#later-calls) is a research objective. It does not gate certified startup. Extend coverage
one claim at a time, stating which calls, replies and observations the
proof covers. A stronger claim needs its own evidence on the installed
output before the verdict can advertise it. Keep the existing checks for
every guarantee already offered.

### Contiguous modules are not a requirement

Owner decision (2026-12-04): nothing in the splitter, the debundle CLI, the selector resolver or the spec format may require each output module to be a contiguous run of source units. Rollup-style bundles often emit modules contiguously, and the Tana and Excalidraw specs may end up contiguous, but that is not evidence that every capture or every readable split is. Keep non-contiguous placement expressible and checkable:

- Treat contiguity as a heuristic or a diagnostic, never as an acceptance condition or a format restriction.
- Prefer designs that work for interleaved owners; where a shortcut only works for contiguous runs, keep the general path and make the shortcut an optimization.
- A change that would make non-contiguous specs hard to support later (schema, selector semantics, checker premises) needs the owner's sign-off first.

**Writable built-ins (target contract).** The deployment may specify that a global or method has its standard value at entry. A write in the supplied program is part of the execution: later reads through the same object must see the replacement, and a previously saved reference must still denote the old value. When preservation across a write or an intervening call cannot be established, refuse the move before publishing. The ECMAScript promise currently requires stable reads throughout initialization, which [falls short of this contract](../plans/checker_steps.md#patches-to-built-ins). When comparing orders, the checker uses it only up to the first statement it cannot follow, such as an unmodeled store or a call ([regression and limits](fixtures/writable_intrinsic/README.md)).

## Acceptance

Compare the original installed program `P` with the reinstalled candidate
`Q`, never just the preceding move. Check that every executable unit occurs
once at its specified owner. Check the actual links, entry exports and
the resolved public name and live cell pairs of every original module.
Preserve lookup for unique names. Check each host assumption after
filtering for writes: every world admitted by the advertised promises
must satisfy the effective premises used in the proof.

**Machine `all_outcomes`.** For every such world `w`, every common display
`d` and every result `r` other than fuel exhaustion, require both:

```text
StartupEnds w d P r ↔ StartupEnds w d Q r
Ends w d P r ↔ Ends w d Q r
```

Each says that some step bound gives `r`. A larger bound never changes a
result, so `r` is unique, and one program runs forever only if the other
does. The number of steps is not compared. `r` covers the whole result,
including state where present. Keep effects, identities, pending jobs,
throws, stops and promise violations distinct.
[Transfer](../checker/Statement/Checkpoint.lean) runs the same jobs from
the equal pre-drain results. Only normal returns drain. Final equality
alone can lose the checkpoint.

`all_outcomes` is the only guarantee (owner decision, 2026-12-24). It compares
the whole memory, so it can refuse a split whose only difference is state that
nothing can reach. [Open decision](../plans/checker_steps.md#open-decision)

**Equivalence without startup (`--equivalence-only`)** (owner decision,
2026-12-23). This mode requires the same `all_outcomes` proof without a normal
reference run. Without a [`host` section](README.md#host-section) the claim covers every world. Each named
promise limits it to worlds that keep the promise, and the verdict lists them in
`hostPromises`. Never add one implicitly. The claim is about clients of the
original entry: code that imports a new module of the split directly after its
startup failed can see the difference. An external module that imports the entry
back and reads its exports during startup is not modeled.

**Renamed spellings (presentation)** (owner decision). A binding carries an identity; its spelling is presentation. A rename changes only the presentation, never the checked CoreJS program. JavaScript exposes a spelling in the `name` of a function or class named after the binding (SetFunctionName), in engine error text and in source text. CoreJS reads the first two from the presentation. Compare the machine runs under every common presentation. So a renamed output is guaranteed to behave as the **input would if it were written with the new spellings**: a renamed function's `name` changes in the output exactly as it would in that respelled input. It is not guaranteed to behave as the input as originally spelled when the program depends on those names, e.g. `registry[cls.name] = cls`. Renames are accepted on this contract; they are not refused because a name might be read. Source text (`Function.prototype.toString`) and stack traces are not modeled: reaching `toString` stops the run. [Renaming bindings](README.md#renaming-bindings)

**Stand-in premise, reading (i)** (owner decision, 2026-12-05). A world that stands for a browser runs each [stand-in](README.md#untouched-modules-as-opaque-stand-ins) as its JavaScript, so it calls back the lowered functions the stand-in is handed, and those callbacks run in CoreJS. A guarantee covers a real run only up to the first stop such a faithful world reaches, including stops inside callbacks. A world that reproduces a stand-in's visible behavior without calling back does not count toward coverage.

A refusal leaves the destination unchanged. It says the checker lacks
evidence, not that the layout is wrong.

**Publication boundary.** Reparse the complete staged tree before promotion.
Validate paths, placement, exact request order and written imports against
the frozen intent. Check pre-lowering obligations, decode and reinstall
templates. Tie the evidence to this very output and entry, including
any deployment requirements. Production and fixtures must use the same
checked path. [Artifact check](../corejs/Modules/ConstructedOutput.lean)

## Trusted and tested

The theorems quantify over CoreJS execution. Applying them to JavaScript relies on the parser, binding annotations, lowering and the CoreJS model. The model gives each top-level statement and function only the bindings of its free names, so [`Stmt.free`](../corejs/Syntax/Basic.lean) must list every name the code can use. [`UnitMatchTest`](../corejs/Equivalence/UnitMatchTest.lean) runs each statement form with the whole module scope as well. Lean's kernel checks the proofs at build time. The compiled checker, filesystem operations and runtime are part of the implementation boundary. Node and browser tests exercise particular observations. [CoreJS tests](../model/README.md) · [Import and deployment guarantees](../docs/import_guarantees.md)

## Extending coverage

Represent each new premise as local, checkable evidence tied to a source unit, binding or order constraint, checked against the actual linked schedule. Test combinations, alternative valid evidence, and a near miss where the precondition matters. Keep workload-specific observations in fixtures.

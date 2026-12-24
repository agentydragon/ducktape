# Debundle CLI: acceptance contract

Required contract for `//devinfra/js/debundle`. The
[current CLI](README.md), proof audits and fixtures use the
same suspending machine. The [plan](PLAN.md#current-priorities)
tracks outstanding differences between the current checks and this contract.

## Target

Input: the chunks of one captured deployment and either a log of operations (moves, batches, renames) or an authored selector spec resolved against those chunks. Output: readable JavaScript modules at the paths the operations name. A reviewer can start at an output such as `settings/store.js`, find the source units it owns, and see which check admitted each changed binding or evaluation boundary.

The deployment also defines which public entry URLs clients may use, how their imports resolve, and which loader or host assumptions the claim needs. A claim about a later chunk request needs evidence beyond equality of the two initialization runs. [Public clients and deployment realization](../docs/import_guarantees.md). Deployment-level evidence not yet met: [debundle PLAN § Deployment-level evidence](PLAN.md#deployment-level-evidence).

### The author chooses the placement

[Placement planning is out of scope](../SPEC.md#placement-planning-is-out-of-scope).
Resolve selectors once. Freeze one layout of whole top-level statements,
including each owner, binding, public name and [ordered request row](../SPEC.md#declared-module-imports).
Require every relevant row, including entry and empty lists (`[]`).
Reject omission, invalid coverage or changed order. Neither a failed
plan nor weak evidence authorizes inference, reordering, serial fallback
or retaining requests for another attempt. Refuse the split without
publication if any required fact is missing.

### What success must mean

The CLI and Bazel action must enforce the same [acceptance checks](#acceptance)
on the actual files. Report the entry, host premises, display, strength
and startup witness. For JavaScript, test parsing, lowering, machine and
host behavior against native execution. The proof itself covers CoreJS.

**Default publication gate.** Require machine `all-outcomes` and a normal
source checkpoint followed by a successful FIFO drain at the final display
and chosen budget in an admitted world. Transfer both states to the
reinstalled output at those same parameters. Matching stops, throws,
exhaustion or a successful prefix cannot witness normal startup. A timeout
or missing evidence blocks publication. Startup certification makes no
claim about calls or loads after the drain. They need their own evidence.

`--placement-only` explicitly requests the exploratory contract described below. It can publish a placement preview with a weaker guarantee or an incomplete reference execution. The Bazel rule defaults to certified publication. [Certified startup](README.md#certified-startup)

### Extending the guarantee

[Client-interaction equivalence](PLAN.md#research-client-interaction-equivalence)
is a research objective. It does not gate certified startup. Extend coverage
one claim at a time, stating which calls, replies and observations the
proof covers. A stronger claim needs its own evidence on the installed
output before the verdict can advertise it. Keep the existing checks for
every guarantee already offered.

### Contiguous modules are not a requirement

Owner decision (2026-12-04): nothing in the splitter, the debundle CLI, the selector resolver or the spec format may require each output module to be a contiguous run of source units. Rollup-style bundles often emit modules contiguously, and the Tana and Excalidraw specs may end up contiguous, but that is not evidence that every capture or every readable split is. Keep non-contiguous placement expressible and checkable:

- Treat contiguity as a heuristic or a diagnostic (e.g. the resolver's `sandwiched` spec-gap rows), never as an acceptance condition or a format restriction.
- Prefer designs that work for interleaved owners; where a shortcut only works for contiguous runs, keep the general path and make the shortcut an optimization.
- A change that would make non-contiguous specs hard to support later (schema, selector semantics, checker premises) needs the owner's sign-off first.

**Writable built-ins (target contract).** The deployment may specify that a global or method has its standard value at entry. A write in the supplied program is part of the execution: later reads through the same object must see the replacement, and a previously saved reference must still denote the old value. When preservation across a write or an intervening call cannot be established, refuse the move before publishing. The ECMAScript promise currently requires stable reads throughout initialization. A top-level property store or deletion through a resolved global or a copied lexical binding withdraws the conflicting property evidence from the schedule proof. For a direct capture of `Object.defineProperty` crossing a potentially effectful unit, the checker requires a proof independent of stable host reads ([regression and limits](fixtures/writable_intrinsic/README.md)).

## Acceptance

Compare the original installed program `P` with the reinstalled candidate
`Q`, never just the preceding move. Check that every executable unit occurs
once at its specified owner. Check the actual links, entry exports and
the resolved public name and live cell pairs of every original module.
Preserve lookup for unique names. Check each host assumption after
filtering for writes: every world admitted by the advertised promises
must satisfy the effective premises used in the proof.

**Machine `all-outcomes`.** For every such world `w`, every common display
`d` and every original budget `n` (including zero and one), require both:

```text
beforeJobs w d n P = beforeJobs w d n Q
Machine.runProgram w d n P = Machine.runProgram w d n Q
```

Equality covers the whole result, including state where present. Keep
effects, identities, pending jobs, throws, stops, promise violations and
fuel exhaustion distinct. [Transfer](../checker/Checker/Machine/Checkpoint.lean)
binds the equal pre-drain results to the same `Machine.drainJobs n n`.
Only normal returns drain. Final equality alone can lose the checkpoint.
Neither an offset nor the reference budget alone proves these equations.

**Weaker observations.** For the same worlds and displays use
[the machine relations](../EsmSplit/CoreJS/Equivalence/SuspendingEquivalence.lean).
`endings` compares reachable normal states in full and observed user
throws at sufficient budgets. `up-to-stop` additionally compares model
stops and uncaught engine errors. Preserve observable effects and the
heap reachable through the built-ins, the global object, exposed objects
and queued jobs. Equal diagnostic text or equal exhaustion at every small
budget is not required. No observation extends beyond a stop. Prove the
requested strength on the fixed pair.

**No observable difference (`--equivalence-only`)** (owner decision,
2026-12-23). This mode accepts `all-outcomes` or `up-to-stop`. Without
`--host-promise` the claim covers every world. Each named promise limits it to
worlds that keep the promise, and the verdict lists them in `hostPromises`.
Never add one implicitly. After a startup that throws or stops, the split may differ
only in state that no surviving code can reach. For example, a private
constant may be initialized before a call that throws, when nothing that
outlives the throw refers to it. A callback on a prototype, a global, a
queued job, the thrown value or an object given to the host counts as
surviving code. Normal completion must still give the whole state. The
claim is about clients of the original entry: code that imports a new
module of the split directly after its startup failed can see the difference.
As with every proof here, an external module that imports the entry back and
reads its exports during startup is not modeled.
The verdict reports the proved strength in `guarantee`. `endings` evidence
is for explicit preview only. Certified startup still needs its own
exact evidence, and weaker evidence never rescues its refusal.

**Renamed spellings (presentation)** (owner decision). A binding carries an identity; its spelling is presentation. A rename changes only the presentation, never the checked CoreJS program. JavaScript exposes a spelling in the `name` of a function or class named after the binding (SetFunctionName), in engine error text and in source text. CoreJS reads the first two from the presentation. Compare the machine runs under every common presentation. So a renamed output is guaranteed to behave as the **input would if it were written with the new spellings**: a renamed function's `name` changes in the output exactly as it would in that respelled input. It is not guaranteed to behave as the input as originally spelled when the program depends on those names, e.g. `registry[cls.name] = cls`. Renames are accepted on this contract; they are not refused because a name might be read. Source text (`Function.prototype.toString`) and stack traces are not modeled: reaching `toString` stops the run. [Renaming bindings](README.md#renaming-bindings)

**Stand-in premise, reading (i)** (owner decision, 2026-12-05). A world that stands for a browser runs each [stand-in](README.md#untouched-modules-as-opaque-stand-ins) as its JavaScript, so it calls back the lowered functions the stand-in is handed, and those callbacks run in CoreJS. A guarantee covers a real run only up to the first stop such a faithful world reaches, including stops inside callbacks. A world that reproduces a stand-in's visible behavior without calling back does not count toward coverage.

A refusal leaves the destination unchanged. It says the checker lacks
evidence, not that the layout is wrong.

**Publication boundary.** Reparse the complete staged tree before promotion.
Validate paths, placement, exact request order and written imports against
the frozen intent. Check pre-lowering obligations, decode and reinstall
templates. Tie the evidence to this very output and entry, including
any deployment requirements. Production and fixtures must use the same
checked path. [Artifact check](../EsmSplit/CoreJS/Modules/ConstructedOutput.lean)

For the supported split of a nullary writer that assigns a numeric literal to an immutable binding,
the checker also compares the physical output with the planned program **before** common lowering.
The parser must report exactly the certified imported assignment. Both exported names must resolve
to their original live addresses. The source and output proofs start from their own completed startup
states: a direct call with an undefined receiver and any arguments exhausts fuel below 11;
otherwise it throws `TypeError` without changing its store. This proof does not cover a callback on
the right-hand side, other receivers, or intervening client mutations. It is the only
accepted layout rule with a proof about a call after startup. No option certifies later calls to a
function the host retains.

## Trusted and tested

The theorems quantify over CoreJS execution. Applying them to JavaScript relies on the parser, binding annotations, lowering and the CoreJS model. Lean's kernel checks the proofs at build time. The compiled checker, filesystem operations and runtime are part of the implementation boundary. Node and browser tests exercise particular observations. [CoreJS tests](../model/README.md) · [Import and deployment guarantees](../docs/import_guarantees.md)

## Extending coverage

Represent each new premise as local, checkable evidence tied to a source unit, binding or order constraint, checked against the actual linked schedule. Test combinations, alternative valid evidence, and a near miss where the precondition matters. Keep workload-specific observations in fixtures. Earlier design and workload measurements: [historical PLAN](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md).

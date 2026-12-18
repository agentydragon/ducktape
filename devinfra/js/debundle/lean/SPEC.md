# Operations CLI: acceptance contract

What `//devinfra/js/debundle/lean:operations` guarantees for an accepted run. Behavior and formats: [operations README](operations/README.md). Open work: [operations PLAN](operations/PLAN.md).

## Target

Input: the chunks of one captured deployment and either a log of operations (moves, batches, renames) or an authored selector spec resolved against those chunks. Output: readable JavaScript modules at the paths the operations name. A reviewer can start at an output such as `settings/store.js`, find the source units it owns, and see which check admitted each changed binding or evaluation boundary.

The deployment also defines which public entry URLs clients may use, how their imports resolve, and which loader or host assumptions the claim needs. A claim about a later chunk request needs evidence beyond equality of the two initialization runs. [Public clients and deployment realization](docs/import_guarantees.md). Deployment-level evidence not yet met: [operations PLAN § Deployment-level evidence](operations/PLAN.md#deployment-level-evidence).

### The author chooses the placement

[Placement planning is out of scope](../SPEC.md#placement-planning-is-out-of-scope).
Resolve the YAML first, then check that exact assignment. A proof failure
cannot change a selector match, move a declaration to a different owner,
split an explicitly requested group or relax an authored import list.
The default run either certifies and publishes the requested split or
refuses without publishing. An explicitly requested partial run must
account for excluded and refused requests separately.

### What success must mean

Target for both the Operations CLI and the Bazel action: exit zero and publish the checked output only when the input and reread output are observationally equivalent throughout the stated execution contract. The verdict must identify the entries, observations, checkpoints and host premises it covers. A synchronous module-initialization certificate does not cover later calls, jobs or lazy loads. For JavaScript, the evidence is the CoreJS theorem **and** conformance tests of the parser, lowering, evaluator and host behavior against native execution; the theorem alone is about CoreJS.

A prefix ending at an unmodeled operation is useful as a diagnostic, but is **insufficient for success**. Even `all-outcomes` can relate two identical `unknown` results. An exhausted bound or a declined host request supplies no evidence about what follows. For a contract that promises normal startup in one deployment, establish a normal source ending in that modeled deployment and use preservation to prove the same ending and state for the published candidate. For a claim over a class of worlds or client calls, discharge the obligation over that class; one successful replay does not suffice. A modeled JavaScript exception can be a specified observable outcome; it cannot witness a promise of normal startup.

**Default publication gate.** The CLI requires `all-outcomes` for the final layout and a typed witness that the original entry returns normally in a modeled world satisfying the selected host premises. Exact equivalence transfers that execution, including its final state, to the candidate. The stock CLI executes the static dependency graph in the reference world. A deployment runner can supply its own admitted world and execution witness. An unsupported operation, an uncaught throw, exhausted fuel, a wall-clock timeout or missing host evidence prevents certification. File-output mode also reparses the emitted tree before publication. The verdict records the mode, final proof strength and successful startup certificate.

`--placement-only` explicitly requests the exploratory contract described below. It can publish a placement preview with a weaker guarantee or an incomplete reference execution. The Bazel rule defaults to certified publication. [Certified startup](operations/README.md#certified-startup)

### Extending the guarantee

[Client-interaction equivalence](operations/PLAN.md#research-client-interaction-equivalence)
is a research objective. It does not gate certified startup. Extend coverage
one claim at a time, stating which calls, replies and observations the
proof covers. A stronger claim needs its own evidence on the installed
output before the verdict can advertise it. Keep the existing checks for
every guarantee already offered.

### Contiguous modules are not a requirement

Owner decision (2026-12-04): nothing in the splitter, the operations CLI, the selector resolver or the spec format may require each output module to be a contiguous run of source units. Rollup-style bundles often emit modules contiguously, and the Tana and Excalidraw specs may end up contiguous, but that is not evidence that every capture or every readable split is. Keep non-contiguous placement expressible and checkable:

- Treat contiguity as a heuristic or a diagnostic (e.g. the resolver's `sandwiched` spec-gap rows), never as an acceptance condition or a format restriction.
- Prefer designs that work for interleaved owners; where a shortcut only works for contiguous runs, keep the general path and make the shortcut an optimization.
- A change that would make non-contiguous specs hard to support later (schema, selector semantics, checker premises) needs the owner's sign-off first.

**Writable built-ins (target contract).** The deployment may specify that a global or method has its standard value at entry. A write in the supplied program is part of the execution: later reads through the same object must see the replacement, and a previously saved reference must still denote the old value. When preservation across a write or an intervening call cannot be established, refuse the move before publishing. The ECMAScript promise currently requires stable reads throughout initialization. A top-level property store or deletion through a resolved global or a copied lexical binding withdraws the conflicting property evidence from the schedule proof. For a direct capture of `Object.defineProperty` crossing a potentially effectful unit, the checker requires a proof independent of stable host reads ([regression and limits](operations/fixtures/writable_intrinsic/README.md)).

## Acceptance

Each accepted operation is checked against the **original** program, never against an earlier operation's output. Its layout must establish:

- every executable source unit occurs exactly once, at the owner the operations assign;
- linking the entry exposes the same public names, resolving to the corresponding live cells;
- `Preserves` ([`ThrowEquivalent.lean`](EsmSplit/CoreJS/ThrowEquivalent.lean)) in every modeled world that satisfies the selected [host profile](operations/README.md#host-promises): the same normal outcomes, with the full final state including output, host effects and pending jobs, and the same uncaught exceptions, with the same thrown value, output, host effects and host-reachable heap at that point. A throw or engine-error stop with pending jobs is not observed, because the view does not include the heap those jobs hold. An uncaught `Val.error` diagnostic, such as the one for calling a non-function, stops the run because its text is model-specific. An allocated error object follows the ordinary throw rule, including the [modeled Node conversion failures](model/README.md#error-identities). `Preserves` composes across chained operations.
- The verdict's `guarantee` states what else the check established (`Strength`). `all-outcomes`: equal runs at every bound, in every outcome and state. `up-to-stop`: also `StopEquivalent`. `endings`: `Preserves` alone.

**Runs that stop.** A run may reach an unmodeled operation (`unknown`), end with an uncaught engine error, or exhaust its evaluation budget. Exhaustion at one bound does not establish divergence. `Preserves` alone compares normal and throwing outcomes. If neither exists, it cannot distinguish a stop from exhaustion at every bound. `StopEquivalent` additionally matches stops with the same output, host effects and heap reachable from handed objects. It does not require identical diagnostics or stop positions. Behavior after a stop has no modeled guarantee. See the [guarantee audit](debug/guarantee_audit/README.md). The verdict's `reference` reports where one concrete world's run of the original stops and why, and each accepted move's `coverage` says whether its units run before that stop ([reference run](operations/README.md#reference-run)).

**Renamed spellings (presentation)** (owner decision). A binding carries an identity; its spelling is presentation. A rename changes only the presentation, never the checked CoreJS program. JavaScript exposes a spelling in the `name` of a function or class named after the binding (SetFunctionName), in engine error text and in source text. CoreJS reads the first two from the presentation, and `Preserves` holds under every presentation. So a renamed output is guaranteed to behave as the **input would if it were written with the new spellings**: a renamed function's `name` changes in the output exactly as it would in that respelled input. It is not guaranteed to behave as the input as originally spelled when the program depends on those names, e.g. `registry[cls.name] = cls`. Renames are accepted on this contract; they are not refused because a name might be read. Source text (`Function.prototype.toString`) and stack traces are not modeled: reaching `toString` stops the run. [Renaming bindings](operations/README.md#renaming-bindings)

**Stand-in premise, reading (i)** (owner decision, 2026-12-05). A world that stands for a browser runs each [stand-in](operations/README.md#untouched-modules-as-opaque-stand-ins) as its JavaScript, so it calls back the lowered functions the stand-in is handed, and those callbacks run in CoreJS. A guarantee covers a real run only up to the first stop such a faithful world reaches, including stops inside callbacks. A world that reproduces a stand-in's visible behavior without calling back does not count toward coverage.

A refused operation changes nothing. With `--keep-going` the result equals the strict run of the log without the refused operations ([Keep going past refusals](operations/README.md#keep-going-past-refusals)). A refusal says that this checker could not prove the layout. It does not say the layout is wrong.

**Publication boundary.** After printing, the CLI reparses the complete staged output tree and checks that it lowers to the constructed CoreJS graph before it renames the tree into place. [Artifact check](EsmSplit/CoreJS/ConstructedOutput.lean)

For the supported split of a nullary writer that assigns a numeric literal to an immutable binding,
the checker also compares the physical output with the planned program **before** common lowering.
The parser must report exactly the certified imported assignment. Both exported names must resolve
to their original live addresses. The source and output proofs start from their own completed startup
states: a direct call with an undefined receiver and any arguments exhausts fuel below 11;
otherwise it throws `TypeError` without changing its store. This proof does not cover a callback on
the right-hand side, other receivers, or intervening client mutations.

## Trusted and tested

The theorems quantify over CoreJS execution. Applying them to JavaScript relies on the parser, binding annotations, lowering and the CoreJS model. Lean's kernel checks the proofs at build time. The compiled checker, filesystem operations and runtime are part of the implementation boundary. Node and browser tests exercise particular observations. [CoreJS tests](model/README.md) · [Import and deployment guarantees](docs/import_guarantees.md)

## Extending coverage

Represent each new premise as local, checkable evidence tied to a source unit, binding or order constraint, checked against the actual linked schedule. Test combinations, alternative valid evidence, and a near miss where the precondition matters. Keep workload-specific observations in fixtures. Earlier design and workload measurements: [historical PLAN](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md).

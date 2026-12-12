# Operations CLI: acceptance contract

What `//devinfra/js/debundle/lean:operations` guarantees for an accepted run. Behavior and formats: [operations README](operations/README.md). Open work: [operations PLAN](operations/PLAN.md).

## Target

Input: the chunks of one captured deployment and either a log of operations (moves, batches, renames) or an authored selector spec resolved against those chunks. Output: readable JavaScript modules at the paths the operations name. A reviewer can start at an output such as `settings/store.js`, find the source units it owns, and see which check admitted each changed binding or evaluation boundary.

The deployment also defines which public entry URLs clients may use, how their imports resolve, and which loader or host assumptions the claim needs. If a client can request another chunk after startup, the target covers that request's observable behavior within the declared contract. That needs evidence beyond equality of the two initialization runs. [Public clients and deployment realization](docs/import_guarantees.md). Deployment-level evidence not yet met: [operations PLAN § Deployment-level evidence](operations/PLAN.md#deployment-level-evidence).

### What success must mean

Target for both the Operations CLI and the Bazel action: exit zero and publish the checked output only when the input and reread output are observationally equivalent throughout the stated execution contract. The verdict must identify the entries, observations, checkpoints and host premises it covers. A synchronous module-initialization certificate does not cover later calls, jobs or lazy loads. For JavaScript, the evidence is the CoreJS theorem **and** conformance tests of the parser, lowering, evaluator and host behavior against native execution; the theorem alone is about CoreJS.

The preservation proof must cover what happens after a host interaction. For
example, an unchanged `const x = f(); g(x * 2)` can move when both links
resolve its bindings and execution context equivalently and preserve its
order. For every admissible behavior of `f`, including reentry, the same
observable effects and continuation must follow. Changing the argument to
`g(x)` changes the observation when `f` returns 3. A reference evaluator
that stops at `f` cannot establish this property. A recording of one host's
replies can exercise the output in an integration test.

Under the target contract, an unproved required transformation is a checker
refusal. Report all independent failures and identify the checks blocked by
them. Exit 1 before publishing any part of the requested layout. The claim
compares the original input with the actual output, including any observable
effect of a requested rename.

**Publication gate.** The CLI publishes only with the ordered-link certificate for the reread output (`StockReadback.Certificate`): in every world and display, the original and the candidate link to the same post-hoist state and the same ordered executable statements over the same cells, and each emitted unit equals its original under the authored names. The CLI evaluates no program. A layout that changes statement order has no ordered link. It publishes only with an all-outcomes proof (`EqualRuns`): equal runs at every bound in each world that keeps the host promises, with the same complete state wherever the model stops. A proof that holds only up to a stop (`up-to-stop`) or only for finished runs (`endings`) is refused. The verdict's `agreement` is `ordered-links` or `equal-runs`.

A unit containing `import()` or `import.meta` keeps its module. With `--url-keyed-module-map` the caller promises that the loader resolves a relative request against its importer's URL and gives one module per URL. Then a unit with a literal relative `import()` may move, and each rebased request is checked to reach its original target. A unit that reads `import.meta` still keeps its module. `--browser-empty-import-map` names a native browser whose import map has no entries. It includes the URL-keyed premise and also lets a literal bare `import()` move. File-output mode reparses the emitted tree before publication.

Owner decision (2026-12-11): this is the only CLI mode. The startup-replay gate and placement previews are removed; they could exit 0 after the model stopped. [Milestones](operations/PLAN.md#milestones-toward-the-replay-free-excalidraw-certificate)

### Why the Excalidraw certificate must be independent of a startup recording

The goal is to take the pinned production bundle and an authored layout, emit
readable files in substantially their upstream homes, and prove a theorem about
the JavaScript that was actually written. The target theorem, in schematic
notation, is

```text
accept(originalBytes, spec, stagedBytes, deployment) ⇒
  realizes(stagedBytes, spec) ∧
  ∀ presentation, admissibleHost, publicClient,
    behaviors(originalBytes, deployment, presentation, admissibleHost, publicClient)
      = behaviors(stagedBytes, deployment, presentation, admissibleHost, publicClient)
```

Here `behaviors` denotes observable CoreJS executions, including normal return,
throws with their preceding effects, and divergence. Host requests carry their
receiver and arguments. Replies can depend on earlier effects and can reenter
the program. A client can keep an object handle, read a live export, call back
into the editor, deliver a queued job, load a lazy module, or send another
message to the worker. The claim covers the resulting continuations.

The previous Excalidraw route required a successful reference startup as well
as the layout checks. Its [pinned #23384 deployment fixture](https://github.com/agentydragon/ducktape/blob/0ccc8a541eec3ca02c639dac0d76b63740e5aced/devinfra/js/debundle/excalidraw/spec/deployment.json)
records two particular random draws, their base-36 formatting, a React
document property derived from a draw, browser feature results, and named
globals that resolve to `undefined`. That fixture reproduces a particular
startup. Requiring those answers for publication makes an unrelated move
depend on which path the reference evaluator can finish. For two programs
that both ask for a random value and then use it, the proof should match the
request and prove that the continuations agree **for every admissible reply**.
Two evaluations stopping at the same unsupported operation or fuel bound
provide no such evidence.

A shared presentation gives both runs the same spelling for each authenticated
binding or source site. Each side must independently account for its own
physical bytes. A relative import may need a new path to reach the same
module. Changing an ordinary string or retargeting an import needs separate
semantic evidence. A theorem quantified over one shared presentation
does not imply that native `Function.prototype.toString()` or a function's
`name` agree under two different presentations.

Owner decision (2026-12-11): equivalence under a shared presentation is the
publication contract. A requested rename must not be refused because native
code could read the new spelling. The verdict states the number of authored
names the claim is relative to, and `--require-callable-source` is the opt-in
check for a deployment that exposes those bytes. A legitimate loader premise
likewise identifies an observation the move could change, such as a bare
import resolving differently from its new referrer.

Completion means the ordinary CLI and Bazel materializer certify the full
pinned Excalidraw request through the editor and worker. Record physical homes
against the same upstream inventory, including generated phases and residual
units, and measure time and peak memory on the same input. If an exchange or
rename fails, report the independent obligations and their locations, mark
dependent checks, leave the destination untouched, and exit 1. The strict
physical checker currently covers a subset. The #23384 candidate published 649 modules with its startup witness and passed
structural readback of 3,531 executable units. Those counts describe that
candidate. The end-to-end theorem remains open on the devel-based handoff.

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
- `Preserves` ([`ThrowEquivalent.lean`](EsmSplit/CoreJS/ThrowEquivalent.lean)) in every modeled world that satisfies the selected [host profile](operations/README.md#host-promises): the same normal outcomes, with the full final state including output and host effects, and the same uncaught exceptions, with the same thrown value, output, host effects and host-reachable heap at that point. `Preserves` composes across chained operations.
- `Strength` (`all-outcomes`, `up-to-stop`, `endings`) grades an operation check inside the checker. The verdict does not report it, and publication does not accept the two weaker grades.

Owner decision (2026-12-11): two runs that both end `unknown` are not
evidence of equivalence, and no CLI verdict may rest on one. `unknown` remains
an internal evaluator result. Still open inside the checker: an exchange proof
must not hold only because both orders stop, an input whose syntax CoreJS
cannot evaluate should be refused with every such site named, and an
unanswered host operation should be a request with an arbitrary reply and a
continuation. [Publication gates](operations/PLAN.md#publication-gates)

Owner decision (2026-12-11): the contract for a layout that changes statement
order is the same outcome in every promised world. A run that completes ends
in the same final state. A run that throws ends with the same thrown value,
output, host effects and host-reachable heap. The complete states cannot be
equal there: one order has already allocated the moved statement's objects,
which nothing can reach. Host behavior is not a gap: the world supplies it,
and the contract holds for every world, across host calls. A stop for a
`model` reason, where CoreJS itself gives up, must not be possible. The pivot
check proves the outcome part (`Strength.stops`); reorderings stay refused
until no `model` stop is left. No proof that requires the code before a
reordering to avoid the host is part of the plan.
[Model stops](operations/PLAN.md#model-stops)

**Runs that stop.** A run ends `unknown` (stops) where CoreJS defines no behavior, and may run out of fuel (diverge). `Preserves` says nothing about such runs, and `StopEquivalent` relates them demonically: both stop with the same output, host effects and heap reachable from handed objects. These relations grade checks inside the checker only. Realistic programs stop early in every browser-like world ([guarantee audit](debug/guarantee_audit/README.md)), which is why publication rests on the evaluator-independent certificate.

**Stand-in premise, reading (i)** (owner decision, 2026-12-05). A world that stands for a browser runs each [stand-in](operations/README.md#untouched-modules-as-opaque-stand-ins) as its JavaScript, so it calls back the lowered functions the stand-in is handed, and those callbacks run in CoreJS. A guarantee covers a real run only up to the first stop such a faithful world reaches, including stops inside callbacks. A world that reproduces a stand-in's visible behavior without calling back does not count toward coverage.

A refused operation changes nothing. File-output runs check later independent requests against the accepted diagnostic state, then reject the entire requested layout if any request was refused. Dependent requests are marked blocked when their failed owner is known. The destination stays untouched and the exit code is 1. `--keep-going` remains accepted for existing diagnostic callers, with the same atomic result ([Keep going past refusals](operations/README.md#keep-going-past-refusals)). A refusal says that this checker could not prove the layout. It does not say the layout is wrong.

**Publication boundary.** After printing, the CLI reparses the complete staged output tree and checks that it lowers to the constructed CoreJS graph before it renames the tree into place. [Artifact check](EsmSplit/CoreJS/ConstructedOutput.lean)

## Trusted and tested

The theorems quantify over CoreJS execution. Applying them to JavaScript relies on the parser, binding annotations, lowering and the CoreJS model. Lean's kernel checks the proofs at build time. The compiled checker, filesystem operations and runtime are part of the implementation boundary. Node and browser tests exercise particular observations. [CoreJS tests](model/README.md) · [Import and deployment guarantees](docs/import_guarantees.md)

## Extending coverage

Represent each new premise as local, checkable evidence tied to a source unit, binding or order constraint, checked against the actual linked schedule. Test combinations, alternative valid evidence, and a near miss where the precondition matters. Keep workload-specific observations in fixtures. Earlier design and workload measurements: [historical PLAN](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md).

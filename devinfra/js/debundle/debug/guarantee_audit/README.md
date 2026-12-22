# Operations guarantee audit

This audit found that `Preserves` alone can be vacuous when execution stops
at `unknown` before the moved units. The
[original investigation and its 2026-12-05 fixture and Excalidraw measurements](https://github.com/agentydragon/ducktape/blob/cc87e424504d47d294eebf0541f431171deac525/devinfra/js/debundle/debug/guarantee_audit/README.md)
are historical: subsequent changes model more host operations and strengthen
some checks. Do not treat its stop counts or individual stop causes as current.

## Current guarantee

The [specification](../../operations/SPEC.md#acceptance) describes the guarantee and its
limits. The [machine relation](../../EsmSplit/CoreJS/Equivalence/SuspendingEquivalence.lean)
at `endings` compares normal results and user throws. If both programs
stop or exhaust every budget, it places no constraint on their preceding
effects. [`preserves_of_noVerdict`](GuaranteeAudit/Vacuity.lean) proves
that limitation and `:vacuity_axioms_test` audits the proof.

`all-outcomes` equates the machine results at every budget. `up-to-stop`
also compares stops in addition to the observations at `endings`. The
stop observation includes output, host state, handed objects, queued
jobs and their retained heap. The CLI's [reference run](../../operations/README.md#reference-run)
reports its stop and per-move coverage. It is a diagnostic run, not a proof
that all worlds run the same prefix. For the faithful stand-in interpretation
and coverage limits, see the specification.

[Strict publication](../../operations/PLAN.md#publication-gates) requires
`all-outcomes` and normal startup through the job drain in an admitted
world. A reference stop prevents that publication. The
[verification roadmap](../../operations/VERIFICATION_ROADMAP.md) traces the
witness through reinstallation and explains which later calls still need
evidence. A reference stop alone does not establish that every admitted
world stops there.

## Diagnostics

The original audit compared accepted and refused moves with Node and three
model worlds, and probed the pinned Excalidraw graph. The manual `:audit` and
`:excalidraw_probe` targets retain those fixtures and probes; rerun and check
their inputs before using their results as evidence about current coverage.
The CLI reference report is the normal way to inspect its current stop.

### D: remaining work

Owner decisions that constrain it: `unknown` must be demonic (anything may follow it, so a claim covers at most the run before it, never past it). Stand-in reading (i): a faithful world runs the stand-in's JavaScript and calls handed callbacks back. D: turn world-independent stops into uninterpreted world requests.

Host construction can now delegate to the world with `hostNew`, and `World.hostTypeof` supplies the type of host values. [Constructor change](https://github.com/agentydragon/ducktape/pull/22358), [typeof change](https://github.com/agentydragon/ducktape/pull/22419)

- Exercise a world that executes stand-ins and calls back into CoreJS. Use the first observed stop to select the next missing operation and check its behavior against native JavaScript.
- Track array length updates and the remaining world-independent inspections of host values, including constructor checks, property operations and comparisons.

## Files

- [`GuaranteeAudit/Vacuity.lean`](GuaranteeAudit/Vacuity.lean), `:vacuity_axioms_test`.
- [`GuaranteeAudit/Probe.lean`](GuaranteeAudit/Probe.lean), `:probe`: `probe [--lowered A,B] ENTRY…` prints the ending in three worlds.
- [`audit.mjs`](audit.mjs), [`fixtures/`](fixtures/), `:audit`. [`excalidraw_probe.mjs`](excalidraw_probe.mjs), `:excalidraw_probe`, which needs visibility on `//devinfra/js/debundle/integration/excalidraw:{bundle,inputs}`.

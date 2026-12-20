# Proving footprint certificates against CoreJS

The goal is a compositional soundness framework for existing Effects footprints,
with proved certificates usable by the debundling equivalence checker. Extend the
proved fragment where the effort is justified; fix incorrect rules when found.
Public workloads can guide priorities without access to private bundles.

## The guarantee

For an admitted CoreJS program, a checked footprint certificate must justify the
accesses and updates attributed to its statements. Disjoint certified footprints
then justify commutation, and commutation justifies a valid reordered split.

The first implementation checks the actual summaries supplied by `Effects.footprints`
after conversion to `EsmSplit.UnitSummaries`. It may reject a summary. Its theorem
says that every accepted summary covers the supported statement's behavior; it
does not say that every invocation of Effects produces an acceptable summary.
Overestimated reads, writes, or effects are conservative.

JavaScript-to-CoreJS translation and emitted JavaScript still have the existing
frontend correspondence boundary. `FootprintsOfSyntax` checks declarations and
free-name coverage; it does not prove the semantic correctness of either frontend.

## Semantic interface

[`MovesSound`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/Move.lean) separates the semantic premise
from the procedure that establishes it. For each bundle scope produced by a
successful `declareTops` allocation and each execution bound, every allowed pair
must commute in both directions. Using an actual allocation trace preserves the
freshness evidence needed to connect distinct names to distinct cells. The existing `MayMove`
relation satisfies this contract through `mayMove_sound`.

`moves_preserve_run_of_sound` and `moves_preserve_of_sound` combine that contract
with `Valid`, `FootprintsOfSyntax`, and the plan's pairwise move checks. Their
conclusion equates successful executions and final states in the same world.
It does not equate throwing, unknown, or nonterminating executions. The existing
syntax-based theorems remain specializations, and this interface alone grants no
new checker acceptance.

This contract currently quantifies over arbitrary concrete states. A later
certificate that depends on a heap invariant must establish that invariant at
linking and throughout the relevant reordered prefixes, or extend the theorem to
carry it. Soundness along only the original source-order execution is insufficient.

## Initial certificate fragment

The first new fragment is literals, variable reads, direct variable assignments,
declaration initialization, expression sequencing, binary operations, heap-free unary
operations, short-circuiting, and conditional expressions. It excludes property
operations, `typeof`, calls, callbacks, compound assignment/update forms, and block-local allocation. Values copied between
bindings may be references; the fragment does not inspect their heap contents.

Its semantic footprint must account for complete binding records, including TDZ
and mutability checks on assignment targets. It must bound reads and writes,
preserve the heap and world on successful execution, compose through sequencing,
and justify commutation when writes are disjoint from the other operation's reads
and writes. Linking must connect distinct names to distinct concrete binding cells.

The abstract/concrete connection for this fragment is `bindingAddresses env names`:
an abstract binding name denotes the cell found by `env.vars.lookup`.
`declareTops_bundleEnv_injective` proves that distinct names in the linked
bundle scope cannot alias a cell; it uses the actual allocation trace, including
when the initial store is nonempty. Imported aliases are not assumed injective.

`CellFootprint rd wr computation` requires each successful run to produce a finite
assignment patch supported on `wr`. Replaying the computation from any state that
agrees on the complete binding records in `rd ∪ wr` must return the same value and
apply the same patch. Including `wr` in the agreement premise accounts for TDZ and
mutability checks on assignment targets. The patch preserves heap, world, and
output, and describes the exact resulting store rather than only lookup equality.
This is a relation between certified name sets and concrete cells, not a simulation
of the producer's entire abstract heap or memoization state.

Binary operations and unary operations other than `typeof` use state-free value
operations. Coercions that CoreJS does not model still return `unknown`; certifying
a footprint does not extend the modeled JavaScript subset. `typeof` can inspect an
object's heap record to determine callability and therefore needs a stronger read
contract. Short-circuit and conditional summaries conservatively include every
branch, including branches not taken in a particular execution.

The executable certificate must check required reads against `B.reads i`, required
writes against `(B.stmt i).defs ++ (B.stmt i).writes`, and reject incorrect hoisted
labels for active statements. Existing scope and `AssignsHome` checks remain
necessary: moving an assignment must not turn its target into an immutable import.

## Checked lexical exchanges on the suspending machine

[`MachineExchange.checkFootprintSchedule?`](../operations/Operations/Machine/Exchange.lean)
takes `UnitSummaries` in the format used by `Translate.bundleOfFootprints`,
two linked schedules, a bound offset `n`, and an initial state. A successful
check proves equality of the full `Machine.runUnits (n+8)` results,
including state, at that start. Only units that cross are checked against
their rows, indexed by source unit id. No normal outcome is required of
the suffix. The check gives no separate evidence of normal startup.

For each crossing the checker runs the current prefix to obtain the input
state. It derives the two steps from linked lexical declarations with
primitive literal or live variable initializers. The
[bridge](../operations/Operations/EffectBridge.lean) checks declarations,
immediate reads, active status and actual binding addresses. It requires
the read closure to finish and uses the supplied rows' full `conflict`
test, including conservative dependencies. Different spellings for a
shared cell can defeat a name-only check, so it checks the resolution
of the touched names across both scopes. The step proofs then establish
commutation, including when both aliases copy the same reference.

The existing reached-state schedule checker infers these rows for lexical
pairs sharing a scope. Without supplied rows it retains the unconditional
literal shortcut and the direct cell proofs for different scopes and
supported calls. The supplied-row entry point never takes those shortcuts.
Neither entry point proves the experimental abstract interpreter correct
or verifies the frontend's text, binding annotations or graph correspondence.

## Current proof inventory

| Rule family                                                                                         | Existing proof                                     | Remaining footprint obligation                                                                |
| --------------------------------------------------------------------------------------------------- | -------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| Inert statements, allocation-only declarations, and fixed-key field-free plain classes              | CoreJS locality and syntax-based commutation       | Certifying the corresponding Effects output                                                   |
| Binding reads, initialization, assignment, sequencing, value operations and conditional expressions | `CellFootprint`, `declareTops_bundleEnv_injective` | An executable checker on the graph route; producer completeness; abrupt-execution equivalence |
| Opaque binding and own-key requests                                                                 | Reachability envelope and request framing          | Analyzer-state correspondence, other requests, and whole-conversation invariants              |
| Objects, closures, control flow, classes                                                            | CoreJS semantics and selected locality results     | Soundness of the corresponding Effects summaries                                              |
| Intrinsics and unknown-code fallback                                                                | Handwritten and generated regression coverage      | Per-rule semantic contracts and conservative fallback proofs                                  |

The [`model` coverage matrix](../model/README.md) and
[`effects` tests](../effects/README.md) describe executable evidence.
Passing those tests is not a footprint soundness proof.

For a flat `var` object pattern with a named RHS, the retired
`DataProjection` proof needed the resolved binding and actual own data
descriptors at the crossing, with the other unit local to a separate
region. A checker would also have to prove that preceding units establish
and preserve these premises.

## Implementation boundaries and milestones

Most of `Effects.eval` and `Effects.exec` is a mutually recursive `partial def`
block. Those definitions do not expose ordinary kernel unfolding equations.
Several total-looking wrappers also call partial helpers. Direct producer
correctness additionally needs contracts for opaque cached code metadata and
allocation/memo keys; hash values cannot silently be assumed collision-free.

The initial total certificate checker avoids trusting those producer internals.
A future direct proof can extract genuinely transparent transfer functions or
refactor a bounded evaluator, with explicit correspondence proofs and performance
validation. A whole-interpreter rewrite requires reconsidering the scope first.

Land coherent increments:

1. General semantic commutation interface, with the existing syntax rule as an
   audited specialization.
2. Compositional cell footprints, primitive rules, and the total certificate
   definitions with negative examples.
3. Checker integration that certifies actual Effects summaries and accepts a
   previously rejected independent-assignment split, with differential tests.
4. Additional existing rule families where their proof and integration costs are
   justified by the supported analysis behavior and public workload measurements.

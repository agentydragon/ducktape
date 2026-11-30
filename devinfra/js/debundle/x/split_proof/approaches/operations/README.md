# Operation-driven debundling approach

This approach starts from requests for individual transformations rather than
from a complete placement specification and certificate. A first request could
look like:

```text
move units [bundle:0:431, bundle:0:432]
into module "elements.mjs"
with import order [bundle:0, bundle:1, "runtime"]
```

The caller supplies intent. The approach resolves the selected units against
the current bundle, constructs the target module, infers its imports and
exports, and checks whether the requested boundary preserves the modeled
behavior.

## Checked state transitions

The fundamental object is a CoreJS state that is already known to preserve the
baseline program semantics. Conceptually, it has this shape:

```text
ProvenCoreJS {
  state: CoreJS,
  preservesBaseline: SemanticallyEquivalent(baseline, state)
}
```

An operation consumes one proven state and can only produce another proven
state:

```text
applyChecked : ProvenCoreJS -> Operation -> CheckResult ProvenCoreJS
```

The checker must establish the preservation result for every accepted
transition. It must refuse an operation that changes a binding, live cell,
effect, loader behavior, or evaluation order in a way the model cannot prove
safe. A later operation cannot repair an earlier accepted state, because an
invalid intermediate state never enters the operation sequence.

The operation log is a replayable construction script. Each step still needs
to be checked against the current state; the log alone is not a proof.

The first implementation is `EsmSplit.Approaches.Operations.Move`. It accepts
one move of simple constant declarations from an import-free entry module. The
checker derives the placement internally, runs the CoreJS binding, scope,
export, and order checks, and returns a transition carrying
`NormalEquivalent` for every modeled world. `applyChecked` composes that proof
with the proof already stored in `ProvenCoreJS`, so accepted transitions retain
the baseline guarantee.

The [simple move fixture](fixtures/simple_move/) pairs an entry module with the
operation that moves its first declaration, `helper`, into `elements.mjs`.
Run the file-to-file command from the repository root. Give it the original
JavaScript, the operation file, and a fresh output directory.

```sh
p=devinfra/js/debundle/x/split_proof
fixture="$PWD/$p/approaches/operations/fixtures/simple_move"
bb run "//$p:operations" -- "$fixture/entry.mjs" "$fixture/operation.json" "$PWD/split-output"
```

Lean constructs the output module graph. Its source-unit assignments and
import/export bindings drive the shared ESTree printer. The command reparses
the staged modules and checks that they lower to the constructed CoreJS graph
before publishing the output directory. The two-argument form checks an
annotated ESTree file and an operation file and prints the verdict.

The Node test invokes the file-to-file command, imports both emitted modules,
and checks that the entry still exports `result = 7` and the target exports
`helper = 7`.

```sh
bbr test //devinfra/js/debundle/x/split_proof/approaches/operations:move_bundle_test
```

Add a fixture pair when a new operation capability has an observable behavior
worth exercising in Node. Use focused checker tests for variations of the same
rule.

The state may eventually carry the correspondence facts that later operations
need, including public exports, live cells, observable effects, loaders, and
module evaluation facts. These facts are part of the proof state rather than
an implicit assumption of the operation implementation.

## Import order

An operation may include the desired order of the target module's dependency
entries. The checker should distinguish:

- the order of static import entries emitted in the target module; and
- the resulting dependency and evaluation order in the CoreJS model.

The first is part of the requested construction. The second is the semantic
property that must be proved. If the requested order changes observable
initialization behavior, the operation is refused unless the checker proves
that the change is harmless. The operation can name dependency groups while
the checker derives the individual binding names; later forms can request
exact imported names when that matters.

## Certificates for expensive transitions

The checker should first handle small operations by deriving their transition
evidence directly. If planning or proof construction becomes expensive, the
same operation can carry a certificate that supplies the expensive result.

The certificate belongs to the transition:

```text
current proven CoreJS
  + operation
  + optional certificate
  -> next proven CoreJS
```

The certificate is checked against the actual current CoreJS state and the
requested operation. It does not need to contain a bundle digest. The bundle
is an explicit checker input, and a certificate is accepted only when its
witnesses validate against that input. Certificates can therefore avoid
repeating expensive search or proof construction while preserving the same
acceptance theorem as the direct path.

The intended composition rule is:

```text
baseline ≃ current
current  ≃ next
----------------
baseline ≃ next
```

Because every accepted transition produces a proven state, a sequence of
accepted operations yields a proven final state by transitivity. Checks that
span the existing graph, such as cycle formation or an early read exposed by
combining moves, become preconditions of the transition that would introduce
them. A final audit may still be useful as a defensive check, but semantic
acceptance does not depend on postponing all checking until the end.

## Initial implementation plan

The first implementation should remain small:

1. represent stable source-unit identities and a proven CoreJS state;
2. create a new target module from selected units;
3. accept an explicit dependency/import order and infer boundary names;
4. check bindings, live cells, effects, and evaluation order;
5. return the next proven state or a structured refusal;
6. compose a short sequence of accepted moves in memory.

Initial fixtures should cover:

- moving a self-contained declaration into a new module;
- moving a declaration whose value must be imported back by the original module;
- moving several declarations with dependencies between them; and
- refusing a move that changes initialization order or crosses an unsafe read.

Later operations may cover reordering, re-exports, dynamic imports, lazy
boundaries, loaders, and caches. This approach owns its operation syntax,
state machine, diagnostics, and future operation-log serialization. It should
share CoreJS semantics and genuinely generic graph or proof rules with other
approaches without importing the ordered-plan certificate format.

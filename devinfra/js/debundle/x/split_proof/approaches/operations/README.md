# Operation-driven debundling approach

This is the starting point for a second workflow. It will accept a sequence of
requested transformations, such as:

```text
move units [bundle:0:431, bundle:0:432] into module "elements.mjs"
```

The caller supplies intent rather than a complete placement and proof. The
workflow will maintain a candidate source/target graph, apply each operation,
construct the required module boundaries, and try to discharge the resulting
semantic obligations using the shared CoreJS model and generic proof rules.

An operation that cannot be justified should be refused with the affected
binding, schedule, effect, loader, or deployment obligation. A successful
operation should produce a checked derivation step. The operation log is a
replayable construction script; it is not trusted as a proof by itself.

The first version should remain small:

1. create a target module;
2. move selected source units into it;
3. infer imports and exports;
4. check binding and evaluation-order obligations;
5. emit a candidate graph and a structured refusal or checked result.

Later operations may cover reordering, re-exports, dynamic imports, lazy
boundaries, loaders, and caches. The workflow should eventually compose many
successful operations into a complete debundle, while running a global check
after composition so individually valid moves cannot hide a cycle or early
read introduced by their combination.

This approach owns its operation syntax, state machine, diagnostics, and any
future operation-log serialization. It may accept structured evidence hints in
the future, but the checker must validate those hints. It should share CoreJS
semantics and genuinely generic graph or proof rules with other approaches
without importing the ordered-plan certificate format.

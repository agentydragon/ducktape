# Composable debundling certificates

This document describes the long-term certificate design. The current
`ordered-plan` certificate is intentionally smaller than this design; it is a
whole-plan witness checked by one proof mode. See the [current proof
contract](SPEC.md) and the [operations plan](approaches/operations/PLAN.md) for the
implemented scope.

## North star

The target is a certified graph refactoring. Given a captured bundle, source
provenance, and a requested source-like module layout, a certificate should
derive the target deployment from the source graph and prove that the result
preserves the observations covered by the semantic and deployment models.

The final claim has separate parts:

1. **Semantic preservation.** The target modules preserve the source bundle's
   bindings, effects, abrupt outcomes, initialization order, and lazy behavior
   under the modeled runtime contract.
2. **Source correspondence.** The target modules contain the source units
   associated with the requested source modules, under an explicit policy for
   generated glue, merged modules, extracted helpers, and shared runtime code.
3. **Deployment realization.** The files on disk, import paths, loader edges,
   cache behavior, and public entry points realize the target graph that the
   certificate describes.

Semantic equivalence alone cannot establish source correspondence. Multiple
module layouts can have the same behavior. Source correspondence therefore
needs provenance facts from source maps, bundler metadata, or another
separately justified capture process.

For a whole Excalidraw bundle, the result should look like many instances of a
small number of generic rules connected by composition, followed by one global
graph and artifact check. It should not require a bespoke Lean theorem for
each Excalidraw source module.

## The logical graphs

The proof reasons about two graphs with different origins.

`SourceGraph` describes the captured program:

- captured chunks and their source units;
- stable unit identities, such as `(chunk_id, ordinal)`;
- source-module provenance for each unit;
- binding, import, export, and dependency edges;
- effect, read, write, and abrupt-outcome summaries;
- static, dynamic, and lazy loading edges.

`TargetGraph` describes the requested and realized deployment:

- output modules and their paths;
- unit ownership for each module;
- generated imports, exports, and wrappers;
- evaluation and loading edges;
- loader and cache behavior;
- external entry points and runtime assumptions.

These are logical values, not necessarily two large blobs embedded in the
certificate JSON. A checker can derive `SourceGraph` from the captured input
and provenance artifact, and derive `TargetGraph` from the deployment
manifest, target plan, and reparsed output files.

The certificate may reference these inputs by paths and stable identifiers. A
future proof package can contain the capture manifest, provenance data,
deployment manifest, output tree, and certificate as separate artifacts. The
checker must validate their relationships; a serialized graph is a candidate
input or cache, not an authority.

Content hashes are optional operational metadata. They can help with caching,
diagnostics, and detecting that a certificate was intended for another
capture, but they are not correctness premises. If the checker receives the
actual artifacts and recomputes the graph facts, a wrong artifact is rejected
when it does not satisfy the certificate. A hash also cannot establish that an
authored provenance mapping is true; that mapping needs independent evidence
or must be declared as part of the source-layout specification.

## Certificate layers

A compositional certificate has three conceptual layers.

### Facts

Facts identify source units, target modules, bindings, captures, effects,
loading phases, and deployment interfaces. Facts should refer to concrete
artifacts and be checked against them.

### Local rewrites

Each rewrite describes a small change from one graph state to another. It has
premises, a conclusion, and a frame condition describing the part of the
program that the rule leaves untouched.

### Composition and final checks

Composition transports the interface and semantic facts from one graph state
to the next. A final check establishes complete unit coverage, target linking,
source correspondence, deployment realization, and observational equivalence.

A future certificate could have a shape like this:

```json
{
  "format": 2,
  "source": {
    "capture": "capture.json",
    "provenance": "source-provenance.json"
  },
  "target": {
    "deployment": "deployment.json",
    "plan": "target-plan.json"
  },
  "derivation": [
    { "kind": "retain", "region": "..." },
    { "kind": "extract", "region": "...", "module": "..." },
    { "kind": "boundary", "edge": "..." },
    { "kind": "compose", "children": [0, 1, 2] }
  ]
}
```

This is a conceptual shape, not a proposed frozen schema. The checker should
elaborate the derivation into Lean propositions and recompute global facts
such as ownership, linking, and schedule compatibility.

## Primitive rules

The first rules should be generic and small.

### Retain

`Retain` records that a region remains in place with its source identity and
relevant order unchanged. Large unchanged portions of a bundle should be
represented compactly rather than repeated as proof steps.

### Extract

`Extract` moves a source region into a target module and introduces the needed
module boundary. Its obligations include:

- every moved unit has a known provenance and is moved exactly once;
- captured reads resolve to the same live cells;
- provided bindings have the required names and identities;
- writes, indirect reads, effects, and abrupt outcomes are accounted for;
- the new evaluation phase is compatible with the original phase;
- generated import and export glue preserves the interface.

The current ordered-plan checker is the first restricted instance of this
idea: it extracts declaration units into helper modules while retaining the
entry's non-declaration suffix and preserving the relevant order.

### Reorder or exchange

`Reorder` handles a changed order when the certificate supplies the conditions
that make the change safe. The conditions may cover reads, writes, effects,
throws, host observations, and captured cells. The existing pairwise
commutation theorem is the starting point for this rule.

### Boundary

`Boundary` introduces or changes a static, dynamic, or lazy edge. It proves
that the edge preserves the relevant live bindings, initialization phase,
loader behavior, cache identity, and external observations.

This rule is needed for cases such as extracting a lazy factory body while
leaving the original registration and cache in control of first invocation
and subsequent result sharing.

### Composition

`Compose` is a proof rule over other rules rather than a new JavaScript
transformation. It should support several forms:

- **Sequential composition:** the postcondition of one rewrite is the
  precondition of the next.
- **Disjoint composition:** independent rewrites combine when their cell,
  effect, loader, and schedule footprints do not interfere.
- **Context composition:** a local rewrite is embedded in a larger graph when
  all interactions with that context go through the declared interface.
- **Shared-boundary composition:** rewrites that touch the same binding or
  module boundary are combined and checked against the resulting global
  schedule.

Individually valid rewrites must not be accepted blindly as a combination. A
combined proof must reject an early read, initialization cycle, duplicated
effect, accidental eager transition, or broken cache identity introduced by
the combination.

## A whole-bundle proof

An Excalidraw-scale proof might have this structure:

```text
capture and provenance facts
              │
              ├── retain unchanged editor units
              ├── extract element implementation
              ├── extract renderer implementation
              ├── introduce a lazy export boundary
              └── preserve generated wrappers and glue
                              │
                 compose interfaces and schedules
                              │
            source correspondence and deployment checks
                              │
                 CoreJS and host observational equivalence
```

The source-like layout is a separate specification. It may permit one output
module to correspond to one source module, several source modules to be
merged, generated helpers to have a derived origin, or shared runtime code to
be grouped. The checker should verify the selected policy rather than imply
that bundling has a unique inverse.

The runtime contract must eventually cover the observations that matter for
the application. For Excalidraw this may include startup, dynamic chunk
requests, module cache identity, repeated lazy requests, public APIs, DOM and
canvas effects, event registration, and other browser-host interactions. The
theorem remains relative to the behavior modeled by that contract.

## Roadmap

The implementation should proceed in stages.

1. **Preserve the current baseline.** Keep `ordered-plan` as a stable
   certificate for one source chunk, authored sequential placement, and
   declaration extraction.
2. **Add explicit source and target graphs.** Introduce globally identifiable
   source units, multi-chunk inputs, and provenance artifacts. Retain the
   current plan as an adapter.
3. **Generalize the correctness theorem.** Separate unit coverage, binding
   correspondence, schedule preservation, deployment realization, and
   observational equivalence into reusable graph-level predicates.
4. **Implement `Retain` and `Extract`.** Certify the first cross-chunk static
   extraction and its live-binding obligations.
5. **Prove composition.** Accept several manually authored extractions,
   compose disjoint and sequential rewrites, and reject a combination that
   introduces an early read or schedule cycle.
6. **Add a derivation certificate format.** Represent local rules and
   composition explicitly while keeping the checker responsible for all
   semantic validation.
7. **Add order-changing and runtime-boundary rules.** Cover exchanges,
   closures, re-exports, dynamic imports, lazy factories, loaders, and caches.
8. **Add source correspondence.** Validate source-module ownership and the
   permitted merge, split, glue, and generated-code policies.
9. **Prove a representative Excalidraw slice.** Include static extraction,
   cross-module bindings, a lazy boundary, generated glue, and an external
   observation before attempting the whole bundle.
10. **Build proof search last.** Let an untrusted planner propose regions,
    interfaces, rule applications, and derivations. Lean checks the emitted
    certificate and remains the authority for acceptance.

The scalability criterion is that a fixed, small rule family can be
instantiated an arbitrary number of times. The certificate size may grow with
the number of changed boundaries and exceptional obligations, while the
trusted semantic argument remains generic.

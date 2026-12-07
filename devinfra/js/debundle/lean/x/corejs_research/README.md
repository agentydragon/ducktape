# CoreJS research proofs

Lean modules no executable imports: candidate checker rules, worked examples and their private dependencies (async turns, terminal-plan family, provider and stack-read boundaries, `PresentationDesign`). Module prefix `CoreJSResearch.`; declarations keep their `CoreJS.*` namespaces, so proof-test theorem names are unchanged.

Promote a module back to `EsmSplit/CoreJS/` when the operations CLI or another shipped binary imports it. Design notes: [`docs/`](../../docs/). Proof tests: `bbr test //devinfra/js/debundle/lean/x/corejs_research/...` plus `//devinfra/js/debundle/lean:corejs_axioms_test`.

## Relocated stack registries

[RelocatedStackRegistry](CoreJSResearch/RelocatedStackRegistry.lean) proves a one-frame reader compares equal across two presentations. It uses CoreJS's own property update, key enumeration and lookup. Its premises concern the **reached** captures: each rendering distinguishes their logical identities, the keys are not array indices, the parser recovers their presented filenames, and comparing a registered filename with the sample gives the same boolean on both sides. Re-registering a site updates its value in place. The theorem permits both filenames and line numbers to change.

The [V8 test](../../operations/stack_presentation_test.mjs) runs actual Operations outputs at the same deployment URL as the source. Moving all sites together preserves the attached ID. Moving the sample away from the registrations loses it. A zero-frame stack also shows why distinct sites cannot always be assumed to produce distinct keys. These are public-client observations; they do not establish that a particular startup reaches this reader.

Production use needs evidence for the two presentations at the source and reread sites, actual Error allocation and getter dispatch under the engine profile, and the reader's uses of the strings. In particular a line-sensitive branch that exposes a changed result fails equivalence even with a perfect site map. No publication rule imports this theorem on the strength of a matching prefix.

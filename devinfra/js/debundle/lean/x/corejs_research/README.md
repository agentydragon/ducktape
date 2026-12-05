# CoreJS research proofs

Lean modules no executable imports: candidate checker rules, worked examples and their private dependencies (async turns, terminal-plan family, provider and stack-read boundaries, `PresentationDesign`). Module prefix `CoreJSResearch.`; declarations keep their `CoreJS.*` namespaces, so proof-test theorem names are unchanged.

Promote a module back to `EsmSplit/CoreJS/` when the operations CLI or another shipped binary imports it. Design notes: [`docs/`](../../docs/). Proof tests: `bbr test //devinfra/js/debundle/lean/x/corejs_research/...` plus `//devinfra/js/debundle/lean:corejs_axioms_test`.

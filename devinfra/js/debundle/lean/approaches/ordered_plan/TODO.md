# Ordered-plan TODO

Legacy route ([README](README.md)): fix only what keeps its tests and censuses useful. Planner (`Plan.visit`, `Valid`), `lowersplit` and corpus items.

- **`OrderOk` in near-linear time.** Check conflicting pairs, not all pairs: effect statements form a chain, each read points at its declaration, shared declarations conflict.
  Needs a position map and a proof that the edge check implies the `Pairwise` condition of `Semantics.exec_reorder`. 28 of 42 s at 42,880 statements ([experiments/README.md](../../experiments/README.md) § 5).
- **`Faithful`: index selectors by name.** It still compares every selector with every statement. 5 s at 42,880 statements.
- **Move the diagnostic front-end rule into `Valid`.** The diagnostic rejects an `export` or `import` statement outside the entry module in [the shared placement check](../../EsmSplit/Approaches/OrderedPlan/Input.lean), so the kernel certificate does not cover it.
  A field per statement (`entryOnly`), one conjunct, one equivalence proof.
- **Kernel certificates at scale.** `decide +kernel` needs about 60 MB per statement; 288 statements hit 12 GB. Carry the derived tables (read sets, plan) as literals and let the kernel check them
  (closed; least by derivation order), as CompCert's validators do. Compare with `native_decide`.
- **Record the assumptions in a footprints file.** `lowersplit --footprints` checks that the file belongs to the bundle's statements, not what it was computed under: `lower` prints the premises on stderr, and neither they nor the exported names it assumed are in its output. A first line with both, checked against `--premises` and the bundle's exports, would put them back in every verdict.
- **test262 module tests** as an oracle for `Plan.visit`. Top-level `await` and async module graphs are not modeled.
- **Debundle case coverage.** [Adapter and checker work](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md#more-of-debundles-cases-through-the-lean-checker) and [saved corpus results](../../debundle_cases/results/summary.md).

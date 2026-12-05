# Repository layout: `rust_pipeline/` split

Goal: Rust analysis pipeline deletable as one folder. Owner-approved.

## Target tree

```text
devinfra/js/debundle/
├── README.md AGENTS.md SPEC.md TODO.md docs/ plans/
├── lean/
├── selectors/{authoring,diagnostics,matching,ownership,resolution}/
├── resolver/   # debundle_resolve_placement: main.rs, resolved_placement.rs, spec_gaps.rs, spec_resolution.rs, source_layout.rs, ownership_subset.rs, package_args.rs, e2e/
├── source/     # js_ast.rs, source_identity.rs, binding_targets.rs
├── cases/      # data-driven e2e corpus, read by the Rust e2e suite and the Lean checker
├── spec/ artifacts/ excalidraw/ skills/
└── rust_pipeline/   # everything else: analysis_*, analyze, chunk_analysis, cross_module_purity, inference, purity, value_flow, realizability, staged_analysis, esm_schedule, graph, lowering, peel, pipeline, validation, facts, reports, cli, main.rs, pipeline.rs, run_main.rs, gate.rs, reconstruction.rs, pipeline.bzl, debundle_cli.*, spec_wire*, e2e (pipeline cases), perf, debug, x, vendor, pipeline docs
```

Small shared utilities (`analysis_thread`, `report_io`, `work_metrics`, `telemetry`, …) → whichever surviving package needs them; else `rust_pipeline/`.

## Rule

Nothing outside `rust_pipeline/` depends on it. Enforced by Bazel `visibility`: every `rust_pipeline/` package sets `default_visibility = ["//devinfra/js/debundle/rust_pipeline:__subpackages__"]`; public exceptions only for targets external repos load (gaffer-private, step 4), listed in the BUILD with the consumer named.

## Remaining

The move and `visibility` landed in #22118 and #22190. Open:

1. **Relational selectors + `selectors/resolution:source_unit_census` removed** (#22057 and follow-ups).
2. **gaffer-private PR** (gaffer#1546), landed with the pin bump that picks up #22190: Tana and other RE specs load `@ducktape//devinfra/js/debundle/rust_pipeline:{pipeline,debundle_cli}.bzl` and use `:runner`, `:debundle-run`.
3. **Lean consumers.** Lean targets that still depend on `rust_pipeline/`, each with a `CLEANUP` tombstone at the edge:
   - `lean/integration/excalidraw:excalidraw_lean_specs` reads `rust_pipeline/excalidraw:spec_graphs`, the Rust pipeline's dependency-graph export, and feeds the scroll certificates, `operations_resolved{,_selected}` and `excalidraw_authored_placements`. Generate the Lean specs from the resolver's placement JSON or a Lean-native graph instead, then drop the `spec_graphs` visibility exception.
   - `lean/debundle_cases:{authored_placement_census_test,prefix_readback_test}` and `lean/integration/library_splits:{source_ownership_test,acorn_locutil_test}` compare against `rust_pipeline:debundle-run`. Deleted together with `rust_pipeline/`.
   - `skills/shared/examples:{contract_examples_test,isolated_edit_test,peel_more_test}` run the skill recipes against `rust_pipeline:{debundle,debundle-run}`. Port them to the Lean operations CLI, or delete them together with `rust_pipeline/`.
   - The debundle skill archives ship `rust_pipeline/perf_wrapper.sh` and `rust_pipeline/perf/contract_audit.md` (`skills/shared/defs.bzl`). Deleted together with `rust_pipeline/`.

Check: `bbr query 'rdeps(//... - //devinfra/js/debundle/rust_pipeline/..., //devinfra/js/debundle/rust_pipeline/..., 1) - //devinfra/js/debundle/rust_pipeline/...'` lists only the consumers above.

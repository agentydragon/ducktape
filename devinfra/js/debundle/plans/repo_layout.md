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
├── spec/ artifacts/ excalidraw/ skills/
└── rust_pipeline/   # everything else: analysis_*, analyze, chunk_analysis, cross_module_purity, inference, purity, value_flow, realizability, staged_analysis, esm_schedule, graph, lowering, peel, pipeline, validation, facts, reports, cli, main.rs, pipeline.rs, run_main.rs, gate.rs, reconstruction.rs, pipeline.bzl, debundle_cli.*, spec_wire*, e2e (pipeline cases), perf, debug, x, vendor, pipeline docs
```

Small shared utilities (`analysis_thread`, `report_io`, `work_metrics`, `telemetry`, …) → whichever surviving package needs them; else `rust_pipeline/`.

## Rule

Nothing outside `rust_pipeline/` depends on it. Enforced by Bazel `visibility`: every `rust_pipeline/` package sets `default_visibility = ["//devinfra/js/debundle/rust_pipeline:__subpackages__"]`; public exceptions only for targets external repos load (gaffer-private, step 4), listed in the BUILD with the consumer named.

## Order

1. **Dependency cuts.** `//devinfra/js/debundle:debundle_resolve_placement` stops reaching analysis code. Paths found via `bbr query 'somepath(...)'`:
   - `selector_resolve → analysis_domain → inference` (`StatementKind`): #22068.
   - `:resolved_placement → :ownership_subset → :spec_resolution → analysis_vocabulary → {saved_purity,analysis_projection_wire}_proto` (`KnownEffect`): #22065.
   - `:resolved_placement → :prepare_chunks → :program_analysis → analysis_domain`: resolver needs only entry ASTs, not the `ChunkAnalysisReport` manifest; give it a manifest-free entry path.
   - `artifacts:artifact → analysis_model`: open; `analysis_model` must leave the pipeline list or `artifact` must drop it.

   Check: `bbr query 'deps(//devinfra/js/debundle:debundle_resolve_placement) intersect //devinfra/js/debundle/...'` lists no `rust_pipeline/` member.

2. **Relational selectors + `selectors/resolution:source_unit_census` removed** (#22057 and follow-ups). Census is the last `selector_resolve → analysis_domain` edge.
3. **The move.** After in-flight debundle PRs land. Membership derived, not hand-listed: `rust_pipeline/` = `//devinfra/js/debundle/...` minus `deps()` of the surviving roots (`debundle_resolve_placement`, `lean/...`, `selectors/...`, `excalidraw/...`, their tests) minus the top-level docs. Move + `visibility` in one PR; update docs, skills and `AGENTS.md` paths in the same PR.
4. **gaffer-private PR**, landed with the pin bump that picks up step 3. Tana and other RE specs load `@ducktape//devinfra/js/debundle:{pipeline,debundle_cli}.bzl` and use `:runner`, `:debundle-run`; rewrite to `rust_pipeline/` labels.

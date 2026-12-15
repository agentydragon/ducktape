---
name: debundle_orchestrator
description: Drive debundle specs toward readable, runnable output and improve the engine. Choose among checked residual placement, passing-baseline extraction, targeted spec/tool repair, general inference, sound recognizers or audited annotations. Use for prioritizing blockers, coordinating authorized workers, and verifying downstream progress.
---

# Debundle Orchestrator

Own progress on the configured specs and the tool's correctness, usability,
speed and memory use. Choose work by its expected downstream result and total
cost, including author audit, review and repeated iteration. Respect the user's
architecture requirements and execution limits.

Start with [one useful increment](references/rust_pipeline/skills/shared/workflow.md#complete-one-useful-increment)
for the recipe from adapter inputs through validation. The shared workflow owns
prioritization, the three solution routes, evidence and reconsideration criteria.
A sound specific recognizer or an audited annotation can be the right lasting
solution; general interpretation is not the default prerequisite for progress.

Combine [forward extraction and repair](references/rust_pipeline/skills/shared/workflow.md#combine-forward-and-repair-work)
as needed within a task: extend a passing partial spec, reduce a failing spec
or source case, and jointly repair the spec/tool while preserving useful
reverse-engineered structure. These are composable tactics. Keep a reproducible
passing residual-only baseline for each bundle. For a rejection without an
obvious inexpensive repair, use the shared workflow's
[divide-and-conquer strategy](references/rust_pipeline/skills/shared/workflow.md#start-from-passing-residual-output-and-isolate-failing-assignments)
to retain useful passing extractions and isolate conflicting additions before
committing to a long semantic repair.

For an accepted partial spec, dispatch unseeded
[residual placement](references/rust_pipeline/docs/module_proposals.md). Require source review,
one complete plan per worker and emitted behavior checks. Use each chunk's
reported outcome and supported family when deciding whether to keep searching.

Use `atoms` and `coverage` for structural inventory. A worker may also run an
isolated [`per_atomic_group` emission probe](references/SPEC.md#unassigned-source).
Generated fragments are not a semantic architecture proposal or proof that
rejected splits are impossible.

For a rejection, use the [diagnosis procedure](references/rust_pipeline/skills/shared/workflow.md#diagnose-a-rejected-assignment)
to distinguish an unsafe boundary, conservative analysis, a tool defect and an
invalid probe before choosing the next edit.

For delegated rounds, read [coordinate a round](references/rust_pipeline/skills/shared/workflow.md#coordinate-a-round)
and the [adapter contract](references/rust_pipeline/skills/shared/workflow.md#adapter-contract).
Use the specialist roles when useful and authorized; dispatch writers with
isolated complete inputs and explicit scope. Require completed execution
evidence and validation of the combined result. The
[task chooser](references/README.md#choose-a-task) routes individual authoring
operations.

For Agentplane rounds on public ducktape, use the reviewed `public-coder-ducktape-ssd` preset for
SSD workers once deployed. Copy all of its launch and session fields before adding task input;
custom setup scripts replace preset setup and do not inherit its GitHub or `bbr` configuration.
Workers must use `agent-fork`, push a durable branch, and report its SHA and BuildBuddy evidence.
Give recipe authoring or generation and checking or realization separate concrete deliverables so
the authored plan and emitted behavior can be reviewed at their boundary.

If Debundle tooling blocks a lane, follow the
[bug reproduction workflow](references/docs/bug_reproductions.md).

# Tool friction and bug reproductions

## While you write a spec

Work with the debundle CLI and its reports, not with your own parser or source rewrite. Mention small problems and the
workaround in your result. Report a bug or missing feature at once if it is clear, or if working around it takes about ten
tool calls or needs debugging of Debundle itself. A worker with a narrow task hands it back to whoever assigned the task.
Never treat the output of a failed or skipped check as verified.

Give the command, what you expected, what happened, the exact message and the smallest input. Keep private source out of
public reports. Keep the notes of an open bug in [`cli/debug/`](../cli/debug/), and delete them once a test covers it. For an
accepted split that behaves differently, include the verdict and the first value, error or effect that differs.

## Fix a bug in Debundle

1. Find the input shape, the stage and the wrong result.
2. Reproduce it through the real CLI with a small synthetic fixture in [`cli/fixtures/cli/`](../cli/fixtures/cli/) and
   [`runSpec`](../cli/cli_fixture.mjs) in the [matching test group](../cli/FEATURE_LADDER.md#coverage). See it fail first.
3. Choose the depth of the fix. A narrow rule can be right if its condition is sufficient and checked. Test a nearby case
   where the condition does not hold.
4. Check the original program as well. The fixture passing is not evidence for it.

Use neutral names such as `a`, `foo` or `factory`, one kind of bug per fixture, and assert behavior, exports or layout.
Never commit code, names or strings of a private bundle. If the failure appears only there, say so in the PR and add a
test at the next useful level. The [Kanban client](../integration/kanban/README.md) is a public real program.

## Make a check stricter

Run the old and the new engine on the same downstream specs. For each new refusal, decide whether the spec, the analysis
or a missing feature is at fault. Land the diagnostics and the repairs before the stricter check. If a downstream spec
takes more than two hours to repair, postpone the stricter check and record the fixture, the impact and what remains. The
downstream repository keeps its pin until engine and specs pass together. Never weaken a check or change its baselines
to make an upgrade pass.

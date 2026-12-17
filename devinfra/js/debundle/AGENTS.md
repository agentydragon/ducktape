@README.md

# Debundler Implementation Constraints

## Spec authoring

- Invest in tools and side-output analyses that make spec authoring cheap.
- Record encountered tooling friction in this project's `TODO.md` or `debug/`
  and commit it: confusing or insufficient output, unproductive investigation
  paths, and missing guidance. Fix small issues directly; preserve larger
  follow-ups with the observed behavior and a concrete next action.
- Treat each spec as the exact contract for one configured input program
  (<SPEC.md> § Input and spec scope). Do not add cross-version reasoning,
  multi-spec comparison, or automatic promotion or migration commands. For a new
  upstream snapshot, follow the task table in <README.md>: inspect that source,
  apply only justified selector edits, check the exact source/spec pair with
  Operations, and report remaining mismatches.
- Heuristics produce diagnostics and candidate sets only; the spec author decides.
- When a new bundle shape exposes a missing capability, extend the debundler,
  reproducing the failure minimally first. When debundle tooling blocks a task,
  follow <docs/bug_reproductions.md> before working around it. Keep private source
  out of public bug reports and fixtures.

## Parallel workers

Dispatch with the Agent tool's `isolation: "worktree"`. On signs of missed isolation
(another agent's files in your diff, vanished work, foreign branch files in
`git status`), bail and re-dispatch isolated; don't recover from contamination. The
orchestrator keeps the main worktree and never disturbs in-flight worker trees.

**Signing (web sessions)**: `/tmp/code-sign` (`gpg.ssh.program`) works only with cwd
`/home/user/ducktape`; in a worktree it fails `status 400: missing source`. Ratified
narrow exception: ephemeral worker worktrees commit `--no-gpg-sign` and push unsigned
(squash/merge signs on `devel`); the orchestrator in the canonical path signs
normally.

## Selector resolution

Read <docs/selector_resolution.md> before touching
`selectors/resolution/selector_resolve/` or `selectors/matching/source_match/`.
Commands never decide exactly-one themselves; they call `selector_resolve`.
§ Rejected: tree matching as solver constraints and § Rejected: joint assignment
are measured dead ends — reopen only with a new measurement.

## Testing

- Use either a complete, unchanged entry workload or a minimal, standalone synthetic
  fixture in every test, including `manual` targets. Never test a package subgraph in
  isolation or extract, copy, transcribe or inline package code as a fixture.
- Whole libraries and apps are rungs on the [E2E complexity ladder](lean/integration/library_splits/COMPLEXITY_LADDER.md).
  Follow the [library standard](lean/integration/library_splits/COMPLEXITY_LADDER.md#library-standard):
  one minified workload per library, hand-authored YAML in Git with compact structural
  selectors, and a layout that follows the upstream JS or TS module tree.
  Run the real workload, require a genuine split, load the emitted entry and exercise a small
  public behavior (parse a snippet, draw a rectangle without browser errors). Keep recovery
  counts and placement inventories in separate diagnostic reports. A different valid layout should pass.
- Give every bug or missing feature exposed by a rung its own unit test with a
  minimal, package-independent fixture. Keep the ladder for E2E tests and evaluations. Test
  rejection of an unsafe move in its own fixture through the actual checker, with a safe
  control where useful. Never mine a library for a convenient expression or mutate its
  output to test an individual rule.
- For synthetic Operations regressions, keep a shared source and its
  handwritten specs in `lean/operations/fixtures/cli/<group>_<case>/`.
  Use `entry.mjs`, `js-files.txt`, `config.yaml` and `modules/<owner>.yaml`.
  Vary the config or flags on that source for nearby successes and refusals.
  Keep intentionally invalid parser inputs as `.mjs.txt` or `.js.txt`.
- Use [runSpec](lean/operations/cli_fixture.mjs) in `corpus_<group>_test.mjs`.
  Each call gets a fresh output path. Check the relevant behavior with
  `importOutput()`, inspect placements with `ast(relative)`, or require a
  specific refusal with `expected: 1` and an assertion on the verdict.
  For `expected: 2` check exactly which requests survived. Keep tests for
  internal proof invariants in Lean.
- Keep source inspection, private framework state, unit numbers, exact diagnostics and startup
  trace replay out of smoke assertions. Use traces for diagnosis. Label placement previews
  explicitly; running one successfully does not establish certified publication.
- Observe synthetic effects through local state or generic host interactions.
  Add host semantics only for a demonstrated need (e.g. the unchanged ladder or
  Excalidraw), never for incidental fixture APIs such as console logging.
- Delete checks with no independent correctness claim. Avoid hashes of entire parser dumps:
  test the relevant syntax on a small input. An input digest can guard a workload whose
  move requests rely on a particular release.
- Name changed Rust library targets explicitly in Bazel validation, alongside
  their tests. Dependent E2E tests can pass without running a library's own
  Clippy check. Remove orphaned production helpers with their callers.
- Synthetic fixtures use neutral descriptive names (`factory`, `lazyLoader`) or
  simple placeholders (`a`, `b`, `foo`, `bar`). Never carry arbitrary minified
  identifiers from the source being reproduced into a fixture.

## Rust shapes

- Typed structs/enums, not string discriminators or `Map<String, Value>` mirrors of
  JSON. File roles are `FileRole`. Owned serialized enums use
  `#[serde(rename_all = "snake_case")]` unless an external contract says otherwise.
- `serde_json::Value` only for genuinely polymorphic values (spec args,
  `#[serde(flatten)]` slots) or raw external input.
- Owned JSON gets no compatibility envelopes (`kind`, `schema_version`, stage lists)
  without a real external consumer. Flat specs carry inputs and author decisions
  only; analysis provenance (`evidence`, `confidence`, `export_shape`) goes in docs
  or diagnostic side outputs, not `VendorMark`.

## Spec

- Flat spec top-level maps (`inputs`, `vendor`, `logical_modules`,
  `unassigned_mode`, `chunk_renames`) are typed serde structs in <spec/spec.rs>;
  transforms run in a fixed canonical order. Layout: <docs/spec_editing.md>.
- Module-specifier path math uses `relative-path` and the artifact path helpers,
  never hand-rolled segment splitting.
- **Deviation** from STYLE.md (every field needs a reader): spec `note:` fields are a
  ratified exemption: authoring notes for humans, not read by tools.

## Enum names

All Debundle-owned enum identifiers in specs, CLI values, and serialized
reports use `snake_case`. Derive the spelling with `serde`, `strum`, or Clap
rather than maintaining per-variant names or aliases. Human explanations and
external JavaScript module specifiers may use their natural syntax; convert at
the boundary. Update downstream consumers when changing enum names.

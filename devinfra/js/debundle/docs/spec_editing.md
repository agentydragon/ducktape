# Editing the spec: modules and bindings

Inspecting, proposing, moving, merging, and renaming modules and bindings;
`comment:` fields. Operational base: `cli.md`.

## Tree spec configuration

The [tree invocation](../README.md#getting-started) reads a config and per-module
YAML trees. This `spec/spec_config.yaml` example starts with three entry
chunks and scopes two separate trees to `print`.

```yaml
main_chunk_id: cli
module_roots:
  chunks/cli: cli
  chunks/print: print
  chunks/structured_io: structuredIO
  shared/print_routing: print

inputs:
  root: extracted
  js_list_path: js-files.txt

write_js_tree: true

unassigned_mode:
  cli: { kind: inline_in_entry }
  print: { kind: inline_in_entry }
  structuredIO: { kind: inline_in_entry }

import_order:
  cli: []
  print: []
  structuredIO: []

chunk_renames:
  print:
    members:
      - name: helper
        selector:
          binding:
            name: a
            kind: function_declaration
```

- With no `module_roots`, every module file below `--tree-modules` belongs to
  `main_chunk_id`. With explicit roots, the compiler loads only those subtrees.
  Create each listed directory even when it is empty. Paths are normalized,
  relative to `--tree-modules`, and may not overlap.
- Logical module paths are relative to each subtree. For example,
  `shared/print_routing/dispatch.yaml` defines `dispatch` in `print`. The
  subtrees for one chunk share selector scope and must use distinct logical
  module paths.
- Resolve relative `inputs.root` and `inputs.js_list_path` from `--tree-source-root`.
  In this example, `js-files.txt` can list
  `cli.js`, `print.js`, and `structuredIO.js` on separate lines, with the
  files under `extracted/`. To use a stable local filename for a hashed
  original, put `alias.js<TAB>original/path.js` on one line. The compiler reads
  `alias.js` as chunk `alias` and resolves original imports using
  `original/path.js`. Omit a separate line for that original path.
- Use `vendor_marks: []` in the vendor marks file for a capture without vendor
  marks. `write_js_tree: true` writes the emitted JS for a CLI capture.
- The empty `import_order` lists apply while the example emits no nonentry
  modules. Update the [import priorities](../SPEC.md#import-priorities) as you
  add owners, following the [unassigned source policy](../SPEC.md#unassigned-source)
  for that chunk.
- Edit entry renames in config `chunk_renames`. The `bindings` commands edit
  module YAMLs. The example assumes `print` has a top-level function named `a`.
  Run full-tree `debundle spec validate` to check entry renames and lowering.
  The source-only preflight reads module YAML and source. See the
  [entry rename contract](../SPEC.md#entities) and
  [pipeline validation](../rust_pipeline/docs/cli.md#running-the-pipeline).

## References to logical members

`chunk_analysis_options.<chunk>.initializer_call_effect_inputs[].resolved_member`
names an existing logical member by `{module, name}`. Its key follows the
logical module path and readable member name, so an owner rename changes the
reference. `bindings rename`, `bindings assign`, `bindings unassign`,
`modules merge`, `modules apply`, and `modules delete --force` edit the
logical-module tree but do not read or rewrite `chunk_analysis_options`. When
one of these edits changes or removes a referenced module path or member name,
update or remove every referring input in the same authoring change. The normal
source-analysis resolver rejects missing or stale references; it never falls
back to a source selector or raw binding spelling. References to
`chunk_renames` entries are unsupported because those entries do not create
logical-module ownership claims.

## Workflow: executing a delegated assignment

Use the [snapshot-backed adapter contract](../rust_pipeline/skills/shared/workflow.md#adapter-contract)
for required inputs and [the task chooser](../README.md#choose-a-task) for the
operation-specific recipe.

1. Confirm the worker checkout's expected base and verify its starting snapshot.
   Use the copied engine, roots, and package map from the adapter contract for all
   graph-backed commands. Keep the baseline verification's actual result.
2. Check the assignment against source, callers, dependencies, and atomic coverage.
   Apply project conventions and [module-shape guidance](../rust_pipeline/skills/shared/module_shape.md). Expand
   within the assigned scope when needed to keep groups whole; skip or return
   work whose destination or required scope remains unresolved.
3. Follow the task chooser's recipe for the selected operation. It owns the
   command's chunk/YAML scope, batch format, dry-run review, and gate semantics.
   For a fresh source-unit assignment, inspect the source and callers before
   choosing destinations. The [selector guide](selectors.md) owns portability
   criteria; a current-source proof does not establish future stability.
4. Apply the reviewed edit and retain its proposed-assignment gate result. Remove
   now-owned entries from the project's non-emitting rename/annotation patch
   stream when applicable. Review attached comments/notes against current source
   and gate evidence: stale ownership explanations can survive a correct move.
   Transfer meaningful module comments before deleting empty shells; preserve
   actual author contracts and selector-debt provenance. Never edit the upstream
   bundle or generated output.
5. Regenerate through the worker's adapter command, then run its uniqueness,
   runtime, and applicable CI checks. Record the results separately using
   [execution evidence](../rust_pipeline/skills/shared/workflow.md#execution-evidence).
6. Export the exact relative YAML additions, modifications, and deletions from the
   snapshot into one reviewable branch. The commit transports the patch; the
   snapshot run and its execution records prove what was validated.

Graph-backed binding moves, merges, deletes and source-unit batches use the same
complete placement validator, including when repairing a rejected baseline.
Unchanged claims retain their effective owners, including generated residual
modules. Unclaiming under `inline_in_entry` routes the removed claim to entry.
For other `unassigned_mode` policies, graph-only unassign/delete cannot determine
the materializer's new residual partition and refuses before writing. Validate
those candidate YAML changes through canonical materialization (`debundle-run`);
`--no-verify` only skips the edit gate and does not establish validity. The policy
comes from fingerprint-verified authoring configuration, not from whether the
baseline happens to contain residual modules.

A successful edit makes the saved graph describe the pre-edit YAML. Regenerate
before any subsequent graph-backed query or edit. Starting `snapshot verify`
is expected to fail after edits; it is not a post-edit gate.

For broad residual discovery, run `modules propose` without seed units or a
preselected owner and inspect its complete accepted assignment. If the
destination is architecturally unclear, return it to the architect. Use
[failure routing](../rust_pipeline/skills/shared/workflow.md#failure-routing) for graph and
gate failures.

## Inspect ownership before editing

Start with a bounded `describe <module-path> --limit 20`, or pass known owner
paths to `describe --batch owners.json --limit 20`. Then inspect specific
bindings with `--direction incoming` and `--reason lazy_use` when looking for
lazy consumers. These are filtered graph views, not a complete ownership or gate
proof. Check the reported omitted counts and read the source behind candidate
consumers; use `--all` for an intentional exhaustive artifact rather than as the
first query over a high-fanout family.

## Workflow: reorganizing existing modules

Use `describe`, `coverage`, `atoms` and source inspection to choose destinations.
For existing claims and anonymous statements together, follow the
[reviewed source-unit assignment workflow](#workflow-applying-a-reviewed-source-unit-assignment).
For unclaimed entry code, the [residual proposal workflow](../rust_pipeline/docs/module_proposals.md#workflow)
discovers whole groups and takes a checked plan through preview, apply and runtime checks.

## Workflow: moving a binding from one module to another

For a known binding, use `bindings assign <sym>:<module>[:<readable>]`.
Omit the readable name to keep it. Preview the whole batch together so the
gate can check bindings that must move together. For example, with both
destinations already present:

```bash
debundle bindings assign --dry-run \
  XOe:runtime/plugins:PluginSettingsAccessor YOe:runtime/plugins ZOe:runtime/widgets
```

Apply the reviewed command by removing `--dry-run`. To create a destination,
include `--import-order final-order.json` with the complete final nonentry
priority. The [batch contract](../rust_pipeline/docs/cli.md#batch-atomicity-bindings-assign)
covers JSON file and stdin input, duplicate moves, and when a drained source
module is deleted. See [name resolution](../rust_pipeline/docs/cli.md#name-and-identifier-resolution)
for accepted selector and readable names and
[validation modes](../rust_pipeline/docs/cli.md#validate-by-default-mutating-commands) for unchecked edits.

## Workflow: renaming a binding without moving

```bash
debundle bindings rename XOe PluginSettingsAccessor
```

Resolve names against one chunk's modules tree. See the
[names-only batch contract](../rust_pipeline/docs/cli.md#names-only-batches-bindings-rename) for
swaps, collisions, annotation ownership and dry runs.

A rename can change other templates: a free identifier naming the old export
name stops being a reference and alpha-renames, and one naming the new name
becomes a reference, or makes its template `invalid` when several modules export
it (<../SPEC.md> § Matching). Rerun source-only `spec validate` afterwards and
check its outcomes and `templates` listing.

## Workflow: fixing an atom-split rejection

Use the [rejection diagnostics](../rust_pipeline/docs/cli.md#rejection-diagnostics) to find both
claims and the edge witness. Inspect the complete atom and its source, using
its reported ID in place of `atomic:1`:

```bash
debundle describe atomic:1 --all
debundle inspect-source --id atomic:1
```

Use `atoms` for broader inventory and `coverage` for authored coverage.
Follow the shared [assignment diagnosis](../rust_pipeline/skills/shared/workflow.md#diagnose-a-rejected-assignment)
before changing the boundary. If the complete atom forms a coherent module,
include its missing members in the same move batch. Otherwise revise the
boundary or investigate the blocking proof. Run the normal gate on the candidate.

## Workflow: proposing commutations

1. **Draft.** Use [the commutation proposal command](../rust_pipeline/docs/cli.md#proposing-commutations-spec-propose-commutations)
   on a blocking SCC with opaque sequenced effects. Review the ranked YAML
   and check whether dataflow edges or preserved ordering still block the split.
2. **Audit.** Read both statements at the reported locations. Keep an entry
   only when you can establish that neither statement observes the other's
   effects during initialization.
3. **Apply.** Copy the audited entries into
   `chunk_analysis_options.<chunk>.commuting_statements` and write each rationale
   in its `note`.
4. **Validate.** Use the [pipeline](../rust_pipeline/docs/cli.md#running-the-pipeline) and review
   `inert_commuting_edges` in the rejection report for the affected SCC.

## Workflow: applying a reviewed source-unit assignment

[Check the complete destination batch](../rust_pipeline/docs/cli.md#checking-explicit-destination-batches-modules-check)
and save its accepted `.plan` with its graph identity and import priority.
[Preview and apply the saved plan](../rust_pipeline/docs/cli.md#applying-explicit-assignments-modules-apply---assignments),
then regenerate and run the relevant behavior checks.

Both `modules apply` and `modules merge` consolidate compatible source-match
records in their destinations when the template bytes, identifier policy and
selector note match and local capture names do not overlap. Captures retain
order and export aliases; binding annotations and module metadata are preserved.
Different notes or incompatible capture aliases remain separate records.
Consolidation happens before normal source resolution and assignment checks.

## Peel heuristics: patterns that should move together

These patterns surface repeatedly when extracting minified bundles. Atomic
groups and exact graph placement do not determine semantic ownership; inspect
the source and callers before choosing a destination.

### TypeScript decorator wirings live with the class they decorate

TypeScript / Babel emits class-field decorators as standalone
top-level statements right after the class declaration. The shape
varies by toolchain but the body is always
`__decorate([…decorators], <Class>.prototype, "<member>"[, <kind>])`
where the wrapping function name is minified (`t0`, `Q0`, `b0t`,
`__decorate`, etc.). They surface as anonymous statements in the
bundled output. Reliable signals:

1. The first positional argument is an array literal of decorator
   references (`[Z]`, `[oe]`, `[ee, ie]`, …) — the bundler doesn't
   inline that array for any other call shape, so this is a
   high-precision fingerprint.
2. The second argument is `<Class>.prototype` where `<Class>` is a
   binding the spec already owns.

When both hold, the statement belongs in `<Class>`'s module via a
`claim_statement` entry — the chunker just happened to place it separately.
The source and graph support this reviewed ownership decision.

### Adjacent-ordinal singletons referencing each other

If source units at consecutive statement ordinals `N` and `N+1` are each
the other's only edge target/source, they were lines next to each other in the
source and the residual policy placed them separately. Review them as one
candidate assignment.
Detectable via `cluster(A).out == [B] && cluster(B).in == [A]` plus
`|N+1 - N| == 1`.

### `system_ids` + one heuristic

Some modules are _ambient_ — every other module touches them but
they don't constrain placement. When a singleton has exactly two
neighbors and one is an ambient module (e.g. `domains/system/ids`
holding chunk-wide enum constants, or `infra/vite/asset_map`
holding the chunker's dynamic-import lookup), treat the singleton
as effectively single-neighbor and absorb it into the _other_
named home.

### Lazy-loaded React wrappers fold into their consumer

`const X = b.lazy(() => bt(() => import("./<chunk>-<hash>.js")))` is
a one-liner. Its only non-`asset_map` neighbor is the module that
mounts `<X />`. Move `X` into that consumer's YAML.

### Commenting anonymous statements

Each `claim_statement` entry can carry the `comment:` and `note:` fields
described below. The materializer resolves its template and emits the comment
above the matched statement. Graph-backed CLI checks resolve the same selector
against source and map the matched statement back to the dependency graph, so the
spec stays selector-based.

```yaml
source_matches:
  - match: "Foo.prototype.bar = true;"
    claim_statement: true
    comment: |
      Enables Foo.bar before consumers import Foo.
  - match: "registerFoo(foo);"
    claim_statement: true
    note: "uncertain: looks like a registration side effect"
```

## Workflow: merging two modules

```bash
debundle modules merge --target <T> <source1> [<source2> ...]
```

Splices `members:`, `source_matches:` (anonymous statements after the
target's) and `annotations:` from each source YAML into `<T>`; creates `<T>` if
needed, then deletes the source YAML files.
Module-file args may include or omit `.yaml`, so `runtime/plugins`
and `runtime/plugins.yaml` name the same module file.

```bash
# Preview only — print verdict and planned diff summary.
debundle modules merge --dry-run --target runtime/plugins runtime/widgets

# Apply.
debundle modules merge --target runtime/plugins runtime/widgets
```

Source-module comments and notes are composed as described in
§ Comments and notes below.

For a new target, supply the complete final nonentry priority with
`--import-order final-order.json`. See [whole-module merge batches](../rust_pipeline/docs/cli.md#whole-module-merge-batches)
for the graph and source arguments and [edit validation](../rust_pipeline/docs/cli.md#validate-by-default-mutating-commands)
for what the edit gate checks. Run `debundle-run` to validate reconstruction.

## Declaring a module's imports

`imports:` in a module YAML fixes that module's static imports for the
operations CLI, in order ([SPEC.md](../SPEC.md#declared-module-imports)):

```yaml
imports:
  - module: features/views/table # read from: a named import
  - chunk: vendor # an original provider, by chunk ID
  - module: features/views/journalview # nothing read: a bare import that orders evaluation
```

Declare a list only where the derived order is wrong, e.g. to order a lazy
import cycle. A declared list is never extended: when the module starts
reading another module, add it here or the operations CLI refuses the move.

## Comments and notes

Module YAMLs, binding annotations, and `claim_statement` entries accept
optional `comment:` and `note:` strings; the config's `host_behavior` block
accepts `note:` only, for the audited executable's identity (<../SPEC.md> § Host
behavior). `comment:` survives rebuilds and emits
into generated JS: a module comment at the top of its file, a binding comment
above its declaring statement, and an anonymous-statement comment above its matched
statement. An empty comment emits nothing. Claimed declarators of one
`var`/`let`/`const` list emit as separate statements, each with its own comment;
bindings of one destructuring declarator share a statement, with their comments
stacked in pattern order.

Use `comment:` to explain intent, invariants, and module relationships. Keep
debt rationale, provenance, source-unit IDs, and source-call trivia in non-emitting
`note:` (or omit them). Both fields survive YAML rewrites; `#` YAML comments do
not, because the rewriters re-emit the files without them. Per-binding metadata
belongs under `annotations.<export_name>`, which also accepts `purity`, `effect`,
`initializer_purity`, `initializer_binding_effects`, `pure_members`, and
`no_sync_callback_members`.

On `modules merge`, non-empty source-module comments join the target comment
with `--- from <source>:` dividers. The command adds `merged from: <sources>`
provenance to the target's module-level `note:`, composing with any existing
note. For binding moves and automatic cleanup of drained sources, see the
[batch contract](../rust_pipeline/docs/cli.md#batch-atomicity-bindings-assign).

### Workflow: authoring `comment:` fields

Module YAMLs and binding annotations use the same fields as
`claim_statement` entries:

```yaml
# Module YAML
comment: |
  Coordinates foo registrations and lookup state.

members:
  - name: FooAccessor
    selector:
      binding: { name: a, kind: variable_declarator }

annotations:
  FooAccessor:
    comment: |
      Reads the active foo registry without mutating it.
```

Edit module and binding comments via the CLI. Binding comments are stored in
`annotations.<readable-or-minified-name>.comment`, including source-match
bindings (assumes
`DEBUNDLE_MODULES` is exported; pass `--modules <dir>` otherwise):

```bash
# Set a member's comment from a positional arg.
debundle bindings comment a "Accessor for foo state."

# Open $EDITOR (fallback $VISUAL, then vi) pre-populated with the current comment.
debundle bindings comment a --edit

# Read the current comment (plain text on tty, JSON on pipe).
debundle bindings comment a

# Remove the comment entirely.
debundle bindings comment a --clear

# The same modes for module-level comments.
debundle modules comment runtime/foo --edit
```

`<sym>` accepts minified or readable; `<module>` is the module path
relative to `$DEBUNDLE_MODULES`.

Anonymous-statement comments have no CLI; author them in YAML.

A binding that cannot yet be stabilized records its blocker in a `note:`:
<selectors.md> § Selector debt.

## Renaming or disabling a module

Rename whole modules with the gated `modules merge --batch` workflow in
<../rust_pipeline/docs/cli.md#whole-module-merge-batches>, using one source and a new target per entry.
This retains attached claims and metadata and validates the whole batch before
writing. Explicit `.yaml` targets preserve filename casing.

To disable a module, a non-`.yaml` suffix makes the compiler skip the file:

```bash
# Disable: any non-.yaml suffix makes the spec compiler skip the file.
mv $DEBUNDLE_MODULES/runtime/plugins.yaml $DEBUNDLE_MODULES/runtime/plugins.yaml.disabled
```

The next mutating command (or `debundle-run`) re-validates and
surfaces any resulting atom split as a gate diagnostic.

## YAML text preservation

Edit commands may reserialize a whole YAML document, change unrelated formatting
and drop comments. Preserving untouched text is not an authoring requirement.
Semantic correctness, validation before writes, atomic replacement and accurate
dry-run reporting remain requirements. Persist important annotations in supported
spec fields such as `note:`, not comments that a serializer may discard.

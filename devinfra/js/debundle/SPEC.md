# Debundle: specification

What `debundle` guarantees to spec authors: spec scope, selector resolution and
assignment. The Rust pipeline's CLI invocations, reports and the author
assertions its analysis trusts: <rust_pipeline/SPEC.md>.
How to write selectors: <docs/selectors.md>. Selector-resolution implementation:
[selector_resolution.md](https://github.com/agentydragon/ducktape/blob/devel/devinfra/js/debundle/docs/selector_resolution.md). Design and correctness
proof: [design.md](https://github.com/agentydragon/ducktape/blob/devel/devinfra/js/debundle/rust_pipeline/docs/design.md).

The experimental Lean-certified splitter has a separate
[import guarantees specification](https://github.com/agentydragon/ducktape/blob/devel/devinfra/js/debundle/lean/docs/import_guarantees.md).
Its graph proof, client boundary and deployment premises do not change
the `debundle` CLI guarantees in this document.

## Input and spec scope

One run or validation resolves one exact spec against one configured input
program. The program may contain multiple chunks; each entity is resolved only
against the chunk named by its spec tree. The matcher does not consult another
spec or another source snapshot. Structural matching follows the rules below:
tree equality with the documented holes and consistent lexical alpha-renaming.

Authoring tools may inspect that same spec and source, then report selector
diagnostics or propose structural candidates. Those reports do not establish
semantic intent and do not change the spec unless an author explicitly applies
an edit. A new upstream snapshot needs its own reviewed spec and exact validation
against that snapshot.

The `modules apply` and `modules merge` authoring edits may combine source-match
records with byte-identical templates and matching metadata into one ordered
capture list. Conflicting notes or overlapping local captures remain separate.
The combined document passes the same production selector resolution and edit
gate before writing; regrouping does not bypass source-unit identity checks.

`modules apply --dry-run --analysis` may additionally report statement-order
commutation for its exact complete post-edit module map, after drained modules
are removed. This opt-in assessment requires a verified staged artifact and
the full-tree transform context for one graph chunk; its source and output
roots must be supplied explicitly rather than inherited from environment
defaults. It is report-only: the
existing complete identity, realizability, and atomic-group gates remain
authoritative, and the assessment does not establish replacement, privacy, or
singleton guarantees.

`modules merge --batch` composes all requested whole-module merges before one
edit-gate check. Rejected plans and gate failures leave every source and target
unchanged. Successful batches retain exact physical filenames and all claim and
metadata fields, write every target before deleting sources, and use atomic
per-file replacement rather than a crash-atomic multi-file transaction.

Verified ownership-changing edits require module trees without symlink entries.
Writing one module must not silently change claims read through an untouched
alias. Rejected edits leave the authored files unchanged.

## Import priorities

Every materialized chunk requires an `import_order` entry containing each
emitted nonentry owner exactly once, including retained empty authored modules
and generated residual modules. Paths are logical module paths relative to the
chunk's configured module roots. Entry is implicit and must not appear in the
list. An all-entry chunk declares `[]`; omission does not select a default.

The supplied priority orders each module's canonical intra-chunk import targets,
including entry's universal fanout. Imports of entry target the already active
root. Ordinary ESM DFS determines completion order; the priority is not a promise
that module bodies finish in that list order. Missing, duplicate, unknown or
entry owners are errors. A rejected priority is never repaired by trying another
ordering and does not prove that every ordering would fail.

Assignment reports and plans retain the exact supplied priority. A plan binds
its complete ownership changes and final priority to the same source/spec graph
identity. Preview and apply use the same full-assignment verifier and selector
writer preflight; combining plans or changing inputs requires rechecking.

### Declared module imports

A module YAML may declare its static imports with `imports:`, an ordered list
of import entries. An entry with `module` alone names a logical module in the
same chunk. An entry with `chunk` alone names the entry of that chunk. An
entry with both keys names a logical module relative to the named chunk's
module roots. Module paths are canonicalized as in `import_order`.

The config's `chunk_imports` map uses the same entry forms for the static
imports of chunk entries. List order is the declaration order. Omitting a
chunk leaves its imports to the consumer to derive. An explicit `[]`
declares that the entry has no static imports. Canonical placement JSON
includes `chunk_imports` in the chunk's placement row only when declared.

The transform pipeline rejects these declarations. Module YAML `imports:`
requires a nonempty list. Both declaration sites reject repeated entries
and unknown keys. The Lean operations checker verifies dependency coverage and
evaluation order. [Operations import order](https://github.com/agentydragon/ducktape/blob/devel/devinfra/js/debundle/lean/operations/README.md#import-order)

### Residual source intervals

A module YAML may claim a `residual_interval` with the chunk's
`source_sha256`, a zero-based `start` ordinal, an exclusive `end` ordinal,
and the ordered list of `expected_units`. The Operations CLI and the Rust
placement exporter resolve the complete structural spec first. They claim
only the unowned executable units in the interval, with their original local
names. Imports, export lists and reexports cannot be claimed this way.
The interval must match the exact source digest and a nonempty list of
ordinals. Two residual intervals cannot claim the same unit.

A whole-owner subset can include these claims. A subset selecting individual
bindings or anonymous statements does not include them. All subsets validate
the same full-spec residual coverage. The Rust transform pipeline refuses
this field.

## Unassigned source

Every configured chunk selects one `unassigned_mode` destination policy:

| `kind`                 | Destination of unclaimed source                                                                                                                                                                                                                                                                                                                                              |
| ---------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `inline_in_entry`      | Keep it in the chunk entry.                                                                                                                                                                                                                                                                                                                                                  |
| `catchall_file`        | Collect it in `target`, defaulting to `residual/unhandled`.                                                                                                                                                                                                                                                                                                                  |
| `per_atomic_group`     | Emit one module at `__auto/atomic_groups/NNNN` per wholly unclaimed atomic group.                                                                                                                                                                                                                                                                                            |
| `coarse_atomic_groups` | Optionally complete atoms for listed sole authored owners, then group remaining wholly unclaimed atoms by strict fixed-owner reachability and fine evaluation interval when their public export names have compatible origins; then co-locate complete actual mutual SCCs made only of generated residual modules when their combined public export names remain compatible. |

Generated numeric path suffixes are layout labels, not stable owner identities.
In particular, extracting atoms under `per_atomic_group` can change which groups
remain unclaimed and renumber their emitted filenames. Saved plans preserve
logical authored destinations; they do not promise that generated output paths
remain unchanged.

The optional owner list is an array of chunk-local authored module paths:

```yaml
unassigned_mode:
  static/app:
    kind: coarse_atomic_groups
    complete_partial_atomic_groups_for:
      - features/runtime
```

Each listed path must identify a module in the complete authored roster for
that chunk. The planner adopts only currently unclaimed source units of atoms
with exactly one authored owner, and only when that owner is listed. Atoms with
multiple authored owners remain split for the ordinary gate to reject.

An atomic group contains source units that must stay together. Explicit claims
are retained; selecting a destination policy does not relax the complete
assignment's realizability checks. A partial claim is never silently completed:
when a spec claims a mutable binding but not a function that assigns it (or the
reverse), the unclaimed endpoint follows the residual policy and the ordinary
gate rejects the cross-destination rebind. Claim both endpoints in one module
to co-locate them. A wholly unclaimed atomic group follows the residual policy
as a unit. The generated-module policies preserve
every binding and anonymous statement in its source unit. Coarse grouping is a
deterministic placement heuristic. Its cycle refinement uses the normal
complete-assignment gate's typed actual mutual-SCC diagnosis and merges only
whole SCCs whose members all have generated-residual provenance. It preserves
authored plans and their existing claims; the explicit completion option adds
only otherwise-unclaimed members to one named sole owner. Authored owner
completion is recorded in `modules.json`. The ordinary gate remains
authoritative after placement and rejects mixed-owner atomic groups, authored or
mixed SCCs, and any remaining actual eager TDZ cycle.

## Entities

An **entity** is one thing a spec places in a chunk: a module member, a
`source_matches[].bindings[]` entry, or a `claim_statement` entry (an
anonymous statement). Each
entity's selector names the places it may occupy: a top-level declaration or
import binding, or one top-level statement.

An entity is scoped to its module's chunk, and only that chunk's places are its
candidates. In a tree spec, each module tree names the chunk its modules are
scoped to; several trees may name the same chunk, and their modules then share
it as if authored in one tree.

Tree specs also accept per-chunk `chunk_renames` with the flat-spec semantics;
see the [tree authoring example](docs/spec_editing.md#tree-spec-configuration).
These names apply to bindings left in the chunk entry after module claims,
without claiming or moving them. They do not change module-tree selector scope
or graph-reported ownership. `chunk_renames` is the sole source for these names
in every chunk, including the main chunk.

Explicit binding renames must preserve reference resolution after JavaScript
emission erases parser identity. A rename is rejected when its introduced
target spelling would capture an unchanged reference that the parser resolved
as unbound; resolved references already being renamed remain governed by their
exact binding identity. This applies to `chunk_renames` and logical-module
member renames.

`selector.binding.kind: import_specifier` names an imported local. Source checks
recognize named, default, and namespace imports. Logical-module member
re-exports currently materialize named imported locals only; member claims for
default and namespace imported locals remain unsupported during reconstruction.

## Repeated `var` declarations

Repeated declarations of the same module-scoped `var` denote one binding.
Selecting or renaming that binding applies to every declaration site, including
sites inside top-level control flow. A structural selector may identify it from
any of those sites. Its declarations must share one output module; initializers,
reads, and mutations retain their observable order. A bare redeclaration does
not reset the binding. Other duplicate declaration combinations remain unsupported.
Binding selectors canonicalize to the first declaration site. A `source_match` used as a source-unit endpoint
(<rust_pipeline/SPEC.md> § Native integrity inputs, § Commuting statements) selects the declaration
site its template matched, so every site is addressable there; a template
matching several sites of one binding is an ambiguity error. Control-flow
statements containing `var` move intact; all bindings they declare must be
assigned to the same destination.

## Matching

Only the shape matcher decides where a `source_match` template matches. A
template matches a place when their syntax trees are equal up to:

- **holes** — `ANYTHING`, `EXPR`, `STMT`, `STMT_LIST`, `DECLARATORS`, `SEQ_EXPRS` and
  the other hole keywords of <docs/selectors.md> match any subtree of their kind;
- **alpha-renaming** — binding and value identifiers match any identifier,
  consistently within their lexical scope.

A **free** identifier, one the template uses but never declares, is not always
alpha-renamed. In order, it is:

1. a hole keyword;
2. a **reference** to the spec entity exported under that name: by the
   template's own module if it exports one, else by the one other module that
   does. A name several other modules export makes the template `invalid`;
3. an unshadowed **global** (`Object`, `window`, `console`, …) if the chunk
   neither declares nor imports that name at top level: it matches only itself;
4. otherwise alpha-renamed.

A place matches a reference only where the free name binds, throughout the
match, the one chunk identifier the referenced entity takes, whichever selector
pins that entity. A reference to an entity whose own selector fails before
references are applied (`no_match`, `too_broad`, `invalid`) alpha-renames.

A `source_matches[]` binding may claim a free identifier of its template
instead of a declaration (**pinning by use site**). Its entity is the top-level
declaration that identifier binds to, throughout the match; a match where it
binds no top-level declaration, or different identifiers in different scopes,
is not a place of that entity. A claimed free identifier is the entity's own
binding, never a reference or a global. A claim of free identifiers only does
not claim the matched statement.

A `source_matches[]` entry with `exact: true` skips alpha-renaming: its
identifiers must equal the chunk's. Literals, operators, member property names,
object keys and tree structure are significant.

A `source_matches[]` entry with `claim_statement: true` claims an anonymous
statement instead of `bindings[]`; its `match` may contain a contiguous run of
top-level statements. The final statement is the only claimed place; preceding
statements constrain the match through their shape and free identifiers and may
be owned by other entities. The context form requires an anonymous final
statement. An `exact: true` entry contains exactly one statement. A context
window does not use a top-level `STMT_LIST` hole. A module's anonymous
statements are numbered by their order among its `claim_statement` entries.

## Assignment

Each entity takes the one place its own candidates leave:

- the places its selector matches, narrowed only by the entities its template
  references, once each of those is down to one binding;
- another entity's claim never narrows them: an entity whose other places are
  claimed elsewhere stays `ambiguous`.

No two `source_match` or anonymous-statement entities of a chunk may take the
same place, whichever modules or trees they come from; two that do are
`unsatisfiable`.

## Outcomes

Every entity gets exactly one outcome, in one record format shared by `run`,
`spec validate` and `spec match-selector`:

| Outcome                                   | Meaning                                                                                                                                                                                    | Severity |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------- |
| `resolved`, `resolved_by: own_selector`   | its selector alone matches one place                                                                                                                                                       | ok       |
| `resolved`, `resolved_by: own_references` | several places match its selector; only one agrees with the places of the `references` it names                                                                                            | ok       |
| `no_match`                                | no place satisfies its selector and constraints; a one-statement template may list up to 3 `nearest_unclaimed` statements (no entity claims them), closest first, with where each diverges | error    |
| `unsatisfiable`                           | resolved to the same place as another entity; `witness` names the colliding entities and the place                                                                                         | error    |
| `ambiguous`                               | its candidates leave several places; at most 5 are listed, with `truncated` when more exist, else with `differentiators` (below)                                                           | error    |
| `conflict`                                | none of the places its selector matches agrees with where the entities its template references (`with`) resolve                                                                            | error    |
| `too_broad`                               | its selector matches more than 100 places, and it takes no further part                                                                                                                    | error    |
| `duplicate_claim`                         | resolved to a binding another entity already claims; `declaration` gives the original body index (`body_index`) and its keyword `kind` (`function`, `const`, `import`, ...)                | error    |
| `invalid`                                 | its selector does not parse, uses an unsupported construct, or its matches do not map to places                                                                                            | error    |

An `ambiguous` outcome's `differentiators` give each listed place that has one
a stable anchor the other listed places lack: a literal, object key, class
member, member-path call, declaration kind or arity, in the place's own
statement or else in the statement adjacent to it. A place with none is not
listed there, and the report says when no place has one. JSON retains the
anchor as a typed `{kind, value}` feature rather than a human label.

An `invalid` outcome's `error` is a structured report with a `cause` discriminator
and a human `message`. Parse errors retain the selector's source, field, logical
module and every native parser diagnostic; a diagnostic's optional `range`
contains source-relative byte offsets. Unsupported matcher/fact constructs,
binding projections, ambiguous template references and invalid spec claims keep
their own typed details. Native parser and matcher causes remain intact until
report projection; human output includes complete causes and selector context.
Unexpected operational failures propagate as command errors.

Each `nearest_unclaimed[].reason` is a tagged object with a `code` and the
corresponding syntax evidence (declarator index and shapes, class member key,
item category/kind, or uncovered declarator gap). Scores rank diagnostic
similarity only. Human output renders the same evidence at presentation time;
serde does not render reason text.

Entities that resolve to one place each report `unsatisfiable`, with `group`
naming the first of them as a chunk-local identifier. The `witness` names them
and the place: its post-split `source_unit` ordinal, original `body_index`, and
their bindings there. Witness members participate in that conflict; the other
bindings of their `source_matches[]` groups are blocked. Other entities
resolve normally.

`run` and `spec validate` in both modes give each entity the same outcome. The
edit gate and `describe` resolve only `source_matches[]` entries and anonymous
statements, without the spec's other members, and give those entities the same
outcome, except that a template reference to any other member alpha-renames
there. Only the pipeline
(`run`, `spec validate --spec`) reports `duplicate_claim`. `spec match-selector`
resolves its selector as a spec of one entity, so a selector resolved by its
references in a spec is `ambiguous` there.

`spec validate` also reports selector-validation evidence independently of its
issue rows. `checked` counts one member, one expanded
`source_matches[].bindings[]` entry, or one anonymous statement that was
evaluated; parse or resolution failures count as checked but not matched.
`matched` counts checked entities whose final outcome is `resolved`, including
those resolved by references. A module-level diagnostic such as
a stale annotation can fail validation without adding a selector to these
counts. `success` means there are no error-severity selector outcomes and every
checked selector matched. It describes selector validation only; it does not
claim that the assignment gate, emission, or runtime checks passed. An empty
selection reports success with `checked: 0` and `matched: 0`, making clear that
no selectors were evaluated. Outcome rows remain diagnostics, not the source of
these totals. If the full pipeline stops before all configured chunks report,
`spec validate` preserves that error instead of returning partial evidence.

## Modes

- **Keep-going** (the default): every outcome is reported, entities with an
  error outcome stay unclaimed, and a chunk with any error outcome fails once
  all of its outcomes are reported. Every chunk is reported; the run fails
  with the first failing chunk in chunk-id order.
- **Fail-fast** (`--fail-fast`): the first error outcome stops the run. Outcomes
  come in a fixed order: every chunk's duplicate claims, then every chunk's
  resolved outcomes, chunks in chunk-id order.

Warnings never stop a run.

## Readable names and the chunk public surface

`name:` on a member and the name assigned to `source_matches[].bindings[]`
name the spec-owned binding in its logical module. If the source chunk already
exports that binding, emitted output keeps the original chunk export name and
adds the spec name as a second export of the same binding. The two ESM export
names are live aliases; existing consumers therefore remain compatible.

`annotations:` is keyed by the final readable binding name. Each key must be
unique within its module YAML; duplicate keys are rejected while loading the
spec instead of one annotation silently replacing another. Distinct keys retain
their separate annotation data.

Named imports in other processed chunks may import the readable alias and bind
it locally under that readable name. This import-local change is conservative:
a collision with an existing or nested binding, an ambiguous alias, or an
unprocessed importer leaves the old import form unchanged. Dynamic imports and
namespace imports continue to use the original minified export names. Bindings
without a spec-assigned name are not changed by this cross-chunk pass.

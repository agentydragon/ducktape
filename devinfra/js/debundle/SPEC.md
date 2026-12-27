# Debundle: specification

What `debundle` guarantees to spec authors: how a spec is read, how selectors resolve, and who owns
what. When a split is accepted: <cli/SPEC.md>. How to write selectors: <docs/selectors.md>.

## Input and spec scope

One run resolves one spec against one input program. The program may have several chunks. Each
entity is resolved only against the chunk that its spec tree names. The matcher consults no other
spec and no other build. A new build needs its own reviewed spec and its own check.

Tools may report diagnostics or propose selectors. They do not establish what an author meant, and
the spec changes only when an author edits it.

Soundness is required. If the checker cannot prove a safe split, that is a gap. If it accepts a split
that breaks a promised observation, that is a defect: block the case until the rule is fixed. A
heuristic, a success rate or a passing example is no proof.

### Placement planning is out of scope

The author decides which source units belong in which JavaScript modules.
The YAML describes that decision. Resolve its selectors against the input,
apply the declared policies for helpers and unassigned units, and freeze
the resulting unit-to-module mapping before checking behavior.

A selector must identify its intended target unambiguously. Report missing,
ambiguous or conflicting claims to the author. Do not use backtracking,
constraint solving or a successful equivalence proof to choose between
possible assignments. If the requested partition cannot be certified,
refuse it. Any future placement planner belongs upstream: it could propose
YAML for review, outside the debundler.

Freeze one layout of whole top-level statements and its complete ordered
request lists. Check it once. A failed check goes back to the author;
never infer an order, retain earlier requests or retry a different plan.

## Chunk blocks

The spec root has one `chunks` block per chunk that the spec configures. It
holds everything about that chunk: its bundle `file`, `module_roots`,
`unassigned_mode`, `import_order` and `imports`. The block's key is the chunk
name used everywhere else in the spec, so a spec can use readable names. Refuse
a chunk without a file, a chunk bound both by `file` and by `--chunk`, two names
for one file, a module root claimed by two chunks, and unknown keys. When no
chunk claims a module root, the whole module tree belongs to the main chunk.

## Import priorities

Every materialized chunk requires an `import_order` containing each
emitted nonentry owner exactly once, including retained empty authored modules
and residual modules. Paths are logical module paths relative to the
chunk's configured module roots. Entry is implicit and must not appear in the
list. An all-entry chunk declares `[]`; omission does not select a default.

Owner priority cannot supply or override any request list. Ordinary
ESM traversal follows the actual ordered edges. Module bodies need not
finish in owner priority order.

### Declared module imports

Every emitted owner needs an explicit ordered list: `imports` in the
module's YAML, and `imports` in the chunk's block for the chunk entry. Account for retained
empty modules and residual owners too. Write `[]` for no requests; omission is an error even if
the checker could guess the only possible order.

An entry names a logical `module` in the same chunk, a `chunk` entry, or a
`module` relative to the specified `chunk`. Resolve paths as in `import_order`.
Reject missing rows, duplicates, unknown keys or targets and uncovered
dependencies. Several imports of one target share one entry, at the first of
them. Preserve side-effect requests and list order from input
through placement, linking, printing and physical readback. Refuse a
layout the input format cannot express.

Lean Debundle requires these rows during conversion, before checking
any moves. A selector-only resolution report can still describe incomplete
input; it does not authorize publication.

## Unassigned source

Every chunk selects what happens to the source that no module claims:

| `kind`            | Destination of unclaimed source                              |
| ----------------- | ------------------------------------------------------------ |
| `inline_in_entry` | Stays in the chunk entry.                                    |
| `catchall_file`   | Goes to the module `target`, by default `residual/unhandled` |

A catchall module needs an import list like any other. Debundle never invents a module, a path or an
import to satisfy an order.

## Repeated `var` declarations

Repeated declarations of the same module-scoped `var` denote one binding.
Selecting or renaming that binding applies to every declaration site, including
sites inside top-level control flow. A structural selector may identify it from
any of those sites. Its declarations must share one output module; initializers,
reads, and mutations retain their observable order. A bare redeclaration does
not reset the binding. Other duplicate declaration combinations remain unsupported.
Binding selectors canonicalize to the first declaration site. A `source_match` used as a source-unit endpoint
selects the declaration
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
3. a name from the [selector globals](selector/globals.json)
   (`Object`, `window`, `console`, …) if the chunk neither declares nor imports it at top
   level. It matches only itself. This list is independent of the host model.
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

In a `source_matches[]` entry, top-level statements match in order and are
adjacent by default. A top-level `STMT_LIST;` or `STMT_LIST_name;` matches
zero or more intervening statements, including statements with side effects.
The fixed statements share the same identifier correspondence across the gap.
The gap itself contributes no bindings or claims. If several alignments
survive reference narrowing, each target still needs a unique place.

Identifiers in every `source_matches[]` entry are alpha-matched. Literals,
operators, member property names, object keys and tree structure remain
significant.

A `source_matches[]` entry with `claim_statement: true` claims an anonymous
statement. Its `match` must end with a single statement pattern. A trailing
`STMT_LIST` is invalid because it identifies no particular statement. Only
the final aligned statement is claimed. Earlier patterns constrain the match
through their shape and free identifiers. Other entities may own any of the
preceding statements, including those in gaps. A module's anonymous statements
are numbered by their order among its `claim_statement` entries.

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

Every entity gets exactly one outcome:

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

A `no_match` for a multi-statement template can include a
`selectorFailure.first_mismatch` hint. `logical_module` and `selector_index` identify the selector in
the chunk. `window_start` is the nearby window's first statement in the source body.
`template_index` and `body_index` locate the first differing statement in the template and the source,
respectively. All indices start at zero. `template_span` and `source_span` are half-open UTF-16 ranges
in the decoded `match` text and original chunk: use `text.slice(span.start, span.end)`.
When the first differing statement matches structurally from a fresh alpha state but conflicts with
the bindings established by the matched prefix, `incompatible_binding` gives the first conflicting
identifier as `{template, source}`. Structural or literal mismatches do not include this field.
When a selector is rejected because projected references eliminate all of its candidates,
`selectorFailure.propagation_chain` identifies the reference and settled target binding at each step
that narrowed the chain. It contains at most eight steps; each step reports the number of candidate
rows that binding eliminated. The field is absent when no projected-reference chain explains a
conflict.

For a single top-level `STMT_LIST`, `gap.template_index` counts the gap as one template item.
With two gaps, `gaps` lists the same objects in template order. The half-open interval
`[body_start, body_end)` identifies the source statements skipped by that gap; a gap can skip zero
statements. Identifier bindings carry across each gap.

For a deferred `AST_CONTAINS_BINDING` predicate, the hint uses the exact bindings from the replay
that found no matches. An unresolved anchor or a replay error leaves that selector without a hint.

The hint compares at most 32 complete windows using the first two fixed statements as anchors. It favors the
longest matching prefix, then the earliest start, then the fewest skipped statements in total. An internal gap
can skip up to seven statements in a probe; a leading or trailing gap takes width zero. If the first fixed
statement differs, the second must match. A refusal probes at most one template of up to 16 items with at
least two fixed statements and at most two gaps, with a separate limit of 4,096 matching steps. A missing
range, an exhausted probe or no nearby match leaves the hint absent.
The window is a suggestion for inspection and makes no ownership claim.

When a multi-statement selector and another owner claim the same source unit,
`selectorFailure.first_conflicting_capture` identifies the first such capture in module, selector, then
`bindings` order. `selector_index` and `target_position` start at zero. For a named capture, `target_binding`
names the template identifier and `binding` names the source identifier. An anonymous claim identifies its
final statement. `owners` lists the distinct module paths that claimed the unit in this chunk.
When source ranges are available, `source.slice(source_span.start, source_span.end)` gives the declarator
or statement in the original chunk (UTF-16 code units, end exclusive). A mismatch, an unclaimed context
statement or two names in a single owner do not establish competing ownership.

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
similarity only. Human output renders the same evidence.

Entities that resolve to one place each report `unsatisfiable`, with `group`
naming the first of them as a chunk-local identifier. The `witness` names them
and the place: its post-split `source_unit` ordinal, original `body_index`, and
their bindings there. Witness members participate in that conflict; the other
bindings of their `source_matches[]` groups are blocked. Other entities
resolve normally.

## Readable names and the chunk public surface

`name:` on a member and the name assigned to `source_matches[].bindings[]`
respell the spec-owned binding in its logical module
([Debundle § Renaming bindings](cli/README.md#renaming-bindings)).
An original chunk's public export names do not change: the printer writes
`export { count as b }`.

`annotations:` is keyed by the final readable binding name. Each key must be
unique within its module YAML; duplicate keys are rejected while loading the
spec. An annotation takes only `comment:` and `note:`.

## Comments

Debundle prints authored `comment:` text into rewritten modules as `//` lines:

- module `comment:` at the top of the module's file, then a blank line;
- `annotations.<name>.comment` directly above the declaration of the member published as `<name>`;
- `source_matches[].comment` (`claim_statement: true`) directly above the claimed statement.

Each line terminator (`\n`, `\r`, U+2028, U+2029) starts a new `//` line, so comment text
never becomes code; `*/` needs no escape. Trailing whitespace and trailing blank lines are
dropped; an interior blank line prints as `//`. `note:` is never emitted. A module published
byte for byte (no move, rename or import change) carries no comments.

Comments do not change the parse, so the syntax comparison cannot see them. Rereading each
printed module therefore also checks the text between its top-level items: exactly the planned
comment lines before each item, and whitespace elsewhere. An injected, altered or dropped
comment refuses publication like any other mismatch. The text sits outside every callable's
source range, so `Function.prototype.toString` and the callable-text check are unaffected.

# Selector resolution

How the spec's selectors become one outcome per entity. What the outcomes
guarantee is <../SPEC.md>; this is how they are computed.

## Inside the resolve

1. **Entities.** A member carries a name pin or a `source_match` template.
   `source_matches[].bindings[]` entries sharing one
   template form one group entity even when only one binding remains; an
   anonymous statement is an entity of its own. Each entity is scoped to its
   chunk, and a module is scoped to the chunk its tree names; several trees
   may name one chunk.
2. **Candidates.** The shape matcher lists every place a
   template matches, and each place maps to its source unit (a post-split top-level
   statement) and binding through the chunk's structural analysis. A template
   with no place is `no_match`, one with over the candidate cap
   is `too_broad`, and a matcher error or a place
   with no source unit (an import specifier declares none) is `invalid` — all before
   any decision. A name pin's place is the first top-level declaration of its
   name (when one is of its kind); a pin with none is `no_match`. A `bindings[]` local the
   template uses without declaring (pinning by use site) is placed at each
   non-import top-level declaration of the identifier it bound in that match;
   a match where it bound none, or two identifiers, yields no row.
   An anonymous `source_match` can use `STMT_LIST` gaps before its final
   statement. Its row projects only that statement's source unit. Context
   and skipped statements add no claims and never collide. Free-identifier
   bindings are threaded through the matched statements across gaps.
3. **References.** Each entity's rows are narrowed by the entities its
   template names until nothing changes (§ Template references).
4. **Decision.** Each target is decided on its own rows: one distinct place
   resolves it, several leave it `ambiguous` with those places. No target's
   claim narrows another's candidates. Targets that resolve to one source unit
   then collide (§ Collisions).

No reference relates two chunks' entities, so a place is always one chunk's:
two chunks never compete for it.

## Order

A chunk's `Resolution` lists its outcomes in a fixed order: entities the matcher
failed on (`invalid`), then entities rejected once their template references
narrowed their places (§ Template references: `no_match`, `too_broad`,
`conflict`, `invalid`), each set as anonymous statements, then `source_matches[]`
groups (including one-binding groups), then standalone `source_match` members,
in module order; then name pins with no place, then the other anonymous
statements, then the other members
(name pins, then `source_matches[]` groups, then
standalone `source_match` members, each in module order).

Outcomes are recorded in chunk-id order: duplicate claims first, in request
order, then each chunk's resolution outcomes.

## Outcomes

The kinds and their severities are <../SPEC.md> § Outcomes. An `ambiguous`
entity lists a bounded number of its places.

## Template references

Every template row, member or anonymous statement, carries `free_bindings`: the
chunk identifier each free template name bound throughout that match (a name
that bound two identifiers is absent). The resolve classifies each free name
(<../SPEC.md> § Matching) and narrows the entity's rows: a global must have
bound itself, a name-pin reference the pinned name, and a reference to a
projected `source_match` entity must be present at all.

`settle_references` then repeats to a fixpoint: a referenced entity whose rows
all bind one name for that export filters its referencers' rows to that name.
A reference to an entity still open (its rows bind several names) narrows
nothing. An entity whose rows all disagree with a reference is `conflict` with
the entities referenced.

A template with `AST_CONTAINS_BINDING(Anchor)` is matched only after this
fixpoint gives each anchor a binding (a name pin, a frozen member, or a settled
projected entity). Its rows then join the fixpoint, which may settle anchors of
other such templates. An anchor still open is `invalid`. Matching it against
every possible anchor binding instead would multiply rows by the references in
each candidate and leave nearly every function declaration as a candidate,
far past `MAX_CANDIDATES_PER_SELECTOR`.

An entity that had several places before its references narrowed them, and
one after, resolves `resolved_by: own_references`.

## Nearest unclaimed

Once a chunk's outcomes are recorded, each `no_match` template entity gets the
top-level statements no entity of the chunk resolved to that its template comes
closest to (`add_nearest_unclaimed`, scored by `source_match_diagnostics::fact_near_misses`,
bounded by `NEAREST_UNCLAIMED_MIN_SCORE` and `NEAREST_UNCLAIMED_LIMIT`). It
runs after the decision because "unclaimed" needs every entity's result; only a
one-statement template that is not all holes is scored.

## Strict resolution

Every entity must be unique on its own candidates, so a spec stays correct or
fails loudly when a later bundle moves code. What may narrow an entity's
candidates: its own template, its use-site pins (<selectors.md> § Pinning by
use site), and the entities its template names (`resolved_by: own_references`,
§ Naming other entities). Another entity's claim never does: a selector whose
other matches are claimed elsewhere stays `ambiguous`, and so does one that
only a referrer's template could place. `nearest_unclaimed` and
differentiators annotate failures and never resolve an entity.

## Differentiators

For each untruncated `ambiguous` outcome, `Selector.Diagnostics.differentiators`
compares the candidate statements, then their immediate predecessors, then
their immediate successors. At each offset, count each feature once per
statement across all candidate sites, including sites that already have a hint.
For each site still missing a hint, take the best stable feature with count
one. All eligible features have the same selectivity, so a single pass in
encounter order suffices.

A hint can name a literal, object key, class member, member-path call,
declaration kind or arity. Volatile literals and bare callee names are
ineligible. Places sharing a statement never receive a hint. With more than
five distinct candidates, the outcome is truncated and omits hints because
an unlisted place could share the anchor.

## Collisions

Two `source_match` or anonymous-statement targets that resolve to one source
unit, from any modules or trees of the chunk, are both `unsatisfiable`. A name
pin may share its unit. The witness names the colliding entities and
the unit with their bindings; a `source_matches[]` group colliding through one
binding blocks its other bindings with the same witness. One group claims its
statement once, so its own bindings never collide with each other, and neither
does an anonymous template's context.

`conflict` remains the separate outcome for an entity whose rows all disagree
with a template reference (§ Template references).

### Rejected: joint assignment

The resolve once solved each group of interacting entities jointly with CP-SAT
under `all_different`, so another entity's claim could decide an entity
(`resolved_by: elimination` or `referenced_by`). Such an entity moved silently
when its claimer was edited. On 2026-12-05, across Excalidraw, Tana web, Claude
web and Claude CLI (14,895 entities), only 4 entities depended on it, and each
had a use-site or `AST_CONTAINS_BINDING` anchor instead. Dropping the solver
also dropped the OR-Tools build.

## The shape matcher

### Rejected: tree matching as solver constraints

Encoding `source_match` as finite-domain constraints over AST nodes, so a
CP-SAT solver matches instead of the shape matcher, was measured on the largest known
downstream chunk (6.81 MiB) and abandoned. With `-c opt` binaries the matcher
resolved all 6,179 `source_match` selectors in 11.1s warmed; the native encoding
took 7.1s for one, almost all of it model construction (the CP-SAT search of
that request took 0.02s), and a whole spec timed out at 120s before reaching
the solver. A finite-domain solver has no index over AST shape, so the encoding
rebuilds what `selector_match::Index` already provides. Measured `-c opt` on a 4-core host, 2026-09-17; the
ratio is the result.

### Rejected: binding free template names in the root frame

Binding a template's free names (referenced, never declared) in the matcher's
root frame would make one free name mean one chunk identifier across the whole
template. The root frame's bijection then rejects real templates that rename a
declaration yet reference it by its chunk spelling: in
`const wrap = () => use(q), readable = () => 1;` against the chunk's
`const w = () => use(q), q = () => 1;`, the free `q` and the declared `readable`
both need chunk `q`. On the largest downstream spec that turned 16 resolved group bindings
into `no_match` (2026-09-24). Free names bind in their frame like any other
reference; the matcher only records what each bound to, and reports a name that
bound two different identifiers as unbound.

## Interactive budget

Root `AGENTS.md` § Profiling applies. Interactive commands target under 10s on
warmed inputs for the largest known downstream specs; sustained runs over 60s
are priority bugs unless the command is an explicit offline/profile mode.
Matcher and index changes show a material wall-time drop on a broad workload,
not only a microbenchmark win.

Always record the compilation mode with a selector timing. A `fastbuild` binary
measured 5.1× slower than `-c opt` on the same single-selector probe, and 35×
slower on a historical large-graph fixture — `fastbuild` numbers are not
comparable to anything.

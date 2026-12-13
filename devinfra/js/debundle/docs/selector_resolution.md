# Selector resolution

How the spec's selectors become one outcome per entity. What the outcomes
guarantee is <../SPEC.md>; this is how they are computed.

## One resolve

`selector_resolve::resolve` (<../selectors/resolution/selector_resolve/lib.rs>) takes parsed chunks,
each with the spec entities scoped to it, and returns one `SelectorOutcome`
per entity. Every command that resolves selectors calls it, directly or as
`Chunk::resolve` of one chunk:

| Caller                                                                   | Chunks and entities                                                                                                                                                    | Uses the outcomes                                                                                     |
| ------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- |
| `run` (`rust_pipeline/lowering/materialize/`)                            | every chunk, with every module of it (of every tree scoped to it), less what `run` claims itself: import-specifier pins, duplicate claims, pins on undeclared bindings | claims each resolved entity, records the rest in `selector_diagnostics.json`                          |
| `spec validate --spec`                                                   | as `run` (it is a keep-going dry run)                                                                                                                                  | reports every non-`ok` outcome and lists each matched template's free identifiers                     |
| `spec validate --source-file` (`rust_pipeline/cli/validate.rs`)          | one chunk file, with every module file                                                                                                                                 | reports every non-`ok` outcome and lists each matched template's free identifiers                     |
| `spec match-selector` (`selectors/authoring/match_selector.rs`)          | the probe alone                                                                                                                                                        | reports its outcome                                                                                   |
| `synthesize-selectors` proof (`selectors/authoring/selector_codemod.rs`) | the candidate selector alone                                                                                                                                           | proven only when `resolved_by: own_selector` at the intended declaration                              |
| edit gate, `describe`, `peel` (`rust_pipeline/anonymous_resolution.rs`)  | every chunk source the dependency graph names, with module members as reference anchors, `source_matches[]`, and anonymous statements                                  | a claimed entity must resolve in one source and match in no other; name pins contribute static claims |

A command that needs a selector unique on its own resolves it as a spec of one
entity: its outcome is then its own candidates' verdict.

Selector synthesis first tries each requested declaration. If individual
claims fail, a maximal consecutive run of requested declarations with the same
shape may prove as one binding group. The proof must resolve every requested
binding to its intended declaration on its own selector. This shares the same
path for existing name-pin rewrites and fresh residual claims. It never adds
omitted declarations, crosses module destinations, or searches subwindows of
an ambiguous run.

## Exporting resolved ownership

Use `debundle spec resolve-placement --chunk CHUNK --out resolved.json` with the
ordinary `--spec` or tree inputs to feed an independent split checker. The
Bazel rule `debundle_resolve_placement` invokes the standalone
`//devinfra/js/debundle/resolver:debundle_resolve_placement` binary with the same flags.
Both entry points resolve the canonical selectors of all configured chunks in one pass.
An optional `--ownership-subset FILE` retains named modules, readable members,
and authored anonymous statement indices **after** resolution. Unknown,
ambiguous and conflicting claims fail the command even if the subset omits
them. This command accepts canonical owners only; fresh subset placements are
a different resolver scope.

The JSON object contains:

- `chunk_id` and `source_sha256`: the chunk ID and lowercase SHA-256 of the exact input bytes.
- `units`: one row per source unit in order, with a zero-based `ordinal` and
  `owner` (a canonical chunk-local module path, or `null` for entry). Each
  top-level variable declarator is one unit, including a whole destructuring
  pattern. Named claims carry `members`, a map from source binding to readable
  member; anonymous claims have an owner but no member map.
- `import_order`: the authored priority restricted to owners with retained
  units, in authored order. It is not a computed evaluation schedule.
- `module_imports` (omitted when empty): the [declared import lists](../SPEC.md#declared-module-imports)
  of owners in `import_order`, keyed by owner. The consumer derives imports
  for owners without a declared list.
- `chunk_imports` contains the requests declared for the original chunk.

In a subset export, both lists retain bare requests for original chunks and
requests for generated modules with selected units, in their declared order.
`--canonical-out` writes the complete lists from the same resolution.

Success establishes which units the selectors identify. A consumer must check
the fingerprint, assignment and its own execution and emission semantics.
This path does not build a dependency graph, apply vendor swaps, compute
residual groups, schedule the modules, emit JavaScript, or run the Rust gate.

The selector census records source-unit kinds and declarations. Placement
resolution collects binding references only for chunks with newly proposed
owners or a requested spec-gap report. Both use the same source-unit
ordinals.

## Placement-only resolution

`Chunk::resolve_placement` is a separate resolver scope for a new ownership
overlay. Its caller must first resolve the complete base assignment with the
ordinary `Chunk::resolve`, freeze that canonical `Resolution`, and supply the
source units already occupied after applying the caller's whole-unit closure.
The ordinary base resolve is unchanged.

Frozen base exports are read-only anchors, not overlay targets: their binding
identities constrain `source_match` references. Named-import anchors are added
explicitly after the complete import requests have passed ordinary validation
and retain the imported binding identity for `source_match` references.
Unresolved base outcomes cannot be frozen. Duplicate `(module, export)`
identities and overlay paths that reuse a frozen module path are rejected.
Global export-name collisions remain ambiguous even when entries happen to
share a binding or source unit; the resolver counts module entries.

The supplied occupied set is the caller's post-closure ownership result as
`SourceUnitOrdinal`s, not report-row `SourceUnitId`s or a raw selector-hit set.
Every overlay target excludes those units from its candidate domain, and
grouped or anonymous placements exclude a row if any claimed unit is occupied.
Overlay targets that resolve to one source unit collide (§ Collisions). The resolver validates that occupied ordinals belong to the chunk,
but does not compute ownership closure or decide which selectors should move.

This API proves selector placement only. It does not validate the full spec,
the dependency graph, edit-gate policy, or emitted JavaScript. Callers still
need the normal whole-assignment check and materialization/runtime acceptance;
placement resolution cannot replace them.

`spec match-selector --explain --statements` is a local structural comparison,
not a resolve. It uses the matcher directly on the explicitly selected range
and cannot certify a unique or globally valid assignment. See
<debugging_selectors.md> for the inspection and explanation workflow.

## Inside the resolve

The resolve is two halves, so `run` can do the first per chunk in parallel:
`Chunk::project` (steps 1–3, one chunk) and `solve` (step 4, every chunk).

1. **Entities.** A member carries a name pin or a `source_match` template.
   `source_matches[].bindings[]` entries sharing one
   template form one group entity even when only one binding remains; an
   anonymous statement is an entity of its own. Each entity is scoped to its
   chunk, and a module is scoped to the chunk its tree names; several trees
   may name one chunk.
2. **Candidates.** The shape matcher (`ChunkResolver`) lists every place a
   template matches, and each place maps to its source unit (a post-split top-level
   statement) and binding through the chunk's structural analysis. A template
   with no place is `no_match`, one with over `MAX_CANDIDATES_PER_SELECTOR`
   (100, `selectors/resolution/selector_outcome.rs`) is `too_broad`, and a matcher error or a place
   with no source unit (an import specifier declares none) is `invalid` — all before
   any decision. A name pin's place is the first top-level declaration of its
   name (when one is of its kind); a pin with none is `no_match`. A `bindings[]` local the
   template uses without declaring (pinning by use site) is placed at each
   non-import top-level declaration of the identifier it bound in that match;
   a match where it bound none, or two identifiers, yields no row.
   An anonymous `source_match` context matches a fixed contiguous statement
   window. Its row projects only the final statement's source unit; context source units
   add no claims and never collide. Free-identifier bindings are
   threaded through the whole window.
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

`run` records outcomes in two passes over the chunks, each in chunk-id order:
first the claims it makes itself (duplicate claims, in request order), then,
once every chunk has resolved, each chunk's resolution outcomes. That is the
order `--fail-fast` stops in
(<../SPEC.md> § Modes).

## Outcomes

The kinds and their severities are <../SPEC.md> § Outcomes; the record and
its constants live in `selectors/resolution/selector_outcome.rs`. An `ambiguous`
entity lists at most `MAX_LISTED_CANDIDATES` of its places.

Invalid causes travel from selector parsing, fact extraction, shape matching and
source-unit mapping as native typed errors. `Rejection` distinguishes semantic
invalidity from matcher invariant failures, which propagate operationally.
`SelectorOutcome::to_report` and the corresponding report/synthesis projections
are the explicit serialization boundary: they preserve typed context and project
foreign parser diagnostics to messages and optional byte ranges. Reading a saved
report never reconstructs native parser errors from text.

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

Each `ambiguous` entity whose places are all listed then gets, per listed
place, the best-ranked anchor that sets its statement apart
(`add_differentiators`): a `ShapeIndex` built over just the listed places'
statements reads off, by `ShapeIndex::distinguishing_feature`, a feature no
other of them has — a literal, object key, class member, member-path call,
declaration kind or arity; never a shape skeleton, which names no token, nor a
volatile literal. A place with none is retried against the statements just
before the other places, then just after. Places that share a statement never
get one. The index covers at most `MAX_LISTED_CANDIDATES` statements per side,
so the pass stays within the interactive budget; with `truncated`, an unlisted
place might share the anchor, so none is given.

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

`selectors/matching/source_match/chunk_resolver.rs` builds one per-chunk model and resolves many
selectors against it, so a chunk with thousands of selectors pays setup once.
`selector_match` is the homomorphism itself: hole-skipping, alpha-equivalence
bijections, and run-hole subsequence alignment, with
<../selectors/matching/selector_match_test.rs> pinning the exact semantics.

Two properties make it near-linear rather than quadratic in selector count:
needle-only validation is hoisted out of the candidate loop, and exact-mode
identifier spellings are indexed so an identifier-only needle prunes through
postings instead of scanning every top-level statement. Scaling on a synthetic
corpus of the same shape class measures an exponent of ≈1.30 (synthetic
10k/40k-statement corpus, 2026-06-21).

`STR_LITERAL_MATCHING_RE` predicates are compiled once per needle; compiling per
candidate was the hot path.

`chunk_facts` extraction is fail-closed: a construct it cannot project
faithfully is `Unsupported` rather than approximated.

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
measured 5.1× slower than `-c opt` on the same `match-selector` probe, and 35×
slower on a historical large-graph fixture — `fastbuild` numbers are not
comparable to anything.

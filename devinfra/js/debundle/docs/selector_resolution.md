# How selectors are resolved

[SPEC](../SPEC.md#matching) says what matches and what each outcome means. This page says how the outcomes are computed, and
which other designs were measured and rejected. Code: [`selector/`](../selector/) and
[`checker/Ownership/`](../checker/Ownership/).

## Steps

Each chunk is resolved alone.

1. **Entities.** A name selector, a `source_matches[]` entry with all its bindings, and a claimed statement are one entity
   each.
2. **Candidates.** The [matcher](../selector/Match.lean) lists every place where the template matches, with its unit
   and binding. Entities without a place, with too many, or with an invalid template are decided here. A binding
   [pinned by use site](selectors.md#pinning-by-use-site) is placed at the declaration that its name refers to.
3. **References.** [`settle`](../selector/Resolution.lean) repeats until nothing changes: if all places of an entity
   agree on one binding, the templates that name the entity keep only the places where the name has that binding.
4. **Decision.** One place left resolves the entity. Several leave it `ambiguous`.
5. **Collisions.** Two entities with templates that resolve to one unit are both `unsatisfiable`.
6. **Hints.** A failed entity gets its nearest unclaimed statements or the features that tell its places apart. Hints never
   resolve anything.

### Structural keys and hints

[Projection](../selector/Project.lean) gives each non-leaf a [shape](../selector/Shape.lean) and ordered children.
The shape carries the fields that must agree before alignment, including operators, optional steps and list names.
For example, `obj?.open()` and `obj.open?.()` differ in both their member and call shapes. The matcher compares shapes
directly. The [statement and split-declarator indexes](../checker/Ownership/Candidates.lean) use the same keys to
choose a short posting list; the matcher still checks every candidate on it.

Only projection defines child order. [Hints](../selector/Diagnostics.lean) check that the statement projects, then read
named fields on the [typed ESTree](../estree/Node.lean). A quoted key contributes a name, a computed key contributes
its expression's features, and a module request is not a string literal hint.

### Template references

A template with `AST_CONTAINS_BINDING(Entity)` is matched only once that entity has one binding, and then joins step 3
([`Deferred.lean`](../selector/Deferred.lean)). Matching it against every possible binding would leave nearly every
function as a candidate.

## Strict resolution

Only its own template, use sites and references may narrow an entity. A claim by another entity never does, so a selector
that is unique only because its other matches are taken stays `ambiguous`. Otherwise it would move silently when the other
entity is edited.

### Rejected: joint assignment

The resolver once solved each group of entities together with CP-SAT, so another entity's claim could decide one. On
2026-12-05, of 14,895 entities in four real specs, 4 depended on it, and each had a better selector.

### Rejected: tree matching as solver constraints

Matching templates with CP-SAT instead of the matcher was measured on a chunk of 6.81 MiB (2026-09-17, `-c opt`): 7.1 s for
one selector, against 11.1 s for all 6,179 with the matcher. A whole spec ran out of time at 120 s before it reached the
solver. A solver has no index over the shape of a tree, so the encoding builds one again.

### Rejected: binding free template names in the root frame

If a free name had to mean one identifier in the whole template, real templates would fail that rename a declaration and
also refer to it by its name in the chunk. Take the template `const wrap = () => use(q), readable = () => 1;` for the chunk
`const w = () => use(q), q = () => 1;`. Both `q` and `readable` need the chunk's `q`. On the largest spec, 16 bindings became
`no_match` (2026-09-24). The matcher binds a free name where it stands and reports one that got two meanings as unbound.

### Rejected: finding the smallest conflicting set

Searching for the smallest set of entities that contradict each other was too slow. Report the conflicting claims from the
original candidates instead.

## Interactive budget

Selector commands should take less than 10 s on the largest real spec with a warm input. More than 60 s is a priority bug.
Measure `-c opt` builds: `fastbuild` was 5 to 35 times slower. Show a gain on a large spec, not only on a small benchmark.

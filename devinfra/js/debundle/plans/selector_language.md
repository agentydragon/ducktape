# Plan: one template language, no joint solve

Scope: drop CP-SAT joint solving for a fixed point, and collapse the template
surface to one form and a minimal hole set. Every selector is a template, a
name pin (`selector.binding.name`, debt) or a reference: the relational member
selectors are gone (`cross_ref` #22057, `makes_decorate_call` #22120,
`reads_member` after it), replaced by `AST_CONTAINS_BINDING` (#22051), use-site
pins and references. § 3 is the language work beyond this plan.

Constraints: skeletons, never unit ordinals; nothing bakes output-module
contiguity in (<../lean/PLAN.md> § "Contiguous modules are not a requirement");
readable for spec authors.

## 1. Elimination measurement (2026-12-05)

Inputs: Ducktape `38f7b60bed`, gaffer-private `origin/main` `338689828`.
Specs: Excalidraw `excalidraw/spec` (chunks `main`, `editor`); Tana web
`tana/re/web/78d928dca7/spec` (main chunk); Claude web
`claude/web/re/2026-10-23-dd67f2f258/spec` (62 chunks); Claude CLI
`claude/cli/re/2.1.292/spec` (72 chunks, extracted locally with
`devinfra/js/bun_standalone_extract.py` from the pinned npm tarball, sha256
matches `MODULE.bazel`).

Method: `-c opt` `debundle_resolve_placement batch` (built with `bbr`), run
locally per spec with an uncommitted patch that solves each spec twice through
`selector_ownership::solve_selectors` (`Elimination::Allowed`, then
`Forbidden`) and dumps every `SelectorOutcome`, `Resolution.templates`, and
per-entity rows/open reference columns right after `settle_references`. Diff =
same entity, different place or resolved → unresolved. Wall time for all three
solves: Tana 16 s / 1.5 GB RSS, Claude CLI 12 s / 3.6 GB, Claude web 7 s, Excalidraw 1.5 s. P1
below lands the dump as a real flag.

### `resolved_by` per spec

| Spec       | Entities | `own_selector` | `own_references` | `elimination` | `referenced_by` | `--no-elimination` changes |
| ---------- | -------: | -------------: | ---------------: | ------------: | --------------: | -------------------------: |
| Excalidraw |      474 |            466 |                6 |             1 |               1 |              2 → ambiguous |
| Tana web   |    9,701 |          9,481 |              220 |             0 |               0 |              1 → ambiguous |
| Claude web |    1,587 |          1,572 |               15 |             0 |               0 |              1 → ambiguous |
| Claude CLI |    3,133 |          3,127 |                6 |             0 |               0 |                          0 |

No other placement moved: every other entity resolves to the same unit and
binding in both modes.

### Entities that need joint solving

| Spec       | Entity                                                                 | Default                                                       | Strict                              | Fix                                                                                                                                                                                                            | Effort    |
| ---------- | ---------------------------------------------------------------------- | ------------------------------------------------------------- | ----------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------- |
| Excalidraw | `editor/packages/excalidraw/element/typeChecks:isBindingElementType`   | `elimination` (claimers `canHaveArrowheads`, `toolIsArrow`)   | ambiguous (`p7`@175, `EM`/`MM`@199) | Byte-identical `(t) => t === "arrow"` copies. Claim it by use site in `isBindingElement`'s entry (`bindings: [{local: isBindingElementType, ...}]`, the template already calls it); drop the standalone entry. | 2 lines   |
| Excalidraw | `editor/packages/math/vector:vectorMagnitudeSq`                        | `referenced_by` `vectorMagnitude`                             | ambiguous                           | Same: use-site claim in `vectorMagnitude`'s entry (`Math.sqrt(vectorMagnitudeSq(v))`).                                                                                                                         | 2 lines   |
| Tana web   | `features/transcription/AudioCaptureErrorKind:isAudioCaptureErrorKind` | `own_selector` (a `cross_ref` made unique by `all_different`) | ambiguous                           | Retired with `cross_ref` (#22057): `AST_CONTAINS_BINDING(AudioCaptureErrorKind)` template (#22051) or use-site claim.                                                                                          | in flight |
| Claude web | `events/send:useSendSessionEvents` (`static/shared-m-4-CfAenJqw`)      | `own_selector` (`cross_ref` → `fitsKeepaliveBodyLimit`)       | ambiguous                           | Same as above.                                                                                                                                                                                                 | in flight |

Matches the 2026-12-04 baseline in <../TODO.md> § Strict selector resolution
for Excalidraw and Tana; Claude web/CLI were unmeasured before.

### Does a plain fixed point reproduce `own_references`?

Yes, on all four specs. After the `settle_references` fixpoint (already a
plain loop: an entity whose rows all bind one name filters its referencers),
the strict program held **no** reference column whose referencer was still
open: Tana 0 of 6,847 template entities; Excalidraw 2, Claude web 2, Claude CLI
1, each from a referencer already down to one row (that column only pins the
_referenced_ entity, the `referenced_by` direction strict demotes) or onto a
`cross_ref` anchor. So every strict `own_references` (247 total) was decided
before CP-SAT. 15 Tana decorator-trio groups (e.g.
`app/panel/state/PanelUIStateSupport:__decorate_nt`) still had 2–82 rows with no open
column: alignment multiplicity (`STMT_LIST` positions, wildcard bindings) over
one place, so a per-entity "distinct places" check decides them. Caveat: the
dump counted rows, not distinct places; the strict outcomes (no column, still
`resolved`) imply one place each.

Consequence: once relational selectors are gone and strict is the only mode,
CP-SAT has nothing left to decide. The resolver reduces to: match → narrow by
references/globals → `settle_references` fixpoint (with `AST_CONTAINS_BINDING`
deferral, already a loop) → per-entity unique place → post-hoc collision check
(`unsatisfiable` from `selector_conflict.rs`, bipartite matching, no CP-SAT).

### Work

- **P1** `debundle_resolve_placement --outcomes-out FILE`: every outcome
  (`resolved_by` included) and `templates` as JSON. The oracle for P2 and §2's
  migration. Replaces this measurement's uncommitted patch.
- **P2** Excalidraw: the two use-site claims above; check strict-clean on all
  four specs (`no_elimination = True` on `spec_placements` and a gaffer twin).
- **P3** Strict becomes the only mode: delete `Elimination::Allowed`,
  `resolved_by: elimination|referenced_by`, `--no-elimination`/`no_elimination`
  (Ducktape rule attrs; gaffer passes none). Gaffer impact only if a spec
  regresses — rerun P1 on gaffer `main` first.
- **P4** Delete the CP-SAT backend: `selector_ortools_cpsat_*`,
  `ortools_cpsat_ffi.rs`, `//devinfra/js/debundle/selectors/resolution:ortools_cp_solver`,
  `DUCKTAPE_DEBUNDLE_ORTOOLS_CPSAT_*`, `undecided`, the `@or-tools` module dep
  and its `pybind11_abseil` workaround in root `MODULE.bazel` (check other
  consumers first). Gate: P1 outcomes and canonical placements identical
  before/after on all four specs. Blocked on relational retirement (its atoms
  are the remaining solver users). Payoff: no OR-Tools (+ its Abseil) source
  build, a large part of the cold gaffer debundler build; no in-process `CHECK`
  aborts, solver stack or time-limit caveats.

## 2. One template language (for owner review)

### Census (same snapshot)

Template forms:

| Feature                                      | Excalidraw | Tana web | Claude web | Claude CLI |
| -------------------------------------------- | ---------: | -------: | ---------: | ---------: |
| module files                                 |         61 |    1,843 |        284 |        151 |
| `members[].selector.source_match`            |          0 |        0 |          0 |          0 |
| `members[].selector.binding` (name pin)      |          0 |      279 |          2 |          0 |
| relational members (retiring)                |          0 |       14 |         55 |          4 |
| `source_matches[]` entries                   |        369 |    6,285 |      1,296 |      1,894 |
| … `bindings[]` claims                        |        474 |    8,770 |      1,530 |      3,129 |
| … entries with >1 binding                    |         18 |      755 |        116 |        532 |
| … multi-statement windows                    |          4 |      232 |         24 |        326 |
| `anonymous_statements[].match` (exact names) |          0 |      583 |          0 |          0 |
| `anonymous_statements[].source_match`        |          0 |       55 |          0 |          0 |
| … with context window                        |          0 |        3 |          0 |          0 |

Holes (occurrences, labelled spellings included; multi-statement detection is
a depth-0 `;`/`}` count, approximate):

| Hole                                           | Excalidraw | Tana web | Claude web | Claude CLI |
| ---------------------------------------------- | ---------: | -------: | ---------: | ---------: |
| `ANYTHING`                                     |        511 |   16,574 |      2,239 |      3,239 |
| `EXPR`                                         |        245 |      503 |        493 |        343 |
| `STMT`                                         |          1 |       51 |          4 |          3 |
| `STMT_LIST`                                    |        159 |    3,316 |        673 |      1,175 |
| `DECLARATORS` (+`_BEFORE/_AFTER/_BETWEEN`)     |         28 |    3,074 |        355 |        760 |
| `ARGS`                                         |          0 |      467 |        118 |         54 |
| `ARRAY_ELEMENTS`                               |          0 |       15 |         21 |         28 |
| `CASE_REST`                                    |          3 |       52 |          9 |          7 |
| `SEQ_EXPRS`                                    |          4 |       77 |         11 |         28 |
| `STR_LITERAL_MATCHING_RE`                      |          0 |    1,811 |          2 |         53 |
| `AST_CONTAINS_STRING`                          |         28 |       30 |         13 |          1 |
| other labels (beyond `DECLARATORS_{BEFORE,…}`) |          4 |      407 |         17 |        520 |
| templates repeating one label                  |          0 |        0 |          0 |         19 |

Free identifiers of matched templates (resolver's own classification):

| Spec       | Templates with free ids | `reference` | `global` | `wildcard` | Templates with ≥1 reference | Minified-looking referenced names |
| ---------- | ----------------------: | ----------: | -------: | ---------: | --------------------------: | --------------------------------: |
| Excalidraw |                     158 |         109 |       95 |         26 |                          81 |                                 0 |
| Tana web   |                   3,803 |       1,055 |    1,370 |     10,358 |                         619 |    28 (`AZ`, `o1`, `F6e`, `$Gt`…) |
| Claude web |                     423 |         289 |      187 |        103 |                         231 |                                 0 |
| Claude CLI |                     591 |         108 |      416 |        406 |                          68 |                                 0 |

The 28 Tana names are minified export names of name-pinned entities: any
template that keeps such a spelling silently references that entity.

### (a) One form

`members[].selector.source_match` has zero uses: delete it. Members keep only
name pins (debt). Fold `anonymous_statements[]` into `source_matches[]`:

```yaml
source_matches:
  - match: |
      const sessions = new Map(ANYTHING);
      function closeSessions() { return sessions.clear(); }
    bindings: [{ local: sessions, name: selectedSessions }]
  - match: |
      const registry = new Registry();
      register(@Service);
    claim_statement: true # final statement is an anonymous claim
```

- `claim_statement: true` claims the window's final statement; explicit,
  combinable with use-site `bindings[]` (one entry today needs two). Final
  statement only; the window is selector context, never output adjacency.
- Anonymous identity stays an index: the k-th `claim_statement` entry in file
  order. The rewriter appends converted statements after existing entries in
  their old order, so ownership subsets (`anonymous_statements: [i]`; one
  non-empty list in Tana's `passing_ownership_subset.json`) and diagnostics keep
  their indices.
- Bare `match:` (exact identifiers, 583 Tana statements, all minified-name
  pins like `my([Z], qf.prototype, "top", 2);`) is name-pin debt in template
  shape. Keep it as `exact: true` on the entry, listed by `selector-debt`, until
  each is rewritten structurally; no separate form.

### (b) Holes

Position decides the **kind** of a hole (expression, statement, pattern,
property, class member, declarator, case clause, argument, array or sequence
element, parameter). Position does **not** decide **cardinality**: every list
admits both "one node" and "a run" and specs use both (`f(EXPR, "x")` vs
`f(ARGS, "x")`; `if (c) { STMT; }` vs `{ STMT_LIST; }`; `ANYTHING` is today one
param but a run of object properties). So two structural holes, cardinality
explicit, kind positional:

| Hole                          | Matches                                                                                             | Replaces                                                                                                                                                                                        |
| ----------------------------- | --------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ANYTHING`                    | exactly one node of the position's kind                                                             | `EXPR`, `STMT`, single-node `ANYTHING`                                                                                                                                                          |
| `ANYTHING_RUN`                | a run (possibly empty) of the enclosing list's elements                                             | `STMT_LIST`, `ARGS`, `ARRAY_ELEMENTS`, `CASE_REST` (bodyless `case ANYTHING_RUN:`), `SEQ_EXPRS`, `DECLARATORS*`, run-`ANYTHING` in object/destructure properties, class members and declarators |
| `STR_LITERAL_MATCHING_RE(re)` | one string literal whose value matches                                                              | unchanged                                                                                                                                                                                       |
| `AST_CONTAINS(x)`             | an expression whose subtree contains `x`: a string literal, `STR_LITERAL_MATCHING_RE(…)`, or `@Ref` | `AST_CONTAINS_STRING`, `AST_CONTAINS_BINDING` (#22051); statement position keeps #22051's run semantics                                                                                         |

Checks the unified run hole must keep:

- `ANYTHING_RUN` outside a list position stays `invalid` (today's
  `run-hole keyword outside a list position`), including `(ANYTHING_RUN)` (no
  sequence) and a top-level template statement. A top-level run would let
  context skip statements; that is non-adjacent context (§ 3), not this
  change.
- `{ ANYTHING_RUN }` is a block or an object by the parser's own statement vs
  expression rule, as today.
- A one-declarator declaration still matches that declarator inside a merged
  `var` list (minifiers merge); documented as the declaration-list rule, not a
  hole.
- Cases a single `ANYTHING` loses: none found. Today's declarator-name hole
  with a fixed initializer (`const ANYTHING = config.limit`) becomes an
  alpha-renamed name (`const unused = config.limit`).
- Kept as an `invalid` error: a hole in a binding-identifier or
  object-key slot (keys are anchors).

Spelling is a bikeshed (`ANYTHING`/`ANYTHING_RUN` vs `ONE`/`MANY`); `...X`
is out: spread arguments and elements are real JavaScript.

### (c) Labels: drop

They never unify, and making them unify would break 19 Claude CLI templates
that reuse `STMT_LIST_BEFORE`/`_AFTER` in different blocks. Repeated-subtree
equality has no demand (identifiers already correspond consistently in their
scope) and costs matcher state across run alignments. Readability moves to
JavaScript comments the parser drops: `/* formatter */ ANYTHING`. Labels also
dodge duplicate-binding parse errors (`const DECLARATORS_BEFORE = null, …,
DECLARATORS_AFTER = null`); a lexer-level pre-pass that gensyms each hole token
before parsing makes bare duplicates legal everywhere.

### (d) Explicit references: `@Name`

Implicit references are a footgun (§ Matcher pitfalls in <../docs/selectors.md>):
a kept minified spelling that equals an export name — 28 such names in Tana —
silently references it, and a rename of an export changes another module's
template. Proposal: `@Name` is the only reference; a free identifier is a
global (unshadowed JS global, as today) or alpha-renamed, never a reference.

- Lexer-level pre-pass on SWC tokens: `@` followed by an identifier token →
  internal identifier; strings, regexes, templates and comments untouched. No
  template uses decorator syntax (checked: every `@ident` hit is in a string,
  regex or `note:`), so `@Name` in a decorator slot is simply a reference.
- Resolution rule unchanged (own module first, else the one exporting module,
  else `invalid`). A qualified `@{module/path:Name}` can come later if needed.
- Works in every position a free identifier does (`new @Widget(ANYTHING)`,
  `class K extends @Base`), and inside `AST_CONTAINS(@Anchor)`.
- Readers see at a glance which tokens are anchors (tier 4) and which are
  shape.

### (e) Migration

Consumers: Ducktape (Excalidraw, e2e fixtures, lean integration proposals) and
gaffer-private (Tana web, Claude web, Claude CLI; pinned by
`DUCKTAPE_COMMIT`). Usage per feature: § Census.

1. **P1 oracle** (§1). Equivalence = canonical `resolve_placement` JSON and P1
   outcome JSON byte-identical before/after, every spec; plus Excalidraw
   `spec_output_test` and gaffer `regen_js` byte-identical.
2. **Expand (Ducktape PR):** parser accepts `ANYTHING_RUN`, `AST_CONTAINS`,
   `@Name`, `claim_statement`, `exact`, comment-labels, hole gensym pre-pass,
   alongside old spellings. Implicit references still on.
3. **Rewriter (same or next PR):** `debundle spec migrate-selectors`, AST-aware
   (the matcher's own hole classifier decides each hole's position and
   cardinality; the resolver's `templates` classification decides which free
   names become `@Name`). Token-level edits keep authored formatting. Old label
   text → `/* label */` comment.
4. **Migrate:** Ducktape PR rewriting Excalidraw + fixtures + lean proposals;
   one gaffer PR per spec family (Tana, Claude web, Claude CLI) after the pin
   bump to the expand commit. Each PR shows the oracle diff empty.
5. **Contract (Ducktape PR):** remove old spellings, `members[].source_match`,
   `anonymous_statements[]`, implicit references. Lands after gaffer's pin
   passes step 4; the alias period is exactly that window (STYLE.md §
   General, parallel change). Same PR rewrites <../docs/selectors.md>
   § Syntactic holes, § Naming other entities and <../SPEC.md> § Matching.
6. **Exact-mode burn-down** (583 Tana statements): separate, per-entity, the
   only step allowed to change placements, and only from `exact` to a
   structural template that resolves to the same unit.

Steps 2–5 preserve placements by construction: labels are cosmetic, the
rewriter emits the same matcher hole, and it converts exactly the resolver's
`reference` names; the oracle checks it. Only step 6 may move a placement.

## 3. Language work beyond this plan

A selector names a minified entity by something that survives re-minification.
Build a form only when it unlocks single-input synthesis, stabilization or
repair, and test it on generic synthetic fixtures. `@Name` means the entity
another spec member pins as `Name`.

- **Negation.** No selector can say "and lacks `dispose`" or "nothing
  references it". Positive-only matching leaves the discriminating evidence
  unusable for entities with no positive distinguishing feature.
- **Counting and uniqueness.** "The _only_ exported class extending
  `@BaseConfig`" is a count predicate over the graph. Today "exactly one" is
  per-selector existence over the chunk body, a different statement.
- **Transitive closure.** No reachability predicate, so "the registry plus its
  whole eager-use cone" is inexpressible.
- **Graph relations.** A template states what an entity contains or uses, not
  how others use it: "emits this literal **and** is imported by
  `@settingsModule`" has no form.
- **Nested targets.** Entities resolve to whole source units, not properties
  inside a declaration, so a getter inside an object one binding returns cannot
  be selected on its own (<../docs/selectors.md>).
- **Contextual sugar.** A template spans adjacent statements, and synthesis
  reads a stable immediate neighbor into a 2-statement window. Missing:
  `before` / `after` / `near` sugar for hand-authored windows, and
  non-adjacent or enclosing-call-site context.
- **Constrained holes.** A hole that appears only as a specific argument,
  callback body, property value or statement-list slot, without scanning
  unrelated subtrees; ambiguous matches stay hard errors.

Contract for each new form:

- **Faithful or unsupported**: it compiles to constraints provably faithful to
  its documented meaning, or reports `unsupported`. No silent fallback, no
  under-constrained lowering.
- **Real-spec conversion gate**: after converting a downstream name pin to the
  new form, generated output stays byte-identical and the selector resolves to
  the binding the pin did.
- **Abort bar**: if a form admits no general faithful encoding, stop and write
  the dead-end analysis. No special-case resolver.

Name pins workers still cannot convert: one target inside a mixed `let`/`const`
run, told apart by family evidence rather than position; and state slot /
setter / getter families.

## Open decisions

- Spelling of the run hole (§ b).
- `exact: true` vs keeping bare `match:` until the burn-down ends.
- Whether `claim_statement` may claim a non-final statement (no use today).

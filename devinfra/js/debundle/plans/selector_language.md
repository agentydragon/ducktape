# Selector templates for owner review

Decide whether to adopt two structural holes, remove label suffixes and
require explicit references. Choose spellings (`ANYTHING` / `ANYTHING_RUN`
or `ONE` / `MANY`). Decide separately whether `claim_statement` should
ever target a non-final statement.

[Current syntax](../docs/selectors.md#syntactic-holes) · [Matching contract](../SPEC.md#matching)

## Proposal

Infer the node kind from position. Specify cardinality explicitly.
In `f(ANYTHING, "x")` the first argument is required. In
`f(ANYTHING_RUN, "x")` any number may precede `"x"`, including zero.
Reserve `...` for JavaScript spread.

| Proposed form                 | Replace                                                                                                 | Match                                                                       |
| ----------------------------- | ------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| `ANYTHING`                    | `EXPR`, `STMT`, single-node `ANYTHING`                                                                  | One node                                                                    |
| `ANYTHING_RUN`                | `STMT_LIST`, `ARGS`, `ARRAY_ELEMENTS`, `CASE_REST`, `SEQ_EXPRS`, `DECLARATORS*`, run uses of `ANYTHING` | Contiguous list elements                                                    |
| `STR_LITERAL_MATCHING_RE(re)` | Keep                                                                                                    | One matching string literal                                                 |
| `AST_CONTAINS(x)`             | `AST_CONTAINS_STRING`, `AST_CONTAINS_BINDING`                                                           | Subtree containing a string literal, `STR_LITERAL_MATCHING_RE(…)` or `@Ref` |

### Preserve these distinctions

- Allow runs in statement lists (including top-level gaps), argument lists,
  arrays, sequences, property and destructuring lists, class bodies,
  declarator lists and bodyless `case ANYTHING_RUN:`. Reject scalar runs
  such as `(ANYTHING_RUN)`. Let the parser distinguish blocks from objects.
- Keep fixed statements adjacent by default. Allow empty gaps and intervening
  side effects. Preserve identifier correspondence across the gap and leave
  skipped statements unclaimed. For an [anonymous claim](../docs/selectors.md#anonymous-side-effect-statements),
  require a fixed final statement. Test leading gaps, rejection of a trailing gap,
  and [collisions](../cli/tests/selectors/selector_resolution_test.mjs).
  Check [ambiguous references](../selector/ResolutionTest.lean)
  and multiple alignments separately.
- Keep [binding containment](../docs/selectors.md#syntactic-holes) sensitive
  to shadowing and anchor resolution. As a statement in a block or case body
  it consumes a run. Elsewhere it consumes one statement.
- Allow a single declarator to match inside merged `var`. Preserve binding
  patterns and reject holes in identifier-only or key slots. Translate
  `const ANYTHING = config.limit` with a fresh alpha-renamed local.
- Replace suffixes with comments (`/* formatter */ ANYTHING`). Give each
  hole a unique internal identifier before parsing to avoid duplicate
  declarators. Repeated labels must still match independently.

### Explicit references

Treat `@Name` as a reference anywhere a free identifier can occur, including
`new @Widget(ANYTHING)`, `extends @Base` and `AST_CONTAINS(@Anchor)`.
Use the local export if present. Otherwise require one exporting module.
Defer qualified names until needed. Keep [use-site claims](../docs/selectors.md#pinning-by-use-site)
local. Other bare free names match unshadowed selector globals or alpha-rename.

Recognize `@` plus an identifier in template tokens before
[`NativeJS.parse`](../checker/Ownership/Candidates.lean).
Leave strings, regexes, template text and comments intact. Check decorator
conflicts on the actual inputs before reserving this syntax.

## Migration if approved

The December 2026 survey found two cases to test during conversion. Repeated labels can match
independent blocks, so turning them into equality constraints can lose matches. A short free name
can refer to an export pinned by spelling. Consult the resolver before deciding whether to add
`@`; spelling alone cannot tell a reference from a wildcard.

1. Inventory Ducktape CLI fixtures and integrations. Check Gaffer specs
   with the engine pinned by `DUCKTAPE_COMMIT`, including Tana web and
   desktop, Claude web and CLI, and MyQuest. Capture Lean outcomes and
   placements for each fixed source/spec pair.
2. Accept both spellings and keep implicit references during conversion.
   Exercise both through the [projection tests](../selector/ProjectTest.lean)
   and the CLI.
3. For this syntax change, use the matcher's position and cardinality
   classification and the resolver's [reference classification](../docs/selector_resolution.md#template-references).
   Rewrite only those tokens. Preserve formatting and label text.
4. Convert Ducktape fixtures and integrations. Bump Gaffer's pin to the
   compatible revision and submit one PR per spec family. Require unchanged
   outcomes and placements for each PR.
5. After both repos pass, remove aliases and implicit references together.
   Update [holes](../docs/selectors.md#syntactic-holes),
   [references](../docs/selectors.md#naming-other-entities)
   and the [spec](../SPEC.md#matching).

## Later work

Require a concrete synthesis, stabilization or repair need. Start with
family evidence for one target in a mixed `let`/`const` run or a state
slot with its setter and getter.

- Graph predicates for absence, counts, incoming uses and transitive eager uses.
- Nested targets such as a returned object's getter.
- `before`, `after`, `near` or enclosing call-site context beyond existing gaps.
- Holes constrained to one argument, callback body, property or statement slot.

Use structural evidence independent of ordinals and
[output contiguity](../cli/SPEC.md#contiguous-modules-are-not-a-requirement).
Test each form on generic fixtures. Require unique resolution, the same binding
as the downstream name pin and byte-identical output. Prove the constraints
faithful or report `unsupported`. If no general encoding works, record why and stop.

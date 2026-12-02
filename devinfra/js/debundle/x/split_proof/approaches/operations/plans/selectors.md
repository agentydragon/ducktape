# Forward-compatible operation logs: selector design

Status: proposal + measurement; nothing implemented. Plan items:
[PLAN.md](../PLAN.md) § Write and maintain operation logs at scale
("Forward-compatible selectors in operation logs", "Unit identity across
parsers").

Problem: a log names units concretely (`{source: "<chunk>-<hash>.js", target,
units: [ordinals], importOrder}`). Chunk names are content-hashed; ordinals
shift on every rebuild. A log written for one upstream build is dead on the
next.

Agreed frame: selectors stay **outside the trusted core**. An untrusted
resolver compiles `(selector log, snapshot) → concrete log`; the Lean checker
checks the concrete log as today. A resolver bug yields a refused or unwanted
move, never an unsound one.

## 1. The Rust selector language

Sources: [selectors.md](../../../../../docs/selectors.md),
[selector_resolution.md](../../../../../docs/selector_resolution.md),
[SPEC.md](../../../../../SPEC.md) § Matching, § Outcomes.

### Kinds

| Kind                                      | Pins                                                                                                                                                                                                                                                 |
| ----------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| name pin (`selector.binding`)             | top-level declaration of a minified name. Selector debt.                                                                                                                                                                                             |
| `source_match` template                   | AST equality up to alpha-renaming + typed holes (`ANYTHING`, `EXPR`, `STMT[_LIST]`, `ARGS`, `DECLARATORS*`, `SEQ_EXPRS`, `CASE_REST`, `ARRAY_ELEMENTS`) + `STR_LITERAL_MATCHING_RE`. Literals, operators, property names, keys, structure are exact. |
| `source_matches[]` group                  | one template over a contiguous statement range / declarator list, claiming several bindings (`bindings[]`), possibly by use site (free identifier).                                                                                                  |
| `anonymous_statements[]`                  | bare `match` (no alpha-renaming) or `source_match` with a preceding context window; claims the final statement.                                                                                                                                      |
| template reference                        | a free identifier spelled as another entity's export name binds to that entity's binding.                                                                                                                                                            |
| relational (`members[].selector`, one-of) | `cross_ref`, `reads_member`, `member_of_module`, `passed_to_call`, `makes_decorate_call`, `intrinsic_alias`; each `+ kind`.                                                                                                                          |

### Resolution guarantees

- Unit of selection: a post-split source unit (top-level statement; one per
  declarator). Same granularity as this CLI.
- Candidates per entity from the shape matcher; > 100 → `too_broad`.
- One joint CP-SAT program per chunk: `all_different` over every claim, plus
  relational atoms and reference columns. Outcomes: `resolved` by
  `own_selector` | `own_references` (ok); by `elimination` | `referenced_by`
  (warning: unique only because other claims took the alternatives);
  `no_match` (+ ≤ 3 `nearest_unclaimed` with divergence reasons), `ambiguous`
  (≤ 5 places + `differentiators`), `conflict`, `unsatisfiable` (+ Hall
  witness), `duplicate_claim`, `invalid`, `undecided` — all errors.
- `debundle spec resolve-placement` already exports the result as
  `{chunk_id, source_sha256, units: [{ordinal, owner, members}], import_order}`
  for an independent checker;
  [debundle_cases](../../../debundle_cases/README.md) feeds it to `lowersplit`
  and refuses on ordinal disagreement. It accepts only a canonical whole spec:
  any unknown/ambiguous claim fails the command.

### What the production spec uses

Census of the current spec for a private production app (1,843 module files,
one entry chunk):

| Construct                                   |                 Count |
| ------------------------------------------- | --------------------: |
| `source_matches[]` entries / bindings       |         6,219 / 8,591 |
| name pins (`selector.binding`)              |                   279 |
| relational selectors                        |                   193 |
| └ `intrinsic_alias`                         |                   113 |
| └ `makes_decorate_call`                     |                    66 |
| └ `cross_ref` / `reads_member`              |                10 / 4 |
| └ `passed_to_call` / `member_of_module`     |                 0 / 0 |
| anonymous statements: bare `match` / window |              583 / 55 |
| templates with ≥ 1 hole                     | 4,635 of 6,274 (74 %) |
| templates with a ≥ 4-char string literal    | 3,771 of 6,274 (60 %) |
| mean template length                        |             469 chars |

Holes: `ANYTHING` 16,506, `STMT_LIST` 3,297, `DECLARATORS*` 3,008,
`STR_LITERAL_MATCHING_RE` 1,811, `EXPR` 438, `ARGS` 401, `SEQ_EXPRS` 77,
`CASE_REST` 52, `ARRAY_ELEMENTS` 15, `STMT` 4.

Reading: the spec is dominated by holed AST photographs whose stable signal
is the kept literals and property names (selectors.md's own tiers 1–3). A
June port of the same spec to the next snapshot started from 8,994 name pins
(8,993 minified-looking); today's 279 is the result of months of
`debundle_stabilize` work.

### The passing spec: what selects units

The owner's target corpus is the "passing" subset of that spec: 1,686
modules on the entry chunk (971 whole, 715 partial). Constructs its retained
entities use:

| Construct                                                                                                                        | Count               | Chooses units? |
| -------------------------------------------------------------------------------------------------------------------------------- | ------------------- | -------------- |
| `source_matches[]` templates / kept bindings                                                                                     | 5,528 / 7,643       | yes            |
| └ with ≥ 1 hole                                                                                                                  | 4,047 (73 %)        |                |
| └ with a ≥ 4-char string literal                                                                                                 | 3,241 (59 %)        |                |
| └ `STR_LITERAL_MATCHING_RE`                                                                                                      | 520                 |                |
| └ multi-statement context window                                                                                                 | 218                 |                |
| └ several bindings or use-site claims                                                                                            | 603                 |                |
| name pins                                                                                                                        | 235                 | yes (debt)     |
| relational: `intrinsic_alias` / `makes_decorate_call` / `cross_ref` / `reads_member`                                             | 113 / 66 / 8 / 4    | yes            |
| anonymous statements: bare `match` / window                                                                                      | 13 / 1              | yes            |
| module paths (move targets)                                                                                                      | 1,686               | no: naming     |
| `import_order` priority                                                                                                          | 1,686               | no: placement  |
| readable binding names (renamed)                                                                                                 | 8,016 of 8,069      | no: renames    |
| annotations (premises), modules with any                                                                                         | 559                 | no: semantics  |
| └ `initializer_binding_effects` / `initializer_purity` / `effect` / `initializer_external_effects`                               | 502 / 466 / 51 / 43 |                |
| config: `unassigned_mode: inline_in_entry`, `chunk_analysis_options`, `chunk_export_purity`, `program_premises`, `host_behavior` | —                   | no             |

Holes (templates using each): `ANYTHING` 3,184, `STMT_LIST` 1,925,
`DECLARATORS*` 1,209, `STR_LITERAL_MATCHING_RE` 520, `ARGS` 195, `EXPR` 120,
`SEQ_EXPRS` 37, `CASE_REST` 37, `ARRAY_ELEMENTS` 8, `STMT` 4. Template median
218 chars, p90 835.

Unit choice is templates whose signal is literals and property names
(the `has` kind below), plus 191 relational selectors (`reads` / `read_by`
cover `cross_ref` and `reads_member`; `intrinsic_alias` and
`makes_decorate_call` are `reads` of a specific helper shape). Everything
else is naming, placement or Rust-engine premises.

### Essential vs. whole-placement artefact

| Essential (carry over)                                          | Artefact of whole placement (drop)                                                                                |
| --------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| exactly-one-match per selector, else loud failure               | joint `all_different` solve, CP-SAT, `elimination` / `referenced_by` (the docs already call these fragile)        |
| anchor ladder: self literal > property names > relation > shape | readable export names as anchors (`@Name`), `bindings[]` export claims, annotations                               |
| volatile literal refusal (content hashes)                       | `source_matches[]` binding groups / use-site claims: a move takes units, not bindings                             |
| relational anchoring for shapeless units                        | `DECLARATORS*` holes: the CLI already splits declarator lists into units                                          |
| `no_match` nearest candidates, `ambiguous` differentiators      | full template language (holes, alpha-renaming, context windows): anchors do the work, the photograph is fragility |

## 2. Stability measurement

### Setup

- App: a private production app. Two snapshots exist: **A** (April 2026,
  the inventory's input) and **B** (June 2026, recovered from a port branch's
  git history). Entry chunk: A 9,709 units, B 9,900 units, numbered by the
  CLI's own `parser.mjs` + `topLevelStatements`.
- Peel: the accepted forward peel of the inventory (12 blocks, 5,442 units,
  `KEEP_PINNED=meta`).
- Ground truth (A unit → B unit): patience diff over identifier-erased AST
  fingerprints, gaps paired by token-bag Jaccard ≥ 0.5. 9,668 of 9,709
  mapped: 9,498 identical shape, 170 changed in place, 41 deleted (no
  truth). Fingerprint rows below are partly circular with this truth.
- Ground truth comes from the code itself, so it can be wrong where code
  moved and changed at once; the Rust run below agrees with it on 8,196 of
  8,197 verifiable units.
- Each selector is made on A (must be unique on A alone, no elimination) and
  resolved on B: `unique ✓` = exactly the truth unit; `unique ✗` = one wrong
  unit; `unverif.` = unique but the A unit has no truth.
- Scripts and private data stay outside Ducktape.

### Candidate kinds

- **ordinal** — same ordinal.
- **name** — declared minified name.
- **literal** — rarest single string/template/regex literal of ≥ 4 chars,
  unique on A; content-hashed asset names excluded.
- **property** — ≤ 3 property names / object keys (rarest first) whose
  conjunction is unique on A.
- **content** — ≤ 3 features from literals ∪ property names.
- **fingerprint** — AST shape hash, identifiers erased, literals and property
  names kept.
- **relational** — `reads(A)` or `read_by(A)` + unit kind, where A is
  content-pinned; unique on A. Anchor failure propagates.
- **ladder** — content, else relational, else fingerprint.

### Per-unit results, all 9,709 entry units

| Kind        | No selector |  Unique ✓ | Unique ✗ | Ambiguous | Missing | Unverif. | ✓ of expressible |
| ----------- | ----------: | --------: | -------: | --------: | ------: | -------: | ---------------: |
| ordinal     |           0 |       131 |    9,537 |         0 |       0 |       41 |            1.3 % |
| name        |         640 |        30 |    8,642 |         0 |     362 |       35 |            0.3 % |
| literal     |       4,652 |     5,032 |        0 |         5 |      12 |        8 |           99.5 % |
| property    |       6,885 |     2,789 |        1 |        14 |      14 |        6 |           98.8 % |
| content     |       3,166 |     6,502 |        1 |        13 |      16 |       11 |           99.4 % |
| fingerprint |       1,039 |     8,464 |        0 |         4 |     187 |       15 |           97.6 % |
| relational  |       6,288 |     3,386 |        0 |        13 |      12 |       10 |           99.0 % |
| **ladder**  |     **609** | **9,011** |    **1** |    **21** |  **43** |   **24** |       **99.0 %** |

Peeled 5,442 units, ladder: 4,953 ✓ (91.0 %), 441 no selector, 17 missing,
16 ambiguous, 15 unverifiable, 0 wrong.

Ladder picks: content 6,543, relational 1,247, fingerprint 1,310, none 609.
No-selector units (median 37 chars): `ExpressionStatement` 185,
`var x = a.b` aliases 113, function declarations 99, `const x = <literal>`
59, `const x = f(…)` 38.

The 43 ladder misses: 30 changed code (fingerprint fallback misses by
design), 12 deleted, 1 other. A miss is a loud refusal, which is the desired
outcome for changed code.

**Changed units** (170, same position, new shape): content ✓ 122, missing
10, no selector 35, ambiguous 2, wrong 1; ladder ✓ 134; fingerprint ✓ 0; name
✓ 2. Content anchors survive edits; shape fingerprints do not.

**Names**: of 9,032 mapped declarations, 30 keep their minified name.

### Ranges between anchors, per peel block

Range = `[from, to]` where each end is the block's boundary unit when the
ladder pins it (inclusive), else the nearest pinned unit outside (exclusive);
blocks also carry explicit `include` / `exclude` unit sets.

| Block | A core | Ends    | B range | Truth recall | Extra in B (new code / moved in) |
| ----: | -----: | ------- | ------: | -----------: | -------------------------------- |
|     0 |     99 | start ✗ |       — |            — | —                                |
|     1 |    100 | ✓ ✓     |     109 |        100 % | 14 (13 / 1)                      |
|     2 |    100 | ✓ ✓     |     102 |        100 % | 2 (2 / 0)                        |
|     3 |     99 | ✓ ✓     |     104 |        100 % | 5 (5 / 0)                        |
|     4 |  4,339 | ✓ ✓     |   4,377 |        100 % | 57 (56 / 1)                      |
|     5 |    103 | ✓ ✓     |     110 |        100 % | 8 (8 / 0)                        |
|  6–11 |    599 | ✓ ✓     |     612 |        100 % | 13 (12 / 1)                      |

- Block 0's first unit changed literals; a `chunk_start` bound resolves it.
- 11 / 12 blocks resolve with 100 % recall; 99 extra units in B ranges, 96
  of them code that is new in B and sits inside the range — the right
  default, and the checker still checks them. 3 moved in from elsewhere.
- Explicit `include` (2) and `exclude` (3) units of blocks 1–11 all resolved
  via the ladder.
- Ranges need 24 endpoint anchors for 5,442 units; per-unit selectors need
  ~5,000.

### Rust spec against snapshot B

Current spec (made for A) resolved on B with the source-only
`debundle spec validate` (fastbuild binary, ~20 s, 0.7 GiB per run), then
`debundle_resolve_placement` with B's chunk names swapped into the config.

- A: 9,701 entities, all resolve; they own 9,701 of 9,709 units.
- B, first run: hard abort. A relational selector whose anchor is a stale
  name pin fails the whole resolve, not that entity
  (`selector anchor @… does not name a lowered member`). 7 relational
  members dropped over 4 reruns to get a report.
- B, keep-going report: 8,857 of 9,694 resolve.

| Construct                            | Fail on B                                    | Rate                |
| ------------------------------------ | -------------------------------------------- | ------------------- |
| anonymous bare `match` (no renaming) | 576 `no_match`                               | 576 / 583           |
| name pins                            | 119 `no_match`                               | 119 / 279           |
| `source_matches[]` templates         | 125 `no_match`, 14 `conflict`, 3 `ambiguous` | 142 / 6,219 (2.3 %) |

- `resolve-placement` then refused on duplicate claims, the first per run:
  105 over repeated reruns; 103 are a name pin that resolved "fine" on B to the
  binding a structural selector claims, i.e. a silent wrong match caught
  only by the global disjointness check. Remaining 56 name pins dropped.
- Survivors (8,214 structural + relational entities): of the 8,214 units
  they own on A, 8,196 are owned by the same entity at the truth unit on B,
  0 by another entity, 1 unowned, 17 have no truth (rewritten code; B's 18
  owned units without truth preimage are those).

Reading: structural Rust templates are as stable as content anchors
(97.7 % resolve, ~100 % right when they do); everything keyed on minified
spelling (bare `match`, name pins) fails, and name pins fail _silently_
unless something else claims the same unit.

### Conclusions

1. Minified names and ordinals are useless across builds (< 2 %).
2. Unique content anchors (literals ∪ property names, ≤ 3) pin 67 % of units
   and resolve uniquely and correctly on B for 99.4 % of the units they pin; they also survive edits.
3. Relational `reads` / `read_by` + kind covers 1,247 of the remaining 3,166
   units at 99 %.
4. A shape fingerprint covers what is left and is right while code is
   unchanged; it misses (loudly) on edits.
5. A range between two anchors carries a contiguous block with 100 % recall
   on this pair; the only cost is that inserted code joins the block.
6. The one silent wrong unique match in 9,709 is a 3-property anchor (no
   literal): property-only conjunctions are the weakest content kind.
7. The Rust spec agrees: holed templates (whose signal is the same literals
   and property names) survive; minified spellings do not, and a name pin
   is wrong silently. Uniqueness per selector is not enough; the resolver
   also needs a disjointness check across the log (the CLI already refuses
   a unit that is no longer in its move's source).

## 3. Passing spec as the CLI's front end (experiment)

Pipeline tried: spec YAML → `debundle_resolve_placement` (passing config +
ownership subset) → throwaway planner → concrete log → operations CLI
(devel `ed593b30c2`). Planner, bridge and logs stay in scratch.

### Spec state

- Rust pipeline: not passing. The last full replay of the passing spec was
  rejected at Apply, units 7668–7670 (private regression journal,
  2026-11-18).
- Selectors on A: all resolve. Placement: 8,082 of 9,709 entry units owned
  by 1,686 modules; 1,627 stay in the entry (`inline_in_entry`).
- On B: after pruning the failing selectors (§ 2), 7,303 units in 1,647
  modules; vs. ground truth 7,288 same owner, 0 other owner, 765 unowned.

### Unit identity

Clean: same 9,709 ordinals; all 8,069 member bindings land on a CLI unit
that declares them.

### What the placement asks for

The modules are not source-order blocks:

- 985 of 1,686 modules are contiguous in source; one spans 13 runs.
- 1,557 non-inert residue units stay in the entry between module code
  (520 entry runs). `inline_in_entry` runs them after every module; the
  first sits at unit 129, and only 17 modules lie wholly before it.
- 1,953 non-inert units would run ahead of an earlier non-inert unit; 861
  modules hold one.
- `import_order` (a DFS pre-order of a legacy accepted output) agrees with
  first-unit source order on 62 % of module pairs.

The Rust engine admits these exchanges on authored premises (the
annotations above). Lean must prove each one.

### CLI runs

Planners: `spec` (one move per module, `import_order`), `source` (one move
per module, first-unit order; refused unit dropped with or without its
dependents), `facade` (all owned units to `main.mjs`, then out by module),
`runs` (source-order runs of one owner, residue as blocks, so the first plan
crosses nothing; split modules need a merge the CLI lacks). Repair loop:
adopt the refusal's `importOrder`, drop the refused unit, rerun.

144 refusals over 199 runs (A, plus `spec` on B), 3.0 CPU-hours: median
24 s, max 371 s, at most one refusal per run (55 runs were `importOrder`
fixes). No log was accepted. The loops were stopped
with 1,138–3,665 moves still pending.

| Class                                                            | Refusals |
| ---------------------------------------------------------------- | -------: |
| (a) planner move order                                           |        2 |
| (b) spec-demanded exchange the checker refuses                   |      127 |
| └ residue crossed under `inline_in_entry`                        |       87 |
| └ module straddles the crossed unit                              |       14 |
| └ cascade: crosses a unit an earlier drop left in the entry      |       16 |
| └ `import_order` puts a later module first                       |       10 |
| (c) missing operation kind                                       |        0 |
| (d) model gap: exchange check vs. entry export cells, back edges |       15 |
| (e) selector / resolution                                        |        0 |

- (c) never surfaces as a refusal but is not realized: 8,016 renames, and
  merging split modules under `runs`.
- (e) is zero on A; on B the selector failures are removed before the CLI
  (§ 2).
- 1 refused unit carries a Rust premise; the classifier only sees
  annotations on the refused unit's own binding.

### Verdict

Not viable today as "spec placement → moves". The spec's unit choice and
identity transfer cleanly; its grouping and `inline_in_entry` order do not.
Realizing them needs one of:

1. Lean exchange proofs at the scale of ~2,000 crossings (today one
   refusal per 24–370 s run);
2. the Rust premises as checked-against-model inputs (a premise operation,
   with the soundness caveat that the result is then conditional);
3. a planner that keeps source order (forward blocks: the entry peel already
   moves 90.5 %) and a **merge** operation that groups non-contiguous parts
   into a spec module only where the exchange is proved.

Option 3 matches the CLI's design. Selector consequence: take the spec's
unit-choosing part (templates → `has`, relational → `reads` / `read_by`)
and its module names as targets; drop `import_order`, `inline_in_entry`
and premises. A bridge to the Rust format is not needed; a translator of
its templates' literal and property anchors into `has` is.

## 4. Contiguous spec (owner's direction)

Rollup emits each original module's surviving statements as one contiguous
run in dependency order. A spec of contiguous ranges therefore splits the
entry without reordering effects. It replaces the Rust grouping (§ 3).

### Format

An ordered partition of the chunk: a start bound, then one end bound per
range. Range k ends where range k+1 starts, so each cut needs one anchor.

```text
{ "start": { "at": <sel> } | "chunk_start",
  "ranges": [ { "name": "app/config/env", "end": { "after": <sel> } | { "before": <sel> } | "chunk_end" }, … ] }
```

- `<sel>`: the unit selectors of § 5 (`has`, `reads` / `read_by` + `kind`,
  `shape`).
- `after X`: the range ends with unit X. `before Y`: it ends just before Y.
  A cut whose two neighbours are both unpinnable is dropped (the ranges
  merge).
- Names: the Rust module owning the majority of the range's units, else
  `range/rNNNN`. A name reused later gets `.partN`.
- No `include` / `exclude`: none was needed.
- Compile: ranges in order become source-order moves
  (`{source: entry, target: <name>.mjs, units: [a..b]}`, `importOrder`
  computed). Units outside every range (import declarations, export lists)
  stay in the entry.

### Boundary reconstruction (no source maps)

Signals, per gap between adjacent units, scored against the edges of the
Rust spec's contiguous modules (1,675 positive and 1,861 negative labelled
gaps; base rate 0.47):

| Signal                                                                   | Result         |
| ------------------------------------------------------------------------ | -------------- |
| forward-free (no earlier unit references a later one)                    | P 0.45, R 0.45 |
| short-range crossing ratio (refs spanning ≤ 15 units that cross the gap) | AUC 0.65       |
| local minimum of the crossing ratio ∧ forward-free (chosen)              | P 0.80, R 0.21 |

- The chosen rule keeps 837 of the 883 contiguous Rust modules unsplit
  (95 %); 88 equal a range exactly. Recall is low because the Rust
  taxonomy is finer than the original modules (most of its contiguous
  modules are 1 unit).
- 4,393 of 9,708 gaps fall between declarators of one declaration (the
  minifier merges adjacent declarations across modules); 436 Rust edges sit
  there. A merged declaration says nothing about module boundaries.
- Minified identifiers leave no Rollup deconflicting suffixes (`$1`); the
  app chunk holds no recognizable library runs (vendor is its own chunk).
- Entry up to unit 8,785 (the template-provider bug stops peels at 8,786):
  911 ranges, median 3 units, p90 9. One range spans 426–4739 (4,314
  units): no gap in it is forward-free, as in the forward peel's block 4.
- Bounds: `after` + `has` 665, `after` + `reads` 112, `after` + `shape` 83,
  `after` + `read_by` 30, `before` 21; 4 cuts dropped. 611 of the 911
  ranges take a Rust name.

### Stability on snapshot B

890 of 911 ranges resolve (one failing bound loses the two ranges it
separates: 16 missing, 4 ambiguous, 1 inverted). 888 hold exactly the
truth image of their A units plus code new in B; unit recall 100 %; 208
new units joined ranges, 5 moved in from elsewhere.

### CLI

Devel `ed593b30c2`, entry, ranges up to unit 8,785 as source-order moves
(910 moves), first refusal truncates the log (one run ≈ 650–690 s).

| Log                                     | Result                                                                                               |
| --------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| 910 range moves                         | op 114 (the 4,314-unit range) refused: `cannot exchange units 168 and 169; unit 169 may throw ahead` |
| first 113 ranges                        | **accepted: 425 units (4.4 %), 669 s**                                                               |
| same, ranges holding 168 and 169 merged | op 113 refused the same way one boundary earlier (`164 and 165`)                                     |
| forward-peel comparison                 | 38 blocks of ≥ 100 units, functions pulled forward: 8,785 units (90.5 %)                             |

- The refused move adds a module that imports many already-moved small
  ranges. The checker then sees two adjacent earlier ranges exchanged,
  though neither moves. Merging them shifts the refusal to the next
  boundary down. Class (d), unexplained; not yet minimized. The forward
  peel never hits it because units 0–400 sit in 4 blocks.
- Variants: without contiguity in the forward-reference sense (cuts that
  only ignore function references) the first refusal is a back edge to
  the entry (d); with a facade (`main.mjs` first) the first peel out of
  it is refused at units 0/1 (d).
- (a), (b), (c), (e): none surfaced; a run shows only its first refusal.

Next: minimize the 168/169 refusal (a Ducktape repro: two adjacent moved
modules, then a third importing both); meanwhile coarsen ranges below 100
units into blocks, as the peel does, and compare.

## 5. Proposal

### Vocabulary (minimal)

Unit selector, one of:

```text
{ "has": ["\"cssvar-name\"", ".startSpan", "#private"], "kind": "FunctionDeclaration" }
{ "shape": "sha1:16-hex", "kind": "const:CallExpression" }
{ "reads": <unit selector>, "kind": "ClassDeclaration" }
{ "read_by": <unit selector>, "kind": "FunctionDeclaration" }
```

- `has`: conjunction of features. `"…"` a string/template/regex literal
  (exact; or `/re/` prefix match for volatile tails, the
  `STR_LITERAL_MATCHING_RE` analogue), `.name` a property name / object key,
  `#name` a private member. Content-hashed asset names refused at authoring.
- `shape`: identifier-erased fingerprint. Fallback for units without
  content; documented as breaking on any edit.
- `reads` / `read_by`: module-scope reference relation of the CLI's own
  scope metadata (the same graph `peel_ops.mjs` uses).
- `kind`: optional filter on statement kind (`FunctionDeclaration`,
  `ClassDeclaration`, `ExpressionStatement`, `<let|const|var>:<init type>`).
- No holes, alpha-renaming, templates, `elimination`. Each selector must
  match exactly one unit of the source chunk **on its own**.

Unit set, one of:

```text
{ "range": { "from": <bound>, "to": <bound> }, "include": [<sel>...], "exclude": [<sel>...] }
{ "units": [<sel>...] }
```

`<bound>` = `{ "at": <sel> }` (inclusive) | `{ "after": <sel> }` /
`{ "before": <sel> }` (exclusive) | `"chunk_start"` | `"chunk_end"`. A range
covers original-source ordinals; units already moved are skipped only when
named in `exclude` (otherwise the move refuses as today).

Module reference: a target name (author-chosen, stable), `"entry"` (the CLI's
entry argument), or `{ "chunk": "<vite name prefix>" }`: the one chunk whose
file name minus `-<8-char hash>.js` equals it (`vendor`). A prefix shared by
several chunks (`index` names 8 chunks of A, the entry among them;
`browser` 2) is refused; add `{ "chunk": "index", "has": [...] }` to pick by
content. 42 of A's 76 distinct prefixes recur in B; the rest carry a second,
upstream-generated hash.

### Log format

```json
{
  "selectorLog": 1,
  "moves": [
    {
      "source": "entry",
      "target": "peel/b004.mjs",
      "select": {
        "range": {
          "from": { "at": { "has": [".someProp", "\"some literal\""] } },
          "to": { "after": { "reads": { "has": ["\"x\""] }, "kind": "FunctionDeclaration" } }
        },
        "exclude": [{ "has": ["\"kept unit literal\""] }]
      },
      "importOrder": [{ "chunk": "vendor" }, "peel/b000.mjs", "peel/b003.mjs"]
    }
  ]
}
```

`importOrder` entries are module references. Open: the CLI already computes
the required list and refuses a mismatch; a snapshot that adds a dependency
breaks a pinned list. Proposal: also accept `"importOrder": "checked"` —
the resolver leaves it to the CLI, which uses its computed order and reports
it in the verdict.

Compiled concrete log (today's format plus one field):

```text
[{ "source": "index-<hash>.js", "target": "peel/b004.mjs", "units": [...],
   "importOrder": [...], "sourceSha256": "<hex>" }]
```

### Resolver

New untrusted front end `approaches/operations/selectors/` (Node):

1. Parse each source chunk with the CLI's own `parser.mjs` +
   `scope_metadata.mjs` → units, features, reference graph. Unit identity
   is the CLI's by construction, which closes "Unit identity across
   parsers" for this path.
2. Resolve every selector independently; keep going; collect failures.
3. Emit the concrete log + a trace (`selector → ordinal(s)`).
4. `pin` subcommand: concrete log + snapshot → selector log (ladder per
   unit; contiguous runs → ranges with ladder-pinned bounds). The peel
   scripts keep emitting concrete logs; `pin` makes them portable.

**Bridge vs. reimplement: reimplement.** Evidence:

- Rust matcher + resolution is ~24.6k lines (`selectors/matching` 10.3k,
  `selectors/resolution` 14.3k) over swc ASTs; its uniqueness is defined
  through the joint CP-SAT program. Separating the matcher means porting it
  off swc or round-tripping our ESTree through text, and its resolve API
  takes spec entities, not unit sets.
- `resolve-placement` is a working bridge but answers a different question
  (who owns every unit under a whole spec), fails on any unresolved claim,
  and has no range or set construct.
- The measured vocabulary above (content conjunctions, reads / read_by,
  shape hash, ranges) reaches 99 % correct-when-unique with a few hundred
  lines of JS over data the CLI front end already computes.
- Reusing the spec's placement as moves fails on ordering (§ 3). Reuse its
  unit choice instead: translate each template's kept literals and
  property names into `has`, and relational selectors into `reads` /
  `read_by`; resolve with this resolver.

### Error UX

Per failing selector, with its JSON path (`moves[3].select.range.from.at`):

- `missing`: up to 3 nearest units by feature overlap, each with which
  features matched and which did not, and their ordinals / one-line preview.
- `ambiguous`: up to 5 candidates, each with one differentiating feature the
  others lack (the Rust `differentiators` rule), so the fix is one edit.
- range errors: `from` after `to`; range overlaps an earlier move's units
  that are not in `exclude`; range grew by > N % vs. the trace of the last
  compile (warning: much new code joined the block).
- Keep-going: all failures of all moves in one report; exit nonzero.

### Drift check

Concrete logs are snapshot-bound. Each move carries `sourceSha256` of its
source chunk bytes; the CLI passes it to the existing
`module_io.mjs --parse-sha256` check (already used for resolved placements),
and refuses on mismatch: "log compiled for another build; recompile from the
selector log". Not a soundness check — it guards intent. Whole-file hashes
beat per-unit fingerprints here: concrete logs are never hand-edited across
builds, and one hash per source is cheaper and leaves nothing to drift.

### Size and PR plan

| PR  | Content                                                                                          | Size        |
| --- | ------------------------------------------------------------------------------------------------ | ----------- |
| 1   | `sourceSha256` on concrete moves → `--parse-sha256`; fixture test of a refusal                   | ~60 lines   |
| 2   | resolver: features, `has` / `shape` / `kind`, `units` sets, module refs, concrete emit; fixtures | ~500 lines  |
| 3   | `reads` / `read_by`, ranges, `include` / `exclude`; error UX (nearest, differentiators)          | ~400 lines  |
| 4   | `pin` (concrete → selector log); round-trip test on fixtures; README section                     | ~300 lines  |
| 5   | `importOrder: "checked"` in the CLI (Lean `Main` + verdict field)                                | ~80 lines   |
| 6   | spec translator: templates → `has`, relational → `reads` / `read_by`; module paths → targets     | ~250 lines  |
| —   | downstream: pin the 12-block peel on A, compile on B, run the CLI (private repo)                 | measurement |

PRs 1, 2, 5 and 6 are independent; 3 and 4 stack on 2. Out of scope: Rust
template bridge (only on demand), rename / merge operations (PLAN "More
operation kinds"; their names will need the same module references).

# One move per chunk

[Production app trials and timings](README.md) · [Entry blocks](entry.md)

84 chunks, 46,977 top-level units (`topLevelStatements` ordinals).
The entry (9,709 units, ~7 MB) statically imported the vendor chunk
(20,033 units, ~10 MB). The inventory listed 52 `import()` targets,
17 static dependencies of lazy chunks and three classic-script workers.
62 lazy chunks reached the vendor statically, including 19 reaching the
entry. No namespace imports or re-exports in the lazy chunks.

## Real inputs

Move the first executable unit into a new worker with the chunk's actual
static dependencies. A refusal anywhere in that graph could block the move.
The original runs used these labels.

| Run     | Ducktape                                      | Includes                                                                   |
| ------- | --------------------------------------------- | -------------------------------------------------------------------------- |
| current | `eb16667a34` (#21112 tip; devel `1810c1f664`) | #21105 retained declarations, #21108 `new.target`, #21112 tagged templates |
| before  | `cdf8302bfa` (devel)                          | —                                                                          |

| Category                                                                             | Shape                                                                                              |                       before |                                                            current |
| ------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------- | ---------------------------: | -----------------------------------------------------------------: |
| `super.x` in an opaque unit (`opaque unit requires source-module or method context`) | expression-statement wrapper holding a derived class; IIFE wrapper; class pinned for an `import()` |                        4 own | 65 via vendor, 1 via entry, 5 own (entry, 1 lazy chunk, 3 workers) |
| `new.target` (`closure unit requires…`)                                              | `Error` subclass constructor                                                                       |                62 via vendor |                                                     fixed (#21108) |
| subclass with `import()` in a method (`closure unit requires…`)                      | vendor as source: `super()` plus `import()`                                                        |                            — |                                                         1 (vendor) |
| computed class key                                                                   | well-known symbol method or getter                                                                 |           5 own, 1 via entry |                                                              fixed |
| source-module gate (`expected a supported declaration…`)                             | `let x = a.length`                                                                                 |                            1 |                                                     fixed (#21105) |
| `expected a static object pattern property`                                          | derived constructor with defaulted destructured parameters                                         | hidden behind a computed key |                                                                  1 |
| direct `eval`                                                                        | bundled library wrapper                                                                            |                            1 |                                                                  1 |
| `plan failed the placement, linkage or scope checks` (no unit named)                 | import-free polyfill-like chunk, any unit                                                          |                            1 |                                                                  1 |

All nine successes at `eb16667a34` were import-free. #21105 enabled the
extra wasm loader. The three workers and one other import-free chunk
still refused.

## Later build

`ba1432d497` included #21114, #21117, #21118 and #21120 (declarations and
retained statements), #21119 (dynamic imports), #21121 and #21135–#21161
(no-throw reasoning), #21122 (expressions), #21128 (before `super()`),
#21152 and #21158 (private members). The first two columns retain the
labels from this particular comparison.

|                                             |     `cdf8302bfa` |  `1810c1f664` | `ba1432d497` |
| ------------------------------------------- | ---------------: | ------------: | -----------: |
| chunks accepting a trivial move, real input |             8/84 |          9/84 |        79/84 |
| entry graph accepts a trivial move          | after ~400 stubs | after 2 stubs |   unreported |
| entry peel, units moved                     |                0 |             0 |   unreported |

All five remaining refusals arose in the chunk under test.

| Refusal                                                                               |                                     Chunks |
| ------------------------------------------------------------------------------------- | -----------------------------------------: |
| `opaque unit requires source-module or method context` (`super.x` in an IIFE wrapper) | 3 (1 lazy chunk, 2 classic-script workers) |
| direct `eval`                                                                         |                                          1 |
| `plan failed the placement, linkage or scope checks` (no unit named)                  |                                          1 |

## Modified entry graph

On a copy, replace refused units with inert placeholders retaining ordinals
and declared names. Use `null`, an empty body, an empty class, `void 0` or
`(0)` for a tagged template. After the first substitution the result only
describes the modified program. Build labels as in [real inputs](#real-inputs).

|                                                                                     |                                                        before | current |
| ----------------------------------------------------------------------------------- | ------------------------------------------------------------: | ------: |
| chunks accepting a trivial move, real input                                         |                                                          8/84 |    9/84 |
| entry-graph stubs before the entry accepts a trivial move                           | 12 lowering units + 51 tagged-template sites + 386 gate units | 2 units |
| refused ES-module chunks accepting with the entry graph's lowering refusals stubbed |                                                         47/71 |   66/71 |
| stubs in that counterfactual entry graph                                            |                           12 units + 51 tagged-template sites | 2 units |

- At `cdf8302bfa`, the entry trial took 60 refusals and three bulk rounds,
  affecting roughly 4% of the entry. Nine earlier subclass refusals were gone.
  With only lowering and template stubs, 24 of 71 ES-module retries still
  refused — 12 at the source gate, nine on computed keys and one each for
  `eval`, IIFE `super.x` and an unnamed placement failure.
- At `eb16667a34`, two substitutions sufficed. A 9 KB entry subclass with
  `super.x` had a method using `import()`. A vendor expression wrapped
  another derived class using `super.x`. Five retries still refused — the
  last three cases above, a vendor subclass containing `import()` and a lazy
  chunk with defaulted object-pattern constructor parameters.

### Stubs at `cdf8302bfa`

| Refusal                                                                                          |                                                   Units |
| ------------------------------------------------------------------------------------------------ | ------------------------------------------------------: |
| computed class key, well-known symbol (3 entry, 5 vendor; one also has an identifier-valued key) |                                                       8 |
| `new.target` in `Error` subclass constructors (vendor)                                           |                                                       2 |
| `super.x` in an opaque unit (as now)                                                             |                                                       2 |
| tagged templates, whole-module refusal                                                           | entry: 37 sites in 13 units; vendor: 14 sites in 1 unit |
| source-module gate                                                                               |                            386: 44 one by one, 342 bulk |

### Static census

The predictor matched the ordered gate refusals on the checked entry prefix.

| Shape                                                                                                                                                                                                                                 |                                                Units | Chunks | Status at `eb16667a34`                       |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------: | -----: | -------------------------------------------- |
| declarations the gate cannot move: `new` 398, non-allocation-only object/array 186, `function` expression 109, async arrow 91, destructuring 52, `let` non-primitive ~61, template with expressions 24, conditional/logical/binary 80 |                                               ~1,010 |     19 | retained, cannot move (`unsupported unit N`) |
| sync const arrows whose body lowers opaquely                                                                                                                                                                                          |                   ~4% of 1,255 (28/659 in the entry) |      — | retained, cannot move                        |
| class with computed key                                                                                                                                                                                                               | 28 well-known symbol (10 chunks), 7 other (4 chunks) |  10–14 | decode, retained; cannot move                |
| class static block                                                                                                                                                                                                                    |                                                   41 |      8 | not reached by a trivial move                |
| tagged template                                                                                                                                                                                                                       |                                 51 sites in 14 units |      2 | linked (#21112)                              |
| `super.x` inside an opaque unit                                                                                                                                                                                                       |                   6, plus 1 that also has `import()` |      6 | refused                                      |
| `new.target`                                                                                                                                                                                                                          |                                                    3 |      2 | fixed (#21108)                               |
| units containing `import()`                                                                                                                                                                                                           |                                                   73 |      3 | pinned; no refusal of their own              |
| direct `eval`                                                                                                                                                                                                                         |                                                    1 |      1 | refused, by design                           |

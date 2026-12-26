# Selector templates, 2026-12-05

Inputs by module tree
([language proposal](../plans/selector_language.md)).

- [Ducktape `38f7b60bed`](https://github.com/agentydragon/ducktape/tree/38f7b60bed5dbbddab4f10e828e30763faecb4ab/devinfra/js/debundle/excalidraw/spec/modules)
  for Excalidraw, since [retired](https://github.com/agentydragon/ducktape/pull/27720).
- Gaffer `338689828a26059ab1a1a2b5030d23c2bb4e7b60`, `spec/modules/` under
  `tana/re/web/78d928dca7/`, `claude/web/re/2026-10-23-dd67f2f258/`
  and `claude/cli/re/2.1.292/`.

## Claims

The window count estimates multi-statement templates from top-level `;` and `}`.

| Feature                                 | Excalidraw | Tana web | Claude web | Claude CLI |
| --------------------------------------- | ---------: | -------: | ---------: | ---------: |
| module files                            |         61 |    1,843 |        284 |        151 |
| `members[].selector.source_match`       |          0 |        0 |          0 |          0 |
| `members[].selector.binding` (name pin) |          0 |      279 |          2 |          0 |
| relational members (retiring)           |          0 |       14 |         55 |          4 |
| `source_matches[]` entries              |        369 |    6,285 |      1,296 |      1,894 |
| … `bindings[]` claims                   |        474 |    8,770 |      1,530 |      3,129 |
| … entries with >1 binding               |         18 |      755 |        116 |        532 |
| … multi-statement windows               |          4 |      232 |         24 |        326 |
| `claim_statement` entries, template     |          0 |       55 |          0 |          0 |
| … with context window                   |          0 |        3 |          0 |          0 |

## Hole occurrences including labels

Repeated labels in 19 Claude CLI templates covered independent blocks.
Interpreting them as equality constraints could change matches.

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

## Free identifiers in matched templates

Resolver classifications. The 28 short names in Tana were exports of
name-pinned entities. Keeping such a spelling could silently introduce a
reference. The scan found `@ident` only in strings, regexes and notes.

| Spec       | Templates with free ids | `reference` | `global` | `wildcard` | Templates with ≥1 reference | Minified-looking referenced names |
| ---------- | ----------------------: | ----------: | -------: | ---------: | --------------------------: | --------------------------------: |
| Excalidraw |                     158 |         109 |       95 |         26 |                          81 |                                 0 |
| Tana web   |                   3,803 |       1,055 |    1,370 |     10,358 |                         619 |                                28 |
| Claude web |                     423 |         289 |      187 |        103 |                         231 |                                 0 |
| Claude CLI |                     591 |         108 |      416 |        406 |                          68 |                                 0 |

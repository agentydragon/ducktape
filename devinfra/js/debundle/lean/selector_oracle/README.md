# Selector resolver oracle

The Lean selector resolver migration needs two independent Rust exports from the
same active source/spec pair: canonical source-unit placement and all selector
outcomes (`resolved_by` included). Keep those files in each repository's Bazel
output tree; do not check in captured bundle or outcome JSON. Run
`//devinfra/js/debundle/lean/selector_oracle:compare_test` for the comparison
contract, then invoke the comparator with the four output paths:

```bash
bb run //devinfra/js/debundle/lean/selector_oracle:compare -- \
  --rust-placement /path/to/rust-placement.json \
  --rust-outcomes /path/to/rust-outcomes.json \
  --lean-placement /path/to/lean-placement.json \
  --lean-outcomes /path/to/lean-outcomes.json
```

The comparator refuses a comparison unless every chunk's `source_sha256` agrees.
It compares placement and outcomes as JSON values, including array order, and reports
only the first differing JSON path, so a mismatch does not print private selector text.
Byte-identical artifacts are reported separately; formatting and object key order do
not change the comparison verdict.

## Active corpora

| Repository     | Active spec/source pair                                                                                        | Resolver capture                                                                                                                          |
| -------------- | -------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| Ducktape       | `devinfra/js/debundle/excalidraw/spec` + generated `:source`                                                   | `//devinfra/js/debundle/excalidraw:spec_placements_oracle` downloads canonical `spec_placements.json` and `spec_placements.outcomes.json` |
| gaffer-private | Tana Web `tana/re/web/78d928dca7/spec` + `//tana/upstream/web:78d928dca7_analysis_inputs`                      | A narrow operations pilot exists at `//tana/re/web/78d928dca7/operations:placement`; it is not a full-spec capture                        |
| gaffer-private | Claude Web `claude/web/re/2026-10-23-dd67f2f258/spec` + `//claude/web/upstream:2026_10_23_dd67f2f258_snapshot` | Active `:debundle_analysis` / `:debundle` targets declare the source and spec; no full-spec placement/outcome target is configured yet    |
| gaffer-private | Claude CLI `claude/cli/re/2.1.292/spec` + generated `:extracted_data`                                          | Active `:debundle_analysis` / `:debundle` targets declare the source and spec; no full-spec placement/outcome target is configured yet    |

The Gaffer captures are available as local tracked snapshots or declared Bazel
inputs/build outputs. The selector feature census and pinned corpus revisions
are recorded in [`plans/selector_language.md`](../../plans/selector_language.md#census-ducktape-38f7b60bed-gaffer-private-338689828-2026-12-05).
Refresh that census against the active Gaffer revision before using its counts
as a migration acceptance report. No Gaffer source or captured output is copied
into Ducktape by this harness.

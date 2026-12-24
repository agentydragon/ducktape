# Debundle a feature

Start with a question you can answer from the recovered code. For example,
**how does a record edit become an exported field?** A useful result identifies
the stored representation, the write path and the serializer, with a caller or
example that connects them. A tree of unrelated helpers can leave that question
open even when it covers more bytes.

## Revisit module boundaries as you learn

Starting with an easy helper can reveal the vocabulary and callers of a
feature. Extract it on its own if that helps you get oriented. Record the
caller you plan to investigate next.

Write down the public operation a caller needs, which state it owns,
and the helpers that only make sense inside that operation. For example,
a delimited text reader might expose `readRecord` and keep `readQuotedField`
and the escape table beside it. A byte decoder shared with an image
loader has a separate reason to exist. Follow callers before promoting
either helper to a public API.

Use nearby declarations as leads. Look for shared state, repeated access
to a distinctive data shape, initialization and decorators. Check distant
uses too. Bundlers can group code by dependency, hoist helpers or split
features across chunks. A minifier can inline a value across an old file
boundary. Neither adjacency nor a gap decides ownership by itself.

Give each author a likely module or a helper and its callers. Have them return the
intended grouping, the subset that moved and any blocking dependency.
Treat a file containing one easy helper as provisional when the rest is
blocked. Before marking a feature complete, revisit the files created
during discovery. Read the integrated output without the selector spec:

- Can you follow the public operation without chasing private details
  through several single-function imports?
- Do names explain inputs, results and state, including locals where
  supported? Mark uncertain roles instead of guessing.
- Which files would usually change together? Try grouping those owners
  and rerun equivalence. Keep genuinely shared utilities separate.

Track the size distribution and inspect both extremes. Neither a target
line count nor the number of files measures reconstruction quality.

## Pick the boundary

1. Pin the entry, dependencies, checker revision and starting spec. Note the
   behavior you expect to observe in the original runtime.
2. Find an observable anchor such as an exported key. Follow its value back
   through a reader to the writer. Record the responsibilities, their callers,
   and which edges still need evidence. Start in the middle of the bundle if
   that is where the answer lives.
3. Group related declarations into [source-like modules](module_shape.md).
   Keep unrelated code in the entry. Include required imports and preserve
   evaluation order. Draw a line between the smallest useful layout and
   optional extensions, such as an alternate export format.

## Write for the next build

Use [structural selectors](selectors.md) and readable local names from the
start. Identifiers in a template, including anonymous statement claims, match
by alpha correspondence. Keep stable literals, operators, property names and
class member names as anchors; use holes for incidental statements and
expressions. `STMT_LIST;` in a block matches zero or more statements. Use
`STMT;` for a single-statement body. For example, for a writer that stores a
list of record IDs:

```yaml
imports: []
source_matches:
  - match: |
      function writeRecordIds(record, output) {
        output.recordIds = record.children.map(child => child.id);
      }
    bindings: [writeRecordIds]
```

Here the property names and the mapping carry the meaning. The function and
parameter names are pattern binders. Check that the properties really belong
to the format; internal keys can be mangled too. Avoid generated spellings
even in examples copied from a capture. A hash, unit number or source offset
can help locate code during one investigation; keep it out of identity checks.

Try a **rename rehearsal** on a disposable input. Consistently rename local
bindings and their uses, preserving scope, property keys and public exports.
Run the unchanged selectors and inspect what they own. Include a nearby
lookalike when possible: a reader and writer can mention the same keys.
A unique match to the wrong operation is a failure. For a real release,
inspect the new source and check that exact input again. The previous proof
covers only the previous input.

For a class, a stable method name can anchor the class while its name,
parameters and local bindings alpha-match. Leave unrelated members and method
body statements as gaps when they do not identify the behavior:

```yaml
source_matches:
  - match: |
      class Registry {
        ANYTHING;
        register(key, value) {
          STMT_LIST;
        }
        ANYTHING;
      }
    bindings: [Registry]
```

Method names are structural property names, so use them only when the build
keeps them stable. `ANYTHING;` leaves room for unrelated class members, and
`STMT_LIST;` leaves room for statements inside the anchored method.

## Pay for a group at a time

Draft the whole feature before running the checker. When there is only one
credible layout and you need its files, go straight to publication. When a
risky extension may block the group, prepare two complete spec trees: the
core and the core plus the extension. Use the same captured input for both.
For example, save this as `layouts.json`:

```json
[
  ["--spec-config", "core.yaml", "--modules-root", "core", "--chunk", "main=main.js"],
  ["--spec-config", "extended.yaml", "--modules-root", "extended", "--chunk", "main=main.js"]
]
```

```sh
DEBUNDLE_PROFILE=1 debundle --equivalence-only --renames=on --trial-batch layouts.json main.js > trials.ndjson 2> stages.log
```

Read [each row](../cli/README.md#try-authored-layouts-before-publishing),
including successes when the process exits 1. Check that the row count
matches the request. Parsing, discovery and the original link are shared.
Each layout still pays for selection and checking its candidate graph.
Putting every prefix of a growing spec in the batch still costs one check
per prefix.

When the next edit depends on the previous verdict, use
[interactive trials](../cli/README.md#try-layouts-interactively). Keep
`debundle --repl main.js` open while editing selectors. Each proposal starts
from the original loaded graph; restart after changing the entry or a
transitive dependency. For a set of known proposals, use `--trial-batch`.
Neither trial mode publishes output or counts as a completed split. Run the
full command with `--equivalence-only` and an output directory, then exercise
the emitted entry before crediting the recovery.

- **Missing or ambiguous:** inspect the closest alternatives. Keep a
  discriminating operation or relationship, then retry the affected group.
- **Order refusal:** inspect the named dependency. If the blocker is unclear,
  split the new group along dependency boundaries, keeping required imports
  in each layout. A refusal can arise only in combination. Recheck the union.
- **Timeout:** keep the last complete result and the last stage reached.
  A missing row says nothing about whether its layout is valid.

When several people are exploring the same entry, divide the questions
and prepare selectors in parallel. Have one person check the combined
layout. Queue a smaller alternative only for a concrete risk. Put the
useful core first so a timeout on the risky extension leaves evidence
for the core. Record queue wait separately; a shared runner can serialize
independent jobs.

Publish the chosen layout once. For example, if the extension passed:

```sh
DEBUNDLE_PROFILE=1 debundle --equivalence-only --renames=on --spec-config extended.yaml --modules-root extended --chunk main=main.js main.js OUT
```

Check the file verdict, inspect the emitted imports and names, and exercise
the feature in both original and split builds. Record which parts were
only inspected statically. A provisional row never counts as a verified split.

## Decide what to do next

Keep a short log with the spec. For each attempt record:

- Question, input and checker revisions, layout sizes and changed owners.
- Elapsed inspection and authoring time, build and queue time separately,
  checker wall time and stage timings (profile output is in nanoseconds).
- Outcome per layout, retry reason and time, publication and runtime results.
- Which question the emitted code answered, remaining gaps and the next experiment.

Compare elapsed time per **useful verified feature**, including failed
attempts. If publication dominates, defer it until the group is ready. If
per-layout work dominates, reduce the number of alternatives. When failures
force repeated full retries, isolate the uncertain boundary earlier. Time a
repeat before attributing a speedup to batching.

Stop when the question is answered. For broad recovery, repeat from the
most important unexplained boundary and track source bytes and units alongside
behavior. Count each original declaration once; generated lines include
formatting and imports.

## Run a recovery round with several authors

Start each round from the same accepted revision. Hand out disjoint
behavior questions, not ranges of minified symbols. Give each author the
entry, dependencies, spec tree, and an ownership index from the last file
verdict. For example:

```sh
jq -r '.moves[] | . as $m | .units[] | [$m.source, ., $m.owner] | @tsv' verdict.json > owners.tsv
```

Unit numbers are coordinates within that capture. Never use them as
selectors. Check the index even when a name looks new: two plausible names
can describe the same declaration.

Ask each author for a directory of additions relative to the modules root,
the expected units and imports in dependency order, one caller that shows
why they matter, deferred dependencies, and elapsed minutes. Keep the
coordinator responsible for shared config, validation and publishing.
Use a time limit and reassign missing work; a dispatched request is not a
completed handoff.

1. Reject duplicate paths or overlapping units before copying. Check
   caller relationships, argument roles and stable anchors against source.
   Keep config order and chunk requests in sync with the additions.
2. For uncertain selector alternatives run
   `debundle --equivalence-only --selector-batch layouts.json main.js`.
   Each row checks the whole selection against the shared input and stops
   before planning. Inspect all `selectorFailure.outcomes`, including
   conflicts outside the first diagnostic. Repair them together.
3. If the combined layout is already ready for publication, go directly to
   a full run. Failed selection also stops early there. If execution stalls,
   try a subset without the ordering-sensitive declarations (classes,
   adjacent declarators or eager initializers). Preserve the omitted files
   and test them separately before attributing the cost to a specific one.
4. Compare actual ownership to the handoff, including old units that should
   stay put. Review emitted sizes and names. Feed the new index and
   unresolved dependencies into the next round.

For a timing comparison, keep the binary, inputs, row order and machine
fixed. Time both selector and layout batches with `DEBUNDLE_PROFILE=1`.
Separate one-time parse and discovery from each row's selection. Reverse
the run order on the repeat. If parsing dominates both, adding a selector
pass before every ordinary run will probably make things slower.

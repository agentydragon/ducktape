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

### Plan from the remaining source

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

For broad recovery, agree on a denominator before assigning work. For
example, use the original entry's UTF-8 bytes, with dependencies measured
separately. Join the index to a parser inventory by source and unit. Verify
the ordinal mapping against known declarations, including multiple
declarators. For UTF-16 offsets use `Buffer.byteLength(text.slice(start, end))`
in Node. Count the union of explicitly recovered source spans once. Exclude
catchalls, pending trials and generated scaffolding. Report tables and
third-party code separately so they cannot obscure missing behavior.

Group the remainder by declaration kind. Could the current candidate
generator reach the goal even if every candidate passed? Include classes,
variable initializers and setup statements. Follow references from large
declarations to their providers, consumers and eager effects. Rank useful
groups by the additional bytes they could recover and the measured cost
of similar attempts. Assign a shared provider once. Track the union of
bytes waiting on each blocker; several blockers can affect the same group.

### Give each author a brief

Fill this in before dispatch. The coordinator owns shared config, validation
and publication. Assign one writer per existing module; coordinate shared
edits before authors start.

> Recover **[operation]** for **[caller or example]** on **[base, input,
> checker and flags]**. Start with **[existing owners and index]**. Follow
> **[providers and consumers]**. Extend the owner that would normally change
> with this code. Use separate selectors inside it for independent matches.
> For a new file, explain its responsibility and why it stands alone.
> Preserve **[runtime and offline checks]**. By **[deadline]**, notify
> **[coordinator via agreed channel]** with the revision, owner changes,
> expected units and imports, evidence, elapsed time and any blocked work.

An author may isolate one helper to diagnose a failure. Before handing it
off, try the intended grouping. For example, two selectors for parsing and
formatting an event can share one protocol module even if unrelated
declarations sit between them. Leave those declarations with their owners.
If grouping fails, return the attempted layout and diagnostic. Track any
temporary split with the missing dependency and who will revisit it.

### Integrate the round

1. Collect the actual revisions. Reassign missing work. Reconcile concurrent
   edits and conflicting unit claims. Accept edits to existing paths and
   intentional transfers between owners. Check callers, argument roles and
   stable anchors against source. Update imports, config order and chunk
   requests together. A flattened list of units across owners need not be
   sorted: A, B, A is a normal source layout. Let the checker verify execution.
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
4. Compare the published ownership index with the expected changes. Check
   for lost or unexpectedly reassigned units and changed binding names.
   Compare transitive imports before and after grouping: a helper used
   offline can start loading the entire entry through a sibling. Exercise
   the entry and the affected standalone consumers.
5. Review the [module shape](module_shape.md) before starting another round.
   Look at the size distribution, new small files, single-consumer helpers
   and competing directory names for the same feature. Fold private helpers
   into their natural owners or record a specific exception. Rerun the
   combined check after edits. Carry forward the new index, remaining byte
   totals, unresolved dependencies and provisional splits.

For a timing comparison, keep the binary, inputs, row order and machine
fixed. Time both selector and layout batches with `DEBUNDLE_PROFILE=1`.
Separate one-time parse and discovery from each row's selection. Reverse
the run order on the repeat. If parsing dominates both, adding a selector
pass before every ordinary run will probably make things slower.

### Compare two publications

Use two accepted runs on the **same input**, each with `verdict.json` and
its emitted directory `out/`. This review lists unit transfers, additions
and removals, then files with new line counts, smallest first. Inspect
both ends. A transfer is expected when folding a helper. A removal without
a planned replacement needs investigation. For a changed input, rematch
selectors before comparing; ordinals can shift.

```sh
python - before after <<'PY'
import json
import sys
from pathlib import Path
from statistics import median


def inventory(directory):
    root = Path(directory)
    verdict = json.loads((root / "verdict.json").read_text())
    owners, sizes = {}, {}
    for move in verdict["moves"]:
        target = move["target"]
        for unit in move["units"]:
            key = (move["source"], unit)
            if key in owners:
                raise ValueError(f"Repeated claim: {key}")
            owners[key] = target
        path = root / "out" / target
        sizes[target] = len(path.read_text().splitlines())
    if sizes:
        print(root, len(sizes), "files; median lines:", median(sizes.values()))
    return owners, sizes


old, before = inventory(sys.argv[1])
new, after = inventory(sys.argv[2])
for key in sorted(old.keys() | new.keys()):
    if old.get(key) != new.get(key):
        print("ownership", key, old.get(key), "->", new.get(key))
for target, lines in sorted(after.items(), key=lambda pair: pair[1]):
    if before.get(target) != lines:
        print("lines", target, before.get(target), "->", lines)
PY
```

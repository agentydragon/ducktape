# Debundle a feature

Start with a question you can answer from the recovered code. For example,
**how does a record edit become an exported field?** A useful result identifies
the stored representation, the write path and the serializer, with a caller or
example that connects them. A tree of unrelated helpers can leave that question
open even when it covers more bytes.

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
start. For example, for a writer that stores a list of record IDs:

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
matches the request. Parsing and discovery are shared; each layout still
pays for selection and checking. Putting every prefix of a growing spec in
the batch still costs one check per prefix.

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

# Debundle a feature

Start with a question that the recovered code can answer, for example **how does a record edit become an exported field?**
A useful result shows the stored form, the write path and the serializer, with a caller that connects them. A pile of
unrelated helpers can cover more bytes and answer nothing.

## 1. Choose the boundary

1. Fix the entry, its dependencies, the Debundle revision and the starting spec. Note what the original does at run time.
2. Find something observable, such as an exported key, and follow its value from reader to writer. Start in the middle of
   the bundle if the answer is there.
3. Write down the public operation, the state that it owns, and the helpers that only it needs. Group them into
   [modules that look like source files](module_shape.md). Leave unrelated code in the entry.

Closeness in the bundle is a hint, not a proof: bundlers group code by dependency and inline across files. Extracting an
easy helper first is fine, but its file stays provisional until its callers are placed.

## 2. Write selectors for the next build

Use [structural selectors](selectors.md) and readable names from the start. A hash, unit number or offset helps you find
code today and must not be in the spec.

Then rehearse a new build: rename all local bindings of the input consistently, run the unchanged selectors and look at
what they own. A unique match to the wrong code is a failure. For a real new release, read the new source and check it
again. The old proof covers only the old input.

## 3. Check a whole group at once

Draft the whole feature before running the checker. If only one layout makes sense, publish it directly. If a risky part
may block the rest, write two complete specs, without and with that part, and try both with
[`--trial-batch`](../cli/README.md#try-authored-layouts-before-publishing). If the next edit depends on the verdict, use
[`--repl`](../cli/README.md#try-layouts-interactively). Every layout costs one check, so do not try each prefix of a growing
spec.

- **Selector missing or ambiguous:** look at the listed candidates, and keep the operation that tells them apart.
- **Order refused:** look at the [two statements](../cli/ALGORITHM.md#refusals). If the cause is unclear, split the group along
  its dependencies, and check the union again at the end.
- **Time ran out:** a missing row says nothing about its layout.

Publish the chosen layout with `--equivalence-only` and an output directory. Look at the imports and names, and exercise
the feature in the original and in the split. A trial never counts as a verified split.

Then read the output without the spec:

- Can you follow the operation without opening several files with one function each?
- Do names explain inputs, results and state? Mark a role that you are unsure of.
- Which files would change together? Merge them and check again.

## 4. Keep a log

For each attempt record the question, input and Debundle revision, the size of the layout, the outcome, and the time for
reading and writing, for waiting, and for the checker (`DEBUNDLE_PROFILE=1` prints stages). Compare time per **verified
useful feature**, failed attempts included. Stop when the question is answered.

## Run a recovery round with several authors

One coordinator owns the shared config, the checks and publication.

### Plan

Everyone starts from the same accepted revision. Give out questions about behavior, not ranges of symbols. Each author gets
the entry, its dependencies, the specs, and an index of who owns what:

```sh
jq -r '.moves[] | . as $m | .units[] | [$m.source, ., $m.owner] | @tsv' verdict.json > owners.tsv
```

For broad recovery, agree on what to count, for example UTF-8 bytes of the original entry in explicitly claimed units.
Count each declaration once. Leave out catchalls, trials and generated lines, and report tables and third-party code
separately. Rank groups by the bytes that they could recover and by the cost of similar attempts. Assign a shared
provider once.

### Brief

> Recover **[operation]** for **[caller or example]** on **[base, input, checker and flags]**. Start with **[existing
> owners and index]**. Follow **[providers and consumers]**. Extend the module that would normally change with this code,
> with a separate selector for each independent match. For a new file, say what it is responsible for. Preserve
> **[checks]**. By **[deadline]**, send **[coordinator]** the revision, changed owners, expected units and imports, evidence,
> elapsed time and what is blocked.

An author may isolate a helper to find out why something fails, but tries the intended grouping before handing it over.
If that fails, they hand over the attempted layout and the message. Each module has one writer.

### Integrate

1. Collect the real revisions and resolve claims on the same unit. Update imports, `import_order` and the entry's list
   together. Units of one owner need not be neighbours.
2. If selectors are uncertain, run [`--selector-batch`](../cli/README.md#try-authored-layouts-before-publishing) and repair all
   failed outcomes together. Otherwise go straight to a full run.
3. If the check takes too long, try a layout without classes, eager initializers and neighbouring declarators. Test what
   you left out separately before you blame it.
4. Compare the new index with the expected changes. Folding a helper moves a unit. A unit that disappears needs a reason.
   Check the imports too: a helper that was used alone can start to load the whole entry through a new sibling.
5. Review the [module shape](module_shape.md), small files first. Carry over the index, the bytes that remain, open
   dependencies and provisional files.

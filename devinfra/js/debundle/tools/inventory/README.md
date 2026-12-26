# Inventory an original ESM entry

Use the whole original module and the accepted file verdict from the same
capture. The command writes one JSON object to stdout and never executes the
entry. Use absolute paths with `bb run`.

```sh
bb run //devinfra/js/debundle/tools/inventory -- \
  "$PWD/bundle/chunks/entry.mjs" --source chunks/entry.mjs \
  --verdict "$PWD/verdict.json" > inventory.json
```

`--source` defaults to the entry's basename and matches `moves[].source`
exactly. Other files have independent ordinal spaces. An unmoved chunk can
also be identified by `layoutDecisions.chunks[].file`. Omit `--verdict` for a
first pass with every executable unit unclaimed.

## Find a provider to inspect

List the first ten providers with their bindings, own size, unclaimed reader
bytes and reader ordinals.

```sh
jq -r '.units as $u | .providers[:10][] |
  [.ordinal, ($u[.ordinal].bindings | join(",")), $u[.ordinal].bytes,
   .readerBytes, (.readers | join(","))] | @tsv' inventory.json
```

For example, in `const x = 1, y = 2; function sum(){return x+x+y;}`,
units 0 and 1 each have reader 2. Each receives the size of the function
once. Moving unit 2 removes its bytes from both scores. Scores overlap
across providers, so use `unclaimedBytes` for the total.

To prioritize a large declaration even if it has few readers, rank by each
unclaimed provider's own bytes instead.

```sh
jq '.units as $u | [.providers[] | $u[.ordinal]] | sort_by(-.bytes)[:10] |
  map({ordinal, bindings, bytes})' inventory.json
```

Look up an individual reader and the original units it references.

```sh
jq --argjson i 2 '.units as $u | $u[$i] |
  {statement, declarator, startByte, bytes, owner,
   refs: [.refs[] | {name, candidates: [.providers[] | $u[.] | {ordinal, owner, bindings}]}]}' inventory.json
```

## Keep writers with their bindings

For `let state; function set(value) { state = value; }`, unit 1 writes
`state` without reading it. Moving just the setter would turn its target
into a read-only import. Plan to move units 0 and 1 together. List writer
and provider pairs to inspect before proposing a split.

```sh
jq '.units as $u | $u[] as $writer | $writer.writes[] |
  .name as $name | .providers[] | $u[.] as $provider |
  select($writer.ordinal != $provider.ordinal) |
  {name: $name, writer: $writer.ordinal, writerOwner: $writer.owner,
   provider: $provider.ordinal, providerOwner: $provider.owner}' inventory.json
```

## Interpretation

- `units[i]` is source ordinal `i`. The statement index and any variable
  declarator index start at zero. Imports and export lists retain ordinals.
  The shared [frontend](../../frontend/scope_metadata.mjs) splits packed
  `var`, `let` and `const` statements, including exported ones.
- `startByte` and `bytes` identify an exact half-open UTF-8 range in the
  original file. Each split unit covers its declarator alone. Other units
  cover their full statement. `movedBytes` and `unclaimedBytes` sum disjoint
  executable ranges. `fileBytes` also counts metadata, trivia and separators
  outside those ranges, including a leading BOM.
- `owner` comes only from file verdict moves. A null owner means the unit
  stayed in the entry or is metadata. Check `verdictMode` before interpreting
  coverage. A placement preview is still a preview. The tool rejects
  provisional, rejected and partial verdicts and checks ordinal bounds and
  duplicates. These checks cannot detect every stale source/verdict pair.
- `refs` records lexical reads of module bindings. `writes` records assignments
  to those bindings, excluding declaration initialization. An update like
  `x++` appears in both lists. A property mutation like `x.key = 1` only
  reads `x`. Both lists cover imports and deferred bodies, omit unresolved
  globals and give all candidate ordinals for repeated declarations.
  Acorn and eslint-scope can differ from Debundle's native parser and checker.
- `providers` ranks unclaimed declarations by the total bytes of distinct
  other unclaimed executable units that read them, then by source ordinal.
  A reader using several bindings from one declaration counts once. This
  heuristic does not establish evaluation order, transitive dependencies,
  runtime reachability, ownership or safe movement. Inspect the candidates,
  author structural selectors and [check the split](../../docs/feature_workflow.md).

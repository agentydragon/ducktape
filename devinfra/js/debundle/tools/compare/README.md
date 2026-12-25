# Compare two Debundle publications

Use two accepted [authored layouts](../../cli/README.md) of the **same input graph**.
Keep each verdict JSON with its emitted directory. For example, publish both
layouts with `--equivalence-only --frame-map` and redirect each command's
stdout to its own JSON file. With [`lean_debundle`](../../cli/materialize.bzl),
set `frame_map = True` and use the rule's `report` and output tree.

```sh
bb run //devinfra/js/debundle/tools/compare -- \
  before.json before/out after.json after/out --vendor chunks/vendor.mjs > changes.json
```

The entry is always an isolation boundary. Repeat `--vendor` for additional
module paths relative to both output roots. Omit it to check only the entry.

For a verdict without a frame map, supply the original entry's directory
from that run. Use the same directory twice only when both runs used that
unchanged input.

```sh
bb run //devinfra/js/debundle/tools/compare -- \
  before.json before/out after.json after/out \
  --before-input before/src --after-input after/src
```

The tool checks entry identity, original module paths and SHA-256 digests.
[Frame maps](../../checker/Checker/FrameMap.lean) pin rewritten inputs and
outputs. Verbatim modules supply their own input bytes. Without a frame map,
the tool trusts you to pair each verdict with its actual input and output.
Previews, partial results, different inputs and missing static dependencies
fail with a nonzero exit. A completed comparison exits zero even with findings.

## Read the JSON

- `ownerChanges` compares each original `source` and zero-based split `unit`.
  Each side gives the chunk, owner and emitted target. `null` means the unit
  stayed in its source file.
- `lostClaims` lists units that lost direct ownership or individual source
  bindings. An empty `bindings` list means an anonymous claim disappeared.
  Changing a readable name or transferring an intact claim preserves it.
  A residual unit routed to a catchall or a helper inferred by the resolver
  can lose its claim even if its file stays the same.
- `isolationRegressions` gives one shortest static import or re-export path
  per common file that could reach no boundary before and can reach one now.
  For example, `["main/api.mjs", "main/state.mjs", "entry.mjs"]` identifies
  the intermediate dependency. Acorn reads relative static requests. Dynamic
  imports do not load a module at link time and are excluded. No code runs.
- `sizes` summarizes all verdict modules on each side by UTF-8 bytes and
  physical lines using nearest-rank percentiles. `files` gives per-path
  measurements, with `null` for an added or removed file's absent side.

This is a diagnostic. Exercise the published entry independently.

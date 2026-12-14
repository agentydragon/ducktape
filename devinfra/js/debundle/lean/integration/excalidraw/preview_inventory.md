# Excalidraw v0.18.1: which implementations reached their source homes?

In the [placement preview](../../../excalidraw/README.md) at `871927ed2ec8081ebbc2381038fcf1612825aac9`,
**1,395 of 1,937 first-party units (72.0%)** in the two startup chunks reached
their normalized upstream paths. One more landed in a child file. The other
541 stayed in the entries. This measures surviving, attributed top-level code
in the published bundle. It cannot measure recovery of the entire repository,
tree-shaken declarations, types, or code inside an individual bundled unit.

| Startup chunk | First-party units | At normalized path | Child file | Retained |
| ------------- | ----------------: | -----------------: | ---------: | -------: |
| Editor        |             1,178 |              1,056 |          1 |      121 |
| Main          |               759 |                339 |          0 |      420 |

The [inventory](preview_inventory.mjs) uses the original ordinal within
each chunk. A variable declarator counts once, including destructuring.
The 1,937 comprise 1,774 declarators, 73 functions and 90 effect statements.
The [pinned source evidence](https://github.com/agentydragon/ducktape/blob/97abdb945d92bc9373ad80a9bc667f3bba3fe57a/devinfra/js/debundle/excalidraw/startup_source_inventory.tsv)
supplies the origin, location and name only. Its output paths describe an
older split and are ignored. The production build disables source maps;
see the [map reconstruction](../../../excalidraw/deferred_placements.md)
for limitations. The inventory verifies the TSV and both original chunks by
SHA-256 before joining the current report. It uses the TSV's first-party
classification, excluding even generated helpers that have a source location.

**File coverage.** Of 330 distinct upstream paths, 137 had all their known
first-party units at home, 94 had some there and some retained, and 98 were
wholly retained. The last path, [withinBounds.ts](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/utils/withinBounds.ts#L161),
split between its home and `withinbounds/overlap.mjs` (editor 1644,
`elementsOverlappingBBox`). Thus 95 paths span multiple outputs, including
entries. Home means the source path lowercased under its chunk directory,
replacing the TypeScript extension with `.mjs`. No moved first-party unit
landed outside its home or the one child. This checks path attribution,
not case-preserving filenames or upstream module boundaries.

The 1,396 moved first-party units occupy 233 outputs. None combines two
distinct first-party paths. **34 mix origins**: across these outputs there
are also 223 asset URLs, 29 lowering units and 10 interop units. These earn
no first-party credit. Of the 1,396, 1,359 have the recorded source name as
their emitted binding, 33 have another name, and four have no single binding
(three effects and one destructuring declaration).

**Physical checks.** Starting from the public report's moves and renames,
the tool parses the input and emitted JavaScript with Acorn, splits declaration
lists, and compares each target and residual sequence in original ordinal order.
Static imports and standalone export lists cannot satisfy a body check.
It checks the single binding where present and compares AST shape, literals
and resolved relative dynamic imports. It ignores internal identifier spelling,
shorthand and formatting. This catches a facade without its body; it does not
prove binding equivalence or uniquely distinguish identical shapes. Chromium
exercises the unchanged preview separately. Neither check certifies publication.

**Manual checks.** Editor 1229 contains [headingForDiamond](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/element/heading.ts#L25):
the atan2 deltas feed the 315/45/135/225 degree branches. Its definition is
in `editor/packages/excalidraw/element/heading.mjs`. Main 1002 is
[roundRect](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/renderer/roundRect.ts#L11):
the path starts one radius from the left and uses quadratic corners.
Its definition is in `main/packages/excalidraw/renderer/roundrect.mjs`.
Both have their original names.

## Where the rest went

Across nine active chunks, 399 destinations received 2,947 of 3,531 executable
units. This is a placement count. Main and editor contribute 3,401 executable
units after excluding 14 import/export rows.

| Origin in the two startup chunks | Moved | Retained |
| -------------------------------- | ----: | -------: |
| First-party                      | 1,396 |      541 |
| Dependency                       |   824 |        0 |
| Interop                          |   333 |        4 |
| Asset URL                        |   230 |        0 |
| Source lowering                  |    29 |       38 |
| Compiler helper                  |     2 |        0 |
| Uncertain                        |     3 |        0 |
| Embedding app                    |     0 |        1 |
| Total                            | 2,817 |      584 |

The other seven inputs moved all 130 units: Rough.js group 72, clsx 2,
English locale 36, percentages 3, build environment 1, package runtime 6
and chunk-BLPUKQJE 10. They lack matching upstream evidence here. Their
owner labels alone earn no recovery credit. Neither do the three uncertain
main units assigned to a laser-pointer vendor path. Across all nine,
`generated/` destinations contain 249 interop units, one helper and 17
outside the startup inventory. These counts overlap the origin breakdown;
directory names do not identify all generated code. Inactive chunks and
historical Rust allocations are outside this measurement.

## Reproduce

From the repository root with a fresh scratch filename, supply the public
TSV to the remote runner via its workspace patch. Omit the last two flags
for summaries only. No historical placement data needs to be committed.

```sh
p=//devinfra/js/debundle/lean/integration/excalidraw
git show 97abdb945d92bc9373ad80a9bc667f3bba3fe57a:devinfra/js/debundle/excalidraw/startup_source_inventory.tsv > preview-origins.tsv
git add -N preview-origins.tsv
bbr --run_remotely=true run "$p:preview_inventory" -- preview-origins.tsv --owners --units
git restore --staged -- preview-origins.tsv
bbr test --test_output=errors "$p:preview_inventory_test" "$p:eslint_test" "$p:excalidraw_operations_split_browser_smoke"
```

Cross-check the source coordinates with the published release. All 330
paths and all 1,937 lines exist. 1,934 names start at the recorded column.
Main 814 (destructuring) and 1143 (default function) match elsewhere on the
same line. Main 822 is unnamed, at the development guard in i18n.ts.
This validates coordinates, not the source-map generator itself.

```sh
curl -fsSL https://codeload.github.com/excalidraw/excalidraw/tar.gz/refs/tags/v0.18.1 -o v0.18.1.tar.gz
python3 - <<'PY'
import csv, tarfile
paths = set()
exact = 0
with tarfile.open("v0.18.1.tar.gz") as release, open("preview-origins.tsv") as data:
    for row in csv.DictReader(data, delimiter="\t"):
        if row["origin"] != "first-party":
            continue
        file, line, column = row["source_location"].split(":")
        paths.add(file)
        src = release.extractfile("excalidraw-0.18.1/" + file).read().decode()
        text = src.splitlines()[int(line) - 1]
        name = row["source_name"]
        if name and text[int(column):].startswith(name):
            exact += 1
        else:
            print(row["chunk"], row["ordinal"], name, text)
print(len(paths), exact)
PY
```

BuildBuddy: [inventory](https://app.buildbuddy.io/invocation/37d12b8b-6e30-48bc-b49e-9d973bf8c429),
[unit and owner detail](https://app.buildbuddy.io/invocation/1b25d97a-e2cb-414f-a77b-6d4de253f545),
[neutral controls and lint](https://app.buildbuddy.io/invocation/7a06f661-d157-48e4-8831-1e7269579f63),
[unchanged Chromium workload](https://app.buildbuddy.io/invocation/f630473b-200a-432f-9fdb-20c35db8b95e).

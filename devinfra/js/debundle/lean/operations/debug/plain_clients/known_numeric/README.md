# Safe numeric and string layouts that strict startup refuses

From the repository root, choose any entry in the table below, without the
`.mjs` suffix. For example:

```sh
case_name=negative_zero
fixture="$PWD/devinfra/js/debundle/lean/operations/debug/plain_clients/known_numeric"
out="$(mktemp -d)/split"
bb run //devinfra/js/debundle/lean:operations -- \
  --renames=off --spec-config "$fixture/config.yaml" --modules-root "$fixture/modules" \
  --chunk "main=$case_name.mjs" "$fixture/$case_name.mjs" "$out"
```

On [replay at 2295f783](https://app.buildbuddy.io/invocation/14bdcafd-a202-4429-abf3-fad38a1c737f),
Node returned all four expected rows. Strict Operations wrote no files.
Unary minus and the two calls reached the startup gate with only
`up-to-stop`. String assignment failed earlier: the schedule checker
could not prove the requested change in initialization order.
[At f3ef8289](https://app.buildbuddy.io/invocation/0e6a7e5c-b19d-406a-8669-6c2f13a7b072)
all four reached the startup gate.

[The spec](config.yaml) leaves `marker` in the entry and puts both `local` and
`moved` in [one module](modules/values.yaml). Evaluating the new module before
the entry brings the initializer of `moved` ahead of `marker`. The marker has
no side effects and reads neither moved binding. All reads and writes of
`local` stay in their original order.

| Input                                                           | Expected exports `[marker, moved]` |
| --------------------------------------------------------------- | ---------------------------------- |
| [Unary minus](negative_zero.mjs)                                | `[-0, 11]`                         |
| [Addition assigned to a string variable](string_assignment.mjs) | `[42, "11"]`                       |
| [NaN passed to an identity function](nan_argument.mjs)          | `[13, NaN]`                        |
| [String passed to a doubling function](string_argument.mjs)     | `[13, "88"]`                       |

A fix must certify normal startup with `all-outcomes` coverage for the specified
move and publish the split. Compare the source and emitted exports in Node; both
rows must match the expected row above. For `negative_zero`, Node prints `-0`;
for `nan_argument`, it prints `NaN`.

```sh
node --input-type=module -e '
  import { pathToFileURL } from "node:url";
  for (const file of process.argv.slice(1)) {
    const { marker, moved } = await import(pathToFileURL(file));
    console.log([marker, moved]);
  }
' "$fixture/$case_name.mjs" "$out/$case_name.mjs"
```

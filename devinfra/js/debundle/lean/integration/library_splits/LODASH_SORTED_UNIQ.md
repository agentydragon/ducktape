# Whole Lodash `_baseSortedUniq.js` with an unchanged provider

The existing [split-proof npm lock](../../pnpm-lock.yaml) supplies
`lodash-es@4.18.1`. The fixture checks the byte sizes and SHA-256 digests
of the three files it uses and verifies that the shipped package declares
`"type": "module"`.

The complete `_baseSortedUniq.js` (756 bytes) imports the default of the complete `eq.js` (797 bytes),
which has no imports. The unchanged public `sortedUniq.js` (511 bytes)
calls the target and is outside the split. The three files form the whole
dependency graph for this caller; the rest of Lodash is outside the test.

| Unit | Original statement                                       | Authored owner       |
| ---- | -------------------------------------------------------- | -------------------- |
| #0   | `import eq from './eq.js'`                               | `_baseSortedUniq.js` |
| #1   | hoisted `function baseSortedUniq(array, iteratee) { … }` | `sorted-uniq.mjs`    |
| #2   | executable `export default baseSortedUniq`               | `_baseSortedUniq.js` |

The [spec](lodash_sorted_uniq/split.json) requests `sorted-uniq.mjs` before
the entry. The moved function needs to capture the same provider default
cell when it calls `eq` to compare adjacent values. The entry must still
publish the original executable default expression.

In Node, the shipped `sortedUniq` collapses repeated NaNs, normalizes signed
zero to positive zero, and collapses adjacent repetitions of the same
object without merging distinct equal-shaped objects. The result retains
the input object references and has a fresh outer array.

Node rejects the shipped import syntax when the package declares CommonJS.

A separate caller imports a helper route. Its observation changes from false
to true when a file appears there.
[Context-boundary review](https://github.com/agentydragon/ducktape/pull/20657#issuecomment-7230274306)

```sh
bbr test //devinfra/js/debundle/lean/integration/library_splits:lodash_sorted_uniq_test --test_output=all
```

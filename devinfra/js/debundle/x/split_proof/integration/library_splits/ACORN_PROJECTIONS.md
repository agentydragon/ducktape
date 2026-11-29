# Acorn declaration projections

The Acorn 8.19.0 fixture pins the 447-unit bundle and extracts exact ranges
for the first four declarations. The literal projection exposes the original
string's length and hash. The array projection mutates one table and checks
that the other table's values remain independent.

A separate hoisted-var control exchanges a literal initializer with a read
of the same cell. Both orders complete normally. The read sees the original
value when the initializer comes first, and `undefined` when the read comes
first.

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/library_splits:acorn_projection --test_output=all
```

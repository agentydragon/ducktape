# Acorn line scanning across two owners

The pinned Acorn bundle (`e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee`)
has a real cross-owner call candidate: `getLineInfo` (#38) calls
`nextLineBreak` (B, #23), which calls `isNewLine` (A, #22). The test
keeps the lexical dependency closure of the two original exports
`getLineInfo` and `isNewLine`. It also retains the eager
`Position.prototype.offset` assignment (#36) so the returned position
has the same interface. No ambient binding is free in the projection.

All three requests read the same source
(`c3e458d7a67d6a8b781b7d3ff8052bc135db59b36eeac620c470f9a01b2c83ab`).
Projected #0–5 map to original #22, #23, #35, #36, #38, and #446.
The five body statements are copied verbatim in order; the original
export row keeps only the two selected specifiers. No public names are added.
The three specs author new ownership boundaries on this projection. They do
not change the full bundle's existing halves request.

| Request | Nonentry owners and priority                | Original units in `entry.mjs` |
| ------- | ------------------------------------------- | ----------------------------- |
| A       | `newline.mjs`: #22                          | #23, #35, #36, #38, #446      |
| B       | `scanner.mjs`: #23                          | #22, #35, #36, #38, #446      |
| A+B     | `newline.mjs`: #22, then `scanner.mjs`: #23 | #35, #36, #38, #446           |

The test runs the source projection and three manually assembled module
layouts in Node. Each layout publishes the original functions and gives
the same direct and location results. A wrong-cell control retains the
public namespace and changes the scanner's position calculation. The
source-classification probe checks the projected source independently.

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/library_splits:acorn_line_info --test_output=all
```

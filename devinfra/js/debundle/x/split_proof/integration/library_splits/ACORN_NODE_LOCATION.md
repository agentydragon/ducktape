# Acorn node locations across module owners

The pinned Acorn bundle is 204,565 bytes and has 447 original source units.
This projection extends the six-row line-scanning projection with Acorn's
original `Node` constructor and its lexical dependency `SourceLocation`.
The seven body statements are copied verbatim; the original standalone
export row retains `Node`, `getLineInfo`, and `isNewLine`. The resulting
1,413-byte module has SHA-256
`1d42bb7d9c0196ebb76178a7ce8135fc308e720f54987d2e297a8e395d24f044`.
The source has no free ambient bindings.

| Projected ordinal | Original ordinal | Unit                        |
| ----------------- | ---------------- | --------------------------- |
| #0                | #22              | `isNewLine`                 |
| #1                | #23              | `nextLineBreak`             |
| #2                | #35              | `Position`                  |
| #3                | #36              | `Position.prototype.offset` |
| #4                | #37              | `SourceLocation`            |
| #5                | #38              | `getLineInfo`               |
| #6                | #269             | `Node`                      |
| #7                | #446             | Standalone export row       |

The Node control parses JavaScript with a CRLF, an astral character, and a
Unicode line separator using the full pinned Acorn API. In the projection,
`getLineInfo` calls the extracted scanner and predicate. `Node` receives the
resulting position and constructs a `SourceLocation` that contains that exact
object. The control observes line 2, column 0, range `[18, 0]`, and the same
source-file fields as the full module. The position's `offset(4)` method
returns a fresh position at line 2, column 4.

The Node test compares the original with independently assembled layouts
that retain the constructors in the entry, extract the location constructors,
or move `getLineInfo` with them. It checks the public namespace, observed
positions, and constructor identity. An equal-fields replacement constructor
changes the instance's prototype. Moving the prototype assignment before
its initializer raises a `TypeError`.

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/library_splits:acorn_node_location --test_output=all
```

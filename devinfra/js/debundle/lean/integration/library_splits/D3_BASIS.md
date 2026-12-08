# The whole D3 Shape basis curve module

The root npm lock pins `d3-shape@1.3.7`. The fixture reads the complete shipped
`src/curve/basis.js` (1,436 bytes). It runs the unchanged shipped `src/curve/bundle.js` (1,084 bytes) and checks
both SHA-256 digests. The target has no imports. Its only free name is
`NaN`, the immutable Number constant already represented by CoreJS. The
caller needs no default drawing context: the test supplies one and takes
`bundle.beta(1)`'s shipped `new Basis(context)` path.

| Original ordinal | Statement                              | Ordered helper request | Prototype request |
| ---------------- | -------------------------------------- | ---------------------- | ----------------- |
| 0                | `export function point`                | `spline.mjs`           | `basis.js`        |
| 1                | `export function Basis`                | `basis.js`             | `basis.js`        |
| 2                | `Basis.prototype = { … }`              | `basis.js`             | `spline.mjs`      |
| 3                | Anonymous default function declaration | `basis.js`             | `basis.js`        |

The shipped caller returns a `Basis` whose context is the original
object. Drawing three points produces a move, line, two Bézier calls,
and final line, all on that same receiver. When the supplied Bézier
method throws a sentinel on the third point, the same sentinel escapes.
The point counter has already reached 3, but the previous coordinates
are still 0 and 6. These observations invoke the original helper
without requiring a browser, native array method, or host call.

```sh
bbr test //devinfra/js/debundle/lean/integration/library_splits:d3_basis_test --test_output=all
```

## Switch fallthrough in the shared model

The shared model runs the reachable case bodies in order without
evaluating their labels after a match. It saves the discriminant once and
uses the existing switch break scope. The statement-list proof shows that
the suffix runs only after normal completion with exactly the fuel left by
the prefix. Direct case lexical declarations and nontrailing defaults
remain outside this fragment; nested blocks keep their own lexical scope.

In the [updated replay](https://app.buildbuddy.io/invocation/c13e4d21-07cc-4ef9-b5d3-4cfbd4548f06),
the original `Basis.prototype.point` method runs at fuel 256. The supplied
context records move, line, curve, curve, line on the same receiver.
When the first curve method records its call and throws the supplied
sentinel object, the preceding writes remain: `_point` is 3 and the two
previous x-coordinate fields are still 0 and 6, as in Node.

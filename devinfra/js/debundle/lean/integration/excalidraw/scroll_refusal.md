# CommonJS wrapper in the pinned Excalidraw editor

```sh
bbr test //devinfra/js/debundle/lean/integration/excalidraw:scroll_slice --test_output=all
```

`scroll_slice` writes `wrapper-boundary.json` from the same pinned editor
and provider bytes. The editor's `#5` resolves `Ve` through the named import
at `#4` to export `b` of `./chunk-BLPUKQJE.js`. That export resolves to
local `n` at provider ordinal `#7` (counting each declarator separately).
The scope analysis finds one definition and no subsequent source writes to
`n`. The callback at `#5` captures no enclosing lexical binding. The factory
captures none either, but the returned arrow closes over the factory's two
parameter cells:

```js
var n = (a, b) => () => (b || a((b = { exports: {} }).exports, b), b.exports);
```

The call at `#5` creates the callback and loader and initializes the loader's
private parameter cells; it does not evaluate the loader body. The runtime
control on the exact export supplies a synthetic callback that writes to
`exports`, reenters the loader and throws. Reentry sees the same partially
populated object, and the next call returns that object without rerunning the
callback. This rules out modeling a load as a fresh invocation, caching only
on success, or hiding the callback's effects.

The Node control moves the independent scroll arrow across wrapper creation.
Both orders start with zero callback calls and execute the body once on
load. Evaluating a wrapper that calls the callback eagerly distinguishes
the two orders. The shared CoreJS model proves successful commutation for
the corresponding linked wrapper shape.
[CoreJS wrapper proof](../../x/corejs_research/CoreJSResearch/WrapperLinked.lean)

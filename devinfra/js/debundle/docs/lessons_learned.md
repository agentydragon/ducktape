# Lessons from earlier checkers

What still constrains the design. The analyses that taught these lessons are deleted.

## Keep recorded startup out of the publication proof

Decision, 2026-12-11. A recorded run (clock, random numbers, DOM answers) shows one path. If the program branches on
`Math.random()`, the recording misses the other branch. Recording more values lets the run finish and proves nothing more
about the layout, and requiring a finished run blocks good splits at every new browser API. Compare the two programs for
every reply that the host may give instead. Use recordings for differential tests. A deployment may state real
assumptions, such as how its loader resolves imports.

Closed proposals, useful only as ideas for tests:
[#22921](https://github.com/agentydragon/ducktape/pull/22921),
[#23127](https://github.com/agentydragon/ducktape/pull/23127),
[#23131](https://github.com/agentydragon/ducktape/pull/23131),
[#23264](https://github.com/agentydragon/ducktape/pull/23264),
[#23289](https://github.com/agentydragon/ducktape/pull/23289),
[#23292](https://github.com/agentydragon/ducktape/pull/23292),
[#23337](https://github.com/agentydragon/ducktape/pull/23337),
[#23339](https://github.com/agentydragon/ducktape/pull/23339),
[#23352](https://github.com/agentydragon/ducktape/pull/23352),
[#23354](https://github.com/agentydragon/ducktape/pull/23354),
[#23358](https://github.com/agentydragon/ducktape/pull/23358),
[#23384](https://github.com/agentydragon/ducktape/pull/23384).

## Run accepted output

No wrong accept came from a proved step. Every one came from something that the proof takes as given: the parser, the
lowering, or a table about JavaScript. All were found by running accepted output in Node, none by reading the model.
A test should therefore end by running the output and comparing it with the bundle.

## Do not trust an unproved effect table

A tested but unproved analysis of what each statement reads and writes had dozens of wrong rules, and each new
independent attempt found more. The rules for standard functions were the worst part. Two rules follow:

- A limit on depth or work must turn into "runs unknown code", never into "nothing happened".
- Behavior of a built-in belongs in the executable model, where Node can test it, not in a table of claims.

## What real bundles are like

Measured on one production app, 2026-11.

- Startup enters few functions (1.1% of the app chunk, 10.2% of the vendor chunk) but uses most of the language: 37 of 45
  tracked features and 112 standard functions.
- Most top-level statements only allocate (73%). Calls to a few vendor imports cause most of the unknown code.
- Modules in bundle order keep most splits valid without any analysis. Order is lost by deriving imports from the names
  that a module uses, so [import lists](../cli/README.md#import-order) are explicit.
- Bundles do patch standard objects, for example `Array.prototype.reduce` and `Object.prototype.toString`. "Nobody
  patches" is not a usable premise.

## Allocate per statement

With one allocation counter, two statements in the other order create the same objects at other addresses, and equality
needs a renaming. CoreJS gives each statement its own region, which JavaScript cannot observe.

## Retired CoreJS experiments

The [sources](https://github.com/agentydragon/ducktape/tree/9ee23cfb1611736936e9f13b68148e42e54c2ae2/devinfra/js/debundle/lean/x/corejs_research)
were never used by a shipped checker. What they showed:

- Equal results of an async call can hide different job queues.
- Linking needs the original binding cells, even for equal initial values: a getter can see a moved initializer through an
  export.
- Different source positions can print the same stack line, and a program can branch on it
  ([test](../cli/tests/reporting/stack_presentation_test.mjs)).

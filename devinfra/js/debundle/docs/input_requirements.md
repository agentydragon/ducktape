# JavaScript that real bundles use

What Debundle has to handle: the syntax, standard library and host features of the bundles in
`gaffer-private`. This is a requirement, not a list of what works. What works today:
[what can move](../cli/README.md#what-can-move) and [model coverage](../model/README.md).

A split changes only the order in which top-level code runs. So a precise model is needed for the
top-level statements and what they call. Any other function body only has to be parsed, printed
unchanged, and scanned for the names it uses.

## Syntax

- `var`, `let` and `const`; array and object destructuring, default parameters, rest parameters and spread elements. The cached CLI extraction also contains `using` and `await using`.
- Function declarations and expressions, arrow functions, async functions, generators and async generators; calls, `new`, `this`, `super` and `new.target`.
- Classes with `extends`, computed methods and properties, getters and setters, instance and static fields, private fields and methods, and static initialization blocks; object literals with computed keys, methods, getters and setters.
- `if`, `switch`, `for`, `for...in`, `for...of`, `for await...of`, `while`, `do...while`, `try`/`catch`/`finally`, `throw`, labeled statements, `break`, `continue`, `await` and `yield`.
- Template literals and tagged templates, regular-expression and BigInt literals, optional chaining (`?.`), nullish coalescing (`??`), conditional (`?:`) and sequence expressions.
- Binary `+`, `-`, `*`, `/`, `%`, `**`, `<`, `<=`, `>`, `>=`, `==`, `!=`, `===`, `!==`, `&`, `|`, `^`, `<<`, `>>`, `>>>`, `in` and `instanceof`; `&&`, `||`, `??`; unary `!`, `+`, `-`, `~`, `typeof`, `void` and `delete`; `++`, `--`, and assignments `=`, `+=`, `-=`, `*=`, `/=`, `%=`, `&=`, `|=`, `^=`, `<<=`, `>>=`, `>>>=`, `&&=`, `||=` and `??=`.
- Named, default and namespace imports; named and default exports; dynamic `import()` and `import.meta`.

The list is a lower bound. It comes from parsing 3,363 files with Acorn on 2026-11-20. All of them parse
as modules.

## Standard library and host

The [host feature scanner](../estree/inventory/README.md) found the following in 3,363 files (143.5 MB)
on 2026-11-21:

- 63 ECMAScript globals and nearly all of their members, so the requirement is close to the whole
  standard library.
- 226 Web globals, 10 globals of Node, `Bun`, 42 Node and Bun modules, and 5 keys of `import.meta`.
- Assignments to standard objects: `Array.prototype.reduce`, `Function.prototype.toString`,
  `Math.hypot`, `Object.entries`, `Object.prototype.toString`, `Symbol.dispose` and
  `Symbol.asyncDispose`.

## Features that are hard to reason about

Counted by syntax in the same scan. A top-level site is outside every function, so it runs at startup
unless a condition skips it. Code inside functions may run at startup too.

| Feature                                                          | Sites | Files | Top-level sites |
| ---------------------------------------------------------------- | ----: | ----: | --------------: |
| direct `eval(…)`                                                 |     4 |     4 |               0 |
| `Function(…)` or `new Function(…)`                               |    60 |    27 |               8 |
| `import(…)`                                                      | 2,457 |   290 |               1 |
| `import.meta`                                                    | 1,749 |   267 |             307 |
| `new Proxy(…)` or `Proxy.revocable(…)`                           |    88 |    40 |               3 |
| getter or setter in a literal or class                           | 8,117 |   294 |           4,491 |
| `Object.defineProperty` with an accessor in a literal descriptor | 2,302 |    85 |               4 |
| `Object.defineProperty` or `defineProperties`, other             | 3,324 |   153 |             189 |
| `Object.setPrototypeOf` or `Reflect.setPrototypeOf`              |   207 |    44 |               4 |
| `__proto__` assigned or as a literal key                         |   591 |    46 |              62 |
| assignment to a standard object or its prototype                 |    50 |    16 |               9 |
| `Reflect.…(…)`                                                   |   631 |    84 |               0 |
| `Symbol.iterator` or `Symbol.asyncIterator`                      |   805 |    79 |              69 |
| other well-known symbols that the language calls                 |   135 |    24 |              12 |
| a method named `valueOf`, `toString` or `toJSON`                 |   488 |    73 |             321 |
| `using` or `await using`                                         |    99 |    39 |               0 |
| `throw` outside every function and every `try` with a `catch`    |    12 |     6 |              12 |
| `WeakRef` or `FinalizationRegistry`                              |    55 |    35 |               5 |
| `Atomics` or `SharedArrayBuffer`                                 |    44 |    11 |               3 |
| `Error.captureStackTrace` or `prepareStackTrace`                 |    87 |    32 |               6 |
| `.stack` read                                                    |   859 |   186 |               0 |
| `Function.prototype.toString`                                    |    23 |    13 |               7 |
| top-level `await`, `with`                                        |     0 |     0 |               0 |

The top-level `throw` statements are all guards, for example against a missing root element.

## Refused in any input

- Direct `eval`, anywhere in a file. It finds bindings by their spelling, so a split can separate it from
  a name that no statement mentions.
- Top-level `await` and `using`.
- `export * from "…"` and other re-exports from another module.

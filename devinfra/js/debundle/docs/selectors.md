# Writing selectors

A selector names a piece of the bundle by its shape, so that the spec still works after the next minified build. The
exact matching rules are in [SPEC § Matching](../SPEC.md#matching). To check many selectors at once, see the
[feature workflow](feature_workflow.md).

## Choose an anchor

Minified names change between builds, so never select by one. In a template, identifiers match any identifier,
consistently. Everything else is exact: literals, property names, object keys, operators, order and `var`/`let`/`const`.
Replace what may change by [holes](#syntactic-holes).

A good selector finds the intended code today and says why it is that code. Matching once today does not show that it
will survive. A copy of a whole function body matches once too, and breaks at the next change. Keep the loosest template
that is still unique.

Anchors, strongest first:

1. **A string that the code says about itself:** a `displayName`, error message, action type, event, route, MIME type,
   i18n or registration key, URL prefix, `Symbol.for("…")` or regular expression.
2. **Destructured parameter names**, such as `{ onOpenCommandLine, onMove }`.
3. **Public property and method names** that describe behavior, such as `.startSpan` or `fetchAcl`, if the build keeps
   them.
4. **Another selected entity:** [refer to it](#naming-other-entities), select through
   [a statement that uses the target](#pinning-by-use-site), or use
   [`AST_CONTAINS_BINDING`](#contained-strings-and-bindings). This is the best choice for code without an identity:
   delegators, copies of bundler helpers, empty subclasses (`class DocumentAccessor extends ANYTHING.DocumentBase {}`).
5. **A neighbour.** Last resort, because a rebuild reorders declarations.

These are not anchors: the shape of loops and nested expressions, arity, position, small numbers and booleans, a common
key with its value holed (`{ name: ANYTHING }`), or anything with a content hash. For `Button-module_root__a1b2c3`,
match the prefix with [`STR_LITERAL_MATCHING_RE`](#strings).

## Selector debt

If no stable anchor exists, select by name and say in a `note:` what is missing. An honest name is better than a
template that only looks stable.

```yaml
members:
  - selector: { binding: { name: q7 } }
    name: ExportName
annotations:
  ExportName:
    note: needs a selector that can count matches
```

Templates cannot express negation, counting, or "reachable from". A getter in an object literal is not a unit of its
own, so select the whole declaration.

## Claims

A `source_matches[]` entry claims either the bindings that it lists or one statement.

```yaml
source_matches:
  - match: 'const config = { kind: "selected", enabled: ANYTHING };'
    bindings:
      - local: config
        name: selectedConfig
```

`local` is the name in the template, `name` the readable name in the output. `bindings: [config]` uses one name for
both. Each listed binding must resolve to one place. `annotations:` are keyed by the readable name.

A template may have several top-level statements. They match in order and side by side, and share their identifiers.
What you do not list is context: it is not claimed, and other modules may own it.

```yaml
source_matches:
  - match: |
      const sessions = new Map(EXPR);
      STMT_LIST;
      function getSession(name) { return sessions.get(name); }
    bindings: [sessions, getSession]
```

`STMT_LIST;` allows other statements in between. Comments do not matter, but `export` does: write it if the source has
it.

A single declarator matches inside a longer `const a = …, b = …` list. To claim several from one list, put
[`DECLARATORS`](#runs) between them.

### Anonymous side-effect statements

`claim_statement: true` claims the last statement of the template, which must not declare anything:

```yaml
source_matches:
  - match: |
      const service = createService();
      STMT_LIST;
      register(service);
    claim_statement: true
    comment: Registers the service once it exists.
```

If two statements look the same, add a literal, a reference or a statement before it. Debundle never chooses by order.

### Pinning by use site

List a name that the template uses but does not declare. The entity is the top-level declaration that it refers to:

```yaml
source_matches:
  - match: 'decorate([mark("A")], Alpha.prototype, "alphaLabel", 1);'
    bindings:
      - local: decorate
        name: alphaDecorator
```

This does not claim the statement. One entry can also claim declarations of its template.

For a table of getters, `install(n, { alpha: () => a, beta: () => b })`, use one entry per key, and select the receiver
first so that another table with the same keys does not match:

```yaml
source_matches:
  - match: "const ns = { id: 1 };"
    bindings: [ns]
  - match: "ANYTHING(ns, { ANYTHING, alpha: () => x, ANYTHING });"
    bindings: [{ local: x, name: alpha }]
```

If a key occurs twice in the object, the template finds the first one, but JavaScript uses the last.

### Pinning by public export name

If the chunk exports a declaration under a stable name, select it by that name. Given `export { a as median }`, this
claims `a` and calls it `median`, unless `name:` beside `selector` says otherwise:

```yaml
members:
  - selector: { export: median }
```

A private binding with that name does not match. Select only one alias per binding.

A template can use a public name as an anchor too. End it with a local export list:

```yaml
source_matches:
  - match: "function plain() { return apply(arg); } export {plain as second};"
    bindings: [arg]
```

Here `plain` must be the declaration that the chunk exports as `second`. The list claims nothing, and the chunk's
`export` statement can be anywhere. It must be the last thing in the template, name only local declarations, and not
appear in a `claim_statement` template.

## Naming other entities

A name that the template uses but does not declare, and that is the readable name of another entity, refers to that
entity. Once `Widget` has a selector, this finds the instance of that class only:

```yaml
source_matches:
  - match: const defaultWidget = new Widget(ANYTHING);
    bindings: [defaultWidget]
```

This also happens by accident: a minified name that is left in a template can equal the readable name of an entity. If
that entity is somewhere else, the outcome is `conflict`. If several other modules export the name, it is `invalid`.

## Syntactic holes

| Hole                           | Where                                       | Matches                        |
| ------------------------------ | ------------------------------------------- | ------------------------------ |
| `EXPR`                         | expression                                  | one expression                 |
| `STMT;`                        | statement, such as the body of an `if`      | one statement                  |
| `ANYTHING`                     | expression, statement, parameter or pattern | one node                       |
| `STR_LITERAL_MATCHING_RE("…")` | expression                                  | a string literal               |
| `AST_CONTAINS_STRING("…")`     | expression                                  | an expression that contains it |
| `AST_CONTAINS_BINDING(Entity)` | expression, or statement in a block         | code that contains it          |

A suffix, as in `EXPR_left`, is a label for readers. Two holes with the same label can match different code. A hole
cannot stand for a declared name, an assignment target or an object key: write a real name for the first two, and it
will match any.

### Runs

A run matches any number of neighbours, including none:

| Run                                                                   | In                                                 |
| --------------------------------------------------------------------- | -------------------------------------------------- |
| `STMT_LIST;`                                                          | a block, or between top-level statements           |
| `ARGS`                                                                | call and `new` arguments                           |
| `ARRAY_ELEMENTS`                                                      | an array literal                                   |
| `ANYTHING` as a shorthand property, `{ ANYTHING, key: EXPR }`         | an object literal                                  |
| `ANYTHING;` as a field, `class K { ANYTHING; open() { STMT_LIST; } }` | a class                                            |
| `case CASE_REST:` with an empty body                                  | a `switch`; a `default:` clause is never a hole    |
| `DECLARATORS = null` or `ANYTHING = ANYTHING`                         | a `var`/`let`/`const` list                         |
| `SEQ_EXPRS`                                                           | a comma sequence, `(EXPR, SEQ_EXPRS)`, never alone |

`const ANYTHING = config.limit` is different: one declarator with any name and this initializer, anywhere in the list.

A list can have several runs. What stands between them must occur in that order. Without a run at the start, the first
item must be the first in the source, and likewise at the end. So
`class K { ANYTHING; open() { STMT_LIST; } ANYTHING; close() { STMT_LIST; } ANYTHING; }` finds a class with `open`
somewhere before `close`. If several alignments fit, the leftmost counts.

```yaml
source_matches:
  - match: |
      const DECLARATORS_BEFORE = null,
        selectedLabels = new Map([["left", "Left"], ["right", "Right"]]),
        selectedReader = EXPR,
        DECLARATORS_AFTER = null;
    bindings: [selectedLabels, selectedReader]
```

### Strings

`STR_LITERAL_MATCHING_RE("^WidgetShell-[0-9]+$")` matches a string literal whose value fits the regular expression
([syntax](../selector_regex/SelectorRegex.lean)). It is not anchored unless you write `^` and `$`. Escape backslashes as
in a JavaScript string: `"\\d+"`.

### Contained strings and bindings

`AST_CONTAINS_STRING("Open details")` matches an expression that contains a string literal with exactly this value, at
any depth.

`AST_CONTAINS_BINDING(Entity)` matches code that reads or writes the binding of another entity, at any depth, also in
nested functions. A local variable of the same name does not count. As a statement in a block it stands for the whole
run of statements:

```yaml
source_matches:
  - match: |
      function isTranscriptionProvider(ANYTHING) {
        AST_CONTAINS_BINDING(transcriptionRegistry);
      }
    bindings: [isTranscriptionProvider]
```

The entity must resolve without this template, otherwise the selector is `invalid`.

# Binding renames: remaining work

Design (owner-picked): bindings carry identities. A presentation `d` maps them to display names and is consulted only where JavaScript exposes a spelling. A rename changes only `d`.

Current behavior: [README](../cli/README.md#renaming-bindings), [`Rename.lean`](../checker/Graph/Rename.lean). Below: what it still refuses.

Paths are relative to `devinfra/js/debundle/`.

## Opaque code

`RenameOperation.check` refuses (`opaque_name`) a binding that names a function or class when opaque code may give that name: an opaque statement can mean the binding (`opaqueMeans`), or a function or class body assigns an anonymous definition to it (`RenameFacts.namedInBody`; the body may lower opaque).

- Opaque statements name their functions `.fixed` (`initOpaque` in `corejs/Modules/ProgramLink.lean`, `initClosures` in `corejs/Runtime/FunctionOps.lean`). Their hoists carry spellings only; give them `DisplayKey`s to lift the first case.
- The second case needs the lowering to say which bodies are opaque, or the world protocol to carry display keys for definitions it names.

## Relaxations of the current checks

- Inline exports (`export const a`): print `const b = …; export { b as a }`. That needs an export-list unit without a source ordinal.
- Shorthand properties and patterns: print `{ a: b }`.
- Import bindings (`import { a }` → `import { a as b }`).

## Local and parameter bindings

The resolver assigns nested identifiers a file-local `Identifier.binder`.
[Lowering](../corejs/Lowering/Locals.lean) numbers the partition of those
sites by first occurrence within each original unit. A lexical cell key
includes the graph-wide source unit, canonical binder number and original
spelling. Reordering units therefore preserves the key, including for
deferred closures. Local inferred names and TDZ diagnostics expose the
spelling, never the internal key. A module class's inner binding uses the
outer declaration's display for its function name.

The display table and `restoreProgram` still support edits only to module
bindings. Nested spellings stay fixed. The rename checker asks the resolver
which lexical bindings surround each affected reference. It also checks
hoisted declarations against intervening scopes, distinguishing a bare
`var` from initialization or an iteration write.

The two synthetic runtime witnesses in
[`fixtures/binding_rename_witnesses/`](../cli/fixtures/binding_rename_witnesses/)
show concrete failures a new operation must prevent:

- `eval_before.mjs.txt` returns `7`; changing its parameter from `value` to
  `amount` while leaving `eval("value")` intact throws `ReferenceError`.
  Current lowering refuses direct `eval` because it resolves names from source
  spellings. It must remain a refusal unless an operation proves the target
  callable cannot execute direct eval, or evaluates it through binding
  identities.
- `reflection_before.mjs.txt` and `reflection_after.mjs.txt` show both a capture and
  source-text change. Renaming the outer `value` parameter to `other` captures
  the reference in `inner`'s `other` parameter (`7` becomes `4`). The rewrite
  also changes `make.toString()` and `inner.toString()`: the enclosing
  callable's source includes the nested body. The test executes these modules;
  it also shows that renaming a local that names an arrow changes its
  inferred `.name`, and that renaming a binding read in its TDZ changes the
  caught engine error message.

Before adding a local rename operation, land these proof and emitter contracts:

1. Extend the presentation to nested identities. Local keys currently carry
   their original spelling; a local edit would need to restore it from the
   checked output and consult the presentation for observable names and errors.
2. Emit edits from resolved declaration/reference sites, including parameters,
   destructuring, block and catch bindings, and class self-bindings. Reparse
   the output and verify every reference resolves to its original binding
   identity. Reject a requested name if it captures another binding or a
   global at any edited reference site. Staged readback already compares the
   partition of nested identifier sites into bindings, allowing binder ID
   renumbering after a split.
3. Preserve exposed observations explicitly. In particular, track
   the inferred `.name` of anonymous definitions named by the binding,
   and render caught TDZ diagnostics from binding identity. Preserve callable
   source identity, or prove that every affected callable is unobservable.
   Source visibility applies recursively: changing a nested binding changes
   the `toString()` text of its enclosing function even if the nested
   function itself never escapes.
4. Scope direct-eval refusals to the callable that can access the renamed
   binding. A future first subset may admit a closed, immediately-called
   function only if the checker proves that it and all nested callables do
   not escape or expose source, contain no direct eval or opaque step, infer
   no changed name, and cannot read an uninitialized binding. A parameter
   with a simple identifier pattern is a plausible starting shape. The
   current direct-eval gate, fixed local spellings, and source
   model need the same proof before admitting this subset.

Gate the first operation on checkable facts for each premise and a Lean
proof that the output preserves those observations.

## Risks

- Lean uses resolved identifier spans to rename bindings in copied callable text (`OutputCheck.Original.renderSlice`). The output checker compares the reread callable text with the planned edits before publication.
- An opaque unit's text changes while the world's code identity does not. The delegation premise (README § opaque units) covers the renamed text only because the binding's spelling is not exposed. The model passes cells by position.

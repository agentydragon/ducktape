# Binding renames: remaining work

Design (owner-picked): bindings carry identities. A presentation `d` maps them to display names and is consulted only where JavaScript exposes a spelling. A rename changes only `d`. Statements: [`PresentationDesign.lean`](../../x/corejs_research/CoreJSResearch/PresentationDesign.lean).

Current behavior: [README](../README.md#renaming-bindings), [`Rename.lean`](../Operations/Rename.lean). Below: what it still refuses.

Paths are relative to `devinfra/js/debundle/lean/`.

## Opaque code

`RenameOperation.check` refuses (`opaque-name`) a binding that names a function or class when opaque code may give that name: an opaque statement can mean the binding (`opaqueMeans`), or a function or class body assigns an anonymous definition to it (`RenameFacts.namedInBody`; the body may lower opaque).

- Opaque statements name their functions `.fixed` (`initOpaque`, `initClosures` in `CoreJS/Eval.lean`). Their hoists carry spellings only; give them `DisplayKey`s to lift the first case.
- The second case needs the lowering to say which bodies are opaque, or the world protocol to carry display keys for definitions it names.

## Relaxations of the current checks

- Inline exports (`export const a`): print `const b = …; export { b as a }`. That needs an export-list unit without a source ordinal.
- Shorthand properties and patterns: print `{ a: b }`.
- Capture: `to` may not appear as any resolved identifier in the module. Check per reference site instead (`Printable`).
- Import bindings (`import { a }` → `import { a as b }`).

## Local and parameter bindings

Local and parameter renames are not an emission-only extension of
`RenameOperation`. The current frontend already annotates nested identifiers
with an eslint-scope binding number (`Identifier.binder`), but
`FromESTree.localBinding` lowers them to their source spelling. The Operations
identity table and `restoreProgram` cover only module bindings. A local rename
therefore has no identity-bearing CoreJS environment or output check today.

The two synthetic runtime witnesses in
[`fixtures/binding_rename_witnesses/`](../fixtures/binding_rename_witnesses/)
show concrete failures a new operation must prevent:

- `eval_before.mjs` returns `7`; changing its parameter from `value` to
  `amount` while leaving `eval("value")` intact throws `ReferenceError`.
  Current lowering refuses direct `eval` because it resolves names from source
  spellings. It must remain a refusal unless an operation proves the target
  callable cannot execute direct eval, or evaluates it through binding
  identities.
- `reflection_before.mjs` and `reflection_after.mjs` show both a capture and
  source-text change. Renaming the outer `value` parameter to `other` captures
  the reference in `inner`'s `other` parameter (`7` becomes `4`). The rewrite
  also changes `make.toString()` and `inner.toString()`: the enclosing
  callable's source includes the nested body. The test executes these modules;
  it also shows that renaming a local that names an arrow changes its
  inferred `.name`, and that renaming a binding read in its TDZ changes the
  caught engine error message. It does not assert the current CLI's
  refusal/no-op behavior.

Before adding a local rename operation, land these proof and emitter contracts:

1. Give each source binding a stable identity derived from the authenticated
   module and unit plus its scope binding number. Carry that identity through
   lowering, lexical frames, closure capture, inferred function/class names,
   and TDZ errors. The evaluator must distinguish identity from display
   spelling; changing only a source edit is not a proof.
2. Emit edits from resolved declaration/reference sites, including parameters,
   destructuring, block and catch bindings, and class self-bindings. Reparse
   the output and verify every reference resolves to its original binding
   identity. Reject a requested name if it captures another binding or a
   global at any edited reference site; do not infer safety from a whole-file
   name collision check.
3. Preserve exposed observations explicitly. In particular, track
   `Function.prototype.name` for anonymous definitions named by the binding,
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
   current broad direct-eval gate, string-keyed local environment, and lack
   of source-visibility evidence do not establish these premises.

Add the first operation only after those premises are represented as
checkable facts and the Lean checker proves its output correspondence. A
display-only source rewrite or a blanket assumption that callers cannot
reflect is not a behavior-preserving rename.

## Risks

- Identifier rewriting inside copied callable text reparses the original source (`renamedIdentifiers`, `translation/print.mjs`). A wrong range is refused by the reparse check, not published.
- An opaque unit's text changes while the world's code identity does not. The delegation premise (README § opaque units) covers the renamed text only because the binding's spelling is not exposed. The model passes cells by position.

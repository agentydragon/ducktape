module

public import EsmSplit.CoreJS.Modules.LinkedInput
public import NativeJs.Parser

private def loadOrThrow (specifier : String) : IO ESTree.ModuleItem := do
  let source := "function load(ok) { if (ok) return import('" ++ specifier ++ "'); throw new Error(); }"
  let program ← IO.ofExcept (NativeJs.parse source)
  let #[node] := program.body | throw (IO.userError "expected one source unit")
  return node.item

public def main : IO Unit := do
  let original ← loadOrThrow "./dep.mjs"
  let moved ← loadOrThrow "../dep.mjs"
  let pair := fun emitted => CoreJS.LinkedInput.sameSiteSyntax original emitted "app.mjs" "lib/owner.mjs"
  unless pair moved do throw (IO.userError "rebased request lost its constructor site")
  -- Same constructor, same text, but the request now resolves to lib/dep.mjs.
  if pair original then throw (IO.userError "paired a site in a function that loads a different module")

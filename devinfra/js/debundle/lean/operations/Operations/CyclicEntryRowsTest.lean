module

import Operations.Graph
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Relink the files from disk. Read the row names from the linker result, independently
of the selector verdict and the file order passed to GraphInput. -/
public def main (args : List String) : IO Unit := do
  let [root, first] := args | throw (IO.userError "expected an output directory and first bare request")
  let entry := "mediated.mjs"
  let state := "main/state.mjs"
  let helpers := "main/helpers.mjs"
  let startup := "main/startup.mjs"
  let mut input : GraphInput := {}
  for name in [entry, startup, helpers, state] do
    let source ← IO.FS.readFile ((System.FilePath.mk root) / name)
    let parsed ← IO.ofExcept (NativeJs.resolveSource source)
    let file ← IO.ofExcept (GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))
    input ← IO.ofExcept (input.push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let linked ← IO.ofExcept (checkLink graph.installed)
  let (modules, names) ← match first with
    | "state" => pure ([helpers, state, startup, entry], ["seed", "lazy", "state", "read", "initial"])
    | "helpers" => pure ([state, helpers, startup, entry], ["state", "seed", "lazy", "read", "initial"])
    | _ => throw (IO.userError s!"unexpected first request: {first}")
  let actualModules := linked.linked.map fun (m, _) => m.name
  unless actualModules == modules do
    throw (IO.userError s!"expected linked modules {modules}, got {actualModules}")
  let rows := (unitsOf linked.linked).map fun row => match row.stmt with
    | .decl _ x _ => x
    | .funDecl f => f.name
    | _ => "<other>"
  unless rows == names do
    throw (IO.userError s!"expected linked rows {names}, got {rows}")

import EditorInit.Page
import EsmSplit.CoreJS.Run
import Operations.Discover
import Operations.Reference

/-! Synchronous initialization of one deployment, through the operations CLI's
parser, graph discovery, linker and evaluator. A declined request records the
source unit and its completed prefix on either side of a placement. -/

open Lean (Json)
open EsmSplit.ModuleFiles EsmSplit.Approaches.Operations CoreJS
open CoreJS.LinkedBehavior (linkState)

namespace EditorInit

def run (origin : String) (path : System.FilePath) : IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") work false [] []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  let original ← IO.ofExcept state.originalLink
  let link := original.link
  let mut s := linkState (page origin) [] link.ready
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  let mut count := 0
  let finish := fun (s : State (page origin)) (evaluated : Std.TreeMap String (Array Nat)) (count : Nat)
      (fields : List (String × Json)) => Json.mkObj (fields ++ [
        ("units", Lean.toJson count), ("output", Lean.toJson s.out), ("registrations", Lean.toJson s.world.state.events.calls),
        ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))])
  for unit in unitsOf link.linked do
    let place := state.parts.toList.find? fun p => p.base ≤ unit.id && unit.id < p.base + p.file.nodes.size
    let some part := place | throw (IO.userError s!"no source for scheduled unit {unit.id}")
    let ordinal := unit.id - part.base
    let where_ := [("module", Json.str part.file.name), ("ordinal", Lean.toJson ordinal)]
    match runUnit referenceFuel unit.env unit.id unit.stmt s with
    | .ok _ t =>
      s := t
      evaluated := evaluated.insert part.file.name ((evaluated.getD part.file.name #[]).push ordinal)
      count := count + 1
    | .unknown reason t => return finish t evaluated count ([("end", .str "unknown"), ("reason", .str reason)] ++ where_)
    | .throw v t => return finish t evaluated count ([("end", .str "throw"), ("reason", .str (showVal v))] ++ where_)
    | .fuel => return finish s evaluated count ([("end", .str "fuel")] ++ where_)
    | .violated promise => return finish s evaluated count ([("end", .str "violated"), ("promise", .str promise)] ++ where_)
  return finish s evaluated count [("end", .str "normal")]

end EditorInit

def main (args : List String) : IO UInt32 := do
  let (path, origin) ← match args with
    | [path, origin] => pure (path, origin)
    | [path] => pure (path, "http://127.0.0.1")
    | _ => throw (IO.userError "usage: editor_init_runner ENTRY.js [ORIGIN]")
  IO.println (← EditorInit.run origin path).compress
  return 0

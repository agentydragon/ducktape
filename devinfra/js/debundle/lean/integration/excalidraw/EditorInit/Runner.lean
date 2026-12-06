import EditorInit.Page
import EditorInit.Trace
import EsmSplit.CoreJS.Run
import Operations.Discover
import Operations.Reference

/-! Synchronous initialization of one deployment, through the operations CLI's
parser, graph discovery, linker and evaluator. A declined request records the
source unit and its completed prefix on either side of a placement. -/

open Lean (Json)
open EsmSplit.ModuleFiles EsmSplit.Approaches.Operations CoreJS

namespace EditorInit

def run (origin : String) (deployment : Deployment) (path : System.FilePath) : IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") work false [] []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  let original ← IO.ofExcept state.originalLink
  let link := original.link.forWorld (page origin deployment) []
  let units := unitsOf link.linked
  let location := fun (unit : LinkedUnit) => do
    let some part := state.parts.toList.find? (fun p => p.base ≤ unit.id && unit.id < p.base + p.file.nodes.size)
      | throw (IO.userError s!"no source for scheduled unit {unit.id}")
    return (part.file.name, unit.id - part.base)
  let (count, s, ending) ← match traceUnits referenceFuel 0 units link.ready with
    | .normal count s =>
      if s.world.state.randomConsumed == deployment.random.size then
        pure (count, s, [("end", Json.str "normal")])
      else
        pure (count, s, [("end", Json.str "unknown"), ("reason", Json.str "unused Math.random deployment inputs")])
    | .stopped count s unit stop => do
      let (name, ordinal) ← location unit
      let fields := match stop with
        | .unknown reason => [("end", Json.str "unknown"), ("reason", Json.str reason)]
        | .threw v => [("end", Json.str "throw"), ("reason", Json.str (showVal v))]
        | .fuel => [("end", Json.str "fuel")]
        | .violated promise => [("end", Json.str "violated"), ("promise", Json.str promise)]
      pure (count, s, fields ++ [("module", Json.str name), ("ordinal", Lean.toJson ordinal)])
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  for unit in units.take count do
    let (name, ordinal) ← location unit
    evaluated := evaluated.insert name ((evaluated.getD name #[]).push ordinal)
  return Json.mkObj (ending ++ [("units", Lean.toJson count), ("output", Lean.toJson s.out),
    ("imports", Lean.toJson s.world.state.imports),
    ("registrations", Lean.toJson s.world.state.events.calls),
    ("randomConsumed", Lean.toJson s.world.state.randomConsumed),
    ("messageChannels", Json.mkObj [
      ("created", Lean.toJson (Channels.count s.world.state.channels)),
      ("startedPorts", Lean.toJson (Channels.started s.world.state.channels))]),
    ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))])

end EditorInit

def main (args : List String) : IO UInt32 := do
  let (path, origin, inputs) ← match args with
    | [path, origin, inputs] => pure (path, origin, some inputs)
    | [path, origin] => pure (path, origin, none)
    | [path] => pure (path, "http://127.0.0.1", none)
    | _ => throw (IO.userError "usage: editor_init_runner ENTRY.js [ORIGIN [DEPLOYMENT.json]]")
  let deployment ← match inputs with
    | some file => IO.ofExcept (EditorInit.Deployment.parse (← IO.FS.readFile file))
    | none => pure {}
  IO.println (← EditorInit.run origin deployment path).compress
  return 0

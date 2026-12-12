module

public import EditorInit.RegistrationProbe
public import EditorInit.Page
public import EsmSplit.CoreJS.Run
public import Operations.Deployment
public import Operations.Discover
public import Operations.GraphTrace
public import Operations.Reference

public section


/-! Trace small page fixtures for input consumption and registration tests.
Operations checks publication independently. -/

open Lean (Json)
open EsmSplit.ModuleFiles EsmSplit.Approaches.Operations CoreJS

namespace EditorInit

private def traceGraph (state : GraphState) (origin : String) (replay : StartupReplay) : IO Json := do
  let world := page origin replay
  let original ← IO.ofExcept state.originalLink
  let link := original.link.forWorld world []
  let units := unitsOf link.linked
  let traced := traceUnits referenceFuel 0 units link.ready
  let report ← IO.ofExcept (state.reportTrace units traced)
  let incomplete := fun reason => [("end", Json.str "unknown"), ("reason", Json.str reason)]
  let (s, ending) ← match traced with
    | .normal _ s =>
      let fields := match replay.checkConsumed s.world.state.input with
        | .ok () => [("end", Json.str "normal")]
        | .error why => incomplete why
      pure (s, fields)
    | .stopped _ s _ stop => do
      let fields := match stop with
        | .unknown reason => incomplete reason.message
        | .threw v => [("end", Json.str "throw"), ("reason", Json.str (showVal v))]
        | .fuel => [("end", Json.str "fuel")]
        | .violated promise => [("end", Json.str "violated"), ("promise", Json.str promise)]
      let some failed := report.failed | throw (IO.userError "trace omitted its failing source unit")
      pure (s, fields ++ [("module", Json.str failed.module), ("ordinal", Lean.toJson failed.ordinal.toNat)] ++
        failed.templatePart.toList.map (fun n => ("templatePart", Lean.toJson n)))
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  for unit in report.completed do
    if unit.templatePart.isSome then continue
    let ordinal := unit.ordinal.toNat
    evaluated := evaluated.insert unit.module ((evaluated.getD unit.module #[]).push ordinal)
  return Json.mkObj (ending ++ [
    ("calls", Lean.toJson s.world.state.calls),
    ("nowConsumed", Lean.toJson s.world.state.input.nowConsumed),
    ("randomConsumed", Lean.toJson s.world.state.input.randomConsumed),
    ("units", Lean.toJson report.count),
    ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))])

def run (origin : String) (replay : StartupReplay) (path : System.FilePath)
    (registrationSlot : Option String := none) :
    IO Json := do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") false []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  if let some slot := registrationSlot then return ← Registration.probe origin slot state
  traceGraph state origin replay

end EditorInit

def main (args : List String) : IO UInt32 := do
  if let ["--probe-registration", base, slot, entry] := args then
    IO.println (← EditorInit.run base {} entry (some slot)).compress
    return 0
  let (path, origin, inputs) ← match args with
    | [path, origin, inputs] => pure (path, origin, some inputs)
    | [path, origin] => pure (path, origin, none)
    | [path] => pure (path, "http://127.0.0.1", none)
    | _ => throw (IO.userError "usage: editor_init_runner ENTRY.js [ORIGIN [INPUTS.json]]")
  let replay ← match inputs with
    | some file => IO.ofExcept (Json.parse (← IO.FS.readFile file) >>= StartupReplay.parse)
    | none => pure {}
  IO.println (← EditorInit.run origin replay path).compress
  return 0

end

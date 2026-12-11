import EditorInit.RegistrationProbe
import EditorInit.Page
import EsmSplit.CoreJS.Runtime.Web.MessageChannels
import EsmSplit.CoreJS.Run
import Operations.Deployment
import Operations.Discover
import Operations.GraphTrace
import Operations.Reference

/-! Synchronous initialization of one deployment, through the operations CLI's
parser, graph discovery, linker and evaluator. A declined request records the
source unit and its completed prefix on either side of a placement. -/

open Lean (Json)
open EsmSplit.ModuleFiles EsmSplit.Approaches.Operations CoreJS

namespace EditorInit

/-- The synchronous observations shared by the two replays. Unit ownership and
declaration locations are deliberately layout-specific and reported separately. -/
private def observations {world : World} (s : State world) (state : ReplayWindowState)
    (replay : StartupReplay) (config : Startup.Config) : List (String × Json) :=
  let deployment : Deployment := {toStartupReplay := replay}
  [("output", Lean.toJson s.out),
    ("reactRoot", Json.mkObj [
      ("containerObject", Lean.toJson (ReactRoot.containerObject deployment state.toWindow)),
      ("rootListening", Lean.toJson (ReactRoot.listening deployment state.toWindow "root")),
      ("documentListening", Lean.toJson (ReactRoot.listening deployment state.toWindow "document"))]),
    ("queuedMicrotasks", Lean.toJson state.microtasks.size),
    ("canvas2d", Lean.toJson state.dom.canvasImage.contexts),
    ("imageSources", Lean.toJson state.dom.canvasImage.images),
    ("imports", Lean.toJson state.imports),
    ("calls", Lean.toJson state.calls),
    ("registrations", Lean.toJson state.events.calls),
    ("removals", Lean.toJson state.events.removals),
    ("listenerArguments", Lean.toJson state.events.arguments),
    ("nowConsumed", Lean.toJson state.input.nowConsumed),
    ("randomConsumed", Lean.toJson state.input.randomConsumed),
    ("arraySortsConsumed", Lean.toJson state.input.arraySortsConsumed),
    ("messageChannels", Json.mkObj [
      ("created", Lean.toJson (MessageChannels.count state.channels)),
      ("startedPorts", Lean.toJson (MessageChannels.started state.channels))])] ++
    config.performance.toList.map (fun _ => ("performanceNowConsumed", Lean.toJson state.performanceNowConsumed))

private def traceGraph (state : GraphState) (world : World) (view : world.σ → ReplayWindowState)
    (replay : StartupReplay) (config : Startup.Config) : IO Json := do
  let original ← IO.ofExcept state.originalLink
  let link := original.link.forWorld world []
  let units := unitsOf link.linked
  let traced := traceUnits referenceFuel 0 units link.ready
  let report ← IO.ofExcept (state.reportTrace units traced)
  let incomplete := fun reason => [("end", Json.str "unknown"), ("reason", Json.str reason)]
  let (s, ending) ← match traced with
    | .normal _ s =>
      let state := view s.world.state
      let checked := do
        replay.checkConsumed state.input
        config.checkPerformance state.toWindow
      let fields := match checked with
        | .ok () => [("end", Json.str "normal")]
        | .error why => incomplete why
      pure (s, fields)
    | .stopped _ s _ stop => do
      let fields := match stop with
        | .unknown reason => incomplete reason
        | .threw v => [("end", Json.str "throw"), ("reason", Json.str (showVal v))]
        | .fuel => [("end", Json.str "fuel")]
        | .violated promise => [("end", Json.str "violated"), ("promise", Json.str promise)]
      let some failed := report.failed | throw (IO.userError "trace omitted its failing source unit")
      pure (s, fields ++ [("module", Json.str failed.module), ("ordinal", Lean.toJson failed.ordinal.toNat)] ++
        failed.templatePart.toList.map (fun n => ("templatePart", Lean.toJson n)))
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  let mut declarations : Std.TreeMap String (List (String × Json)) := {}
  for unit in report.completed do
    if unit.templatePart.isSome then continue
    let ordinal := unit.ordinal.toNat
    declarations := declarations.insert unit.module
      ((toString ordinal, Lean.toJson unit.declarations) :: declarations.getD unit.module [])
    evaluated := evaluated.insert unit.module ((evaluated.getD unit.module #[]).push ordinal)
  let json := Json.mkObj (ending ++ observations s (view s.world.state) replay config ++ [
    ("units", Lean.toJson report.count),
    ("declarations", Json.mkObj (declarations.toList.map fun (name, entries) => (name, Json.mkObj entries))),
    ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))])
  return json

def run (origin : String) (deployment : Deployment) (path : System.FilePath)
    (registrationSlot : Option String := none) (configured : Option WindowDeployment := none) :
    IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") work false []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  if let some slot := registrationSlot then return ← Registration.probe origin slot state
  if let some configured := configured then
    let world := (HostPromise.premisesFor promises).specialize configured.world
    traceGraph state world id configured.replay configured.startup
  else traceGraph state (page origin deployment) id deployment.toStartupReplay (pageConfig deployment)

end EditorInit

def main (args : List String) : IO UInt32 := do
  if let ["--probe-registration", base, slot, entry] := args then
    IO.println (← EditorInit.run base {} entry (some slot)).compress
    return 0
  if let ["--deployment", inputs, path] := args then
    let json ← IO.ofExcept (Json.parse (← IO.FS.readFile inputs))
    let configured ← IO.ofExcept (WindowDeployment.parse json)
    IO.println (← EditorInit.run "" {} path (configured := some configured)).compress
    return 0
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

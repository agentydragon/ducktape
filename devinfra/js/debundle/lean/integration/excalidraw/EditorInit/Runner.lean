import EditorInit.Certificate
import EditorInit.RegistrationProbe
import EditorInit.Page
import EsmSplit.CoreJS.MessageChannels
import EsmSplit.CoreJS.Run
import Operations.Discover
import Operations.GraphTrace
import Operations.Main
import Operations.Reference

/-! Synchronous initialization of one deployment, through the operations CLI's
parser, graph discovery, linker and evaluator. A declined request records the
source unit and its completed prefix on either side of a placement. -/

open Lean (Json)
open EsmSplit.ModuleFiles EsmSplit.Approaches.Operations CoreJS
open CoreJS.LinkedBehavior (CheckedLink)

namespace EditorInit

private def CompletedTrace (baseline : Program) (world : World) : Prop :=
  ∃ (final : State world) (link : CheckedLink baseline world []) (count : Nat),
    traceUnits referenceFuel 0 (unitsOf link.linked) link.ready = .normal count final

private def traceGraph (origin : String) (deployment : Deployment) (state : GraphState) :
    IO (List (String × Json) × Except (List (String × Json)) (PLift (CompletedTrace state.installed (page origin deployment)))) := do
  let world := page origin deployment
  let original ← IO.ofExcept state.originalLink
  let link := original.link.forWorld world []
  let units := unitsOf link.linked
  let traced := traceUnits referenceFuel 0 units link.ready
  let report ← IO.ofExcept (state.reportTrace units traced)
  let incomplete (s : State world) (fields : List (String × Json)) :
      State world × List (String × Json) × Except (List (String × Json)) (PLift (CompletedTrace state.installed world)) :=
    (s, fields, .error fields)
  let (s, ending, completion) ← match trace : traced with
    | .normal count s =>
      if s.world.state.nowConsumed != deployment.now.size then
        pure (incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused Date.now deployment inputs")])
      else if s.world.state.arraySortsConsumed != deployment.arraySorts.size then
        pure (incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused Array.sort deployment inputs")])
      else if s.world.state.randomConsumed != deployment.random.size then
        pure (incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused Math.random deployment inputs")])
      else
        pure (s, [("end", Json.str "normal")], .ok ⟨⟨s, link, count, trace⟩⟩)
    | .stopped _ s _ stop => do
      let fields := match stop with
        | .unknown reason => [("end", Json.str "unknown"), ("reason", Json.str reason)]
        | .threw v => [("end", Json.str "throw"), ("reason", Json.str (showVal v))]
        | .fuel => [("end", Json.str "fuel")]
        | .violated promise => [("end", Json.str "violated"), ("promise", Json.str promise)]
      let some failed := report.failed | throw (IO.userError "trace omitted its failing source unit")
      pure (incomplete s (fields ++ [("module", Json.str failed.module),
        ("ordinal", Lean.toJson failed.ordinal.toNat)] ++ failed.templatePart.toList.map (fun n => ("templatePart", Lean.toJson n))))
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  let mut declarations : Std.TreeMap String (List (String × Json)) := {}
  for unit in report.completed do
    if unit.templatePart.isSome then continue
    let ordinal := unit.ordinal.toNat
    declarations := declarations.insert unit.module
      ((toString ordinal, Lean.toJson unit.declarations) :: declarations.getD unit.module [])
    evaluated := evaluated.insert unit.module ((evaluated.getD unit.module #[]).push ordinal)
  return (ending ++ [("units", Lean.toJson report.count), ("output", Lean.toJson s.out),
    ("reactRoot", Json.mkObj [
      ("containerObject", Lean.toJson (s.world.state.reactRoot.rootContainer.any fun (_, callable) => !callable)),
      ("rootListening", Lean.toJson (s.world.state.reactRoot.rootListening == some (.bool true))),
      ("documentListening", Lean.toJson (s.world.state.reactRoot.documentListening == some (.bool true)))]),
    ("queuedMicrotasks", Lean.toJson s.world.state.microtasks.size),
    ("canvas2d", Lean.toJson s.world.state.dom.canvasImage.contexts),
    ("imageSources", Lean.toJson s.world.state.dom.canvasImage.images),
    ("imports", Lean.toJson s.world.state.imports),
    ("calls", Lean.toJson s.world.state.calls),
    ("registrations", Lean.toJson s.world.state.events.calls),
    ("removals", Lean.toJson s.world.state.events.removals),
    ("listenerArguments", Lean.toJson s.world.state.events.arguments),
    ("nowConsumed", Lean.toJson s.world.state.nowConsumed),
    ("randomConsumed", Lean.toJson s.world.state.randomConsumed),
    ("declarations", Json.mkObj (declarations.toList.map fun (name, entries) => (name, Json.mkObj entries))),
    ("messageChannels", Json.mkObj [
      ("created", Lean.toJson (MessageChannels.count s.world.state.channels)),
      ("startedPorts", Lean.toJson (MessageChannels.started s.world.state.channels))]),
    ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))], completion)

def run (origin : String) (deployment : Deployment) (path : System.FilePath)
    (registrationSlot : Option String := none) : IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") work false [] []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  if let some slot := registrationSlot then return ← Registration.probe origin slot state
  return Json.mkObj (← traceGraph origin deployment state).1

private def certifyStartup (origin : String) (deployment : Deployment) (state : GraphState) :
    IO (StartupEvidence state (page origin deployment)) := do
  let checked ← IO.ofExcept (startupCertificate state promises (page_satisfies origin deployment))
  let (report, completion) ← traceGraph origin deployment state
  match completion with
  | .error fields =>
    throw (IO.userError s!"startup did not certify normal completion: {(Json.mkObj fields).compress}")
  | .ok completed => do
    let normal : ∃ final, SynchronousStartup (page origin deployment) state.installed state.layout.installed final := by
      obtain ⟨final, link, count, trace⟩ := completed.down
      obtain ⟨ends, noUnknown⟩ := certified_normal_of_trace state.layout.holds checked.admitted link trace
      refine ⟨final, ⟨?_, ends, noUnknown⟩⟩
      exact ⟨referenceFuel, traceProgram_normal link trace, by intro h; cases h⟩
    return { installed := checked.installed, report, normal }

/-- Require normal completion in this deployment's page world before the
Operations CLI can publish the checked layout. -/
def withOperations (origin : String) (deployment : Deployment) (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args (some { world := page origin deployment, certify := certifyStartup origin deployment })

end EditorInit

def main (args : List String) : IO UInt32 := do
  if let ["--probe-registration", base, slot, entry] := args then
    IO.println (← EditorInit.run base {} entry (some slot)).compress
    return 0
  if let "--check-authored" :: origin :: inputs :: operations := args then
    let deployment ← IO.ofExcept (EditorInit.Deployment.parse (← IO.FS.readFile inputs))
    let code ← EditorInit.withOperations origin deployment operations
    (← IO.getStdout).flush
    IO.Process.exit code.toUInt8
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

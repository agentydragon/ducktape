import EditorInit.Certificate
import EditorInit.RegistrationProbe
import EditorInit.Page
import EsmSplit.CoreJS.IntrinsicInitializer
import EsmSplit.CoreJS.Runtime.Web.MessageChannels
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

namespace EditorInit

/-- The reported claim has exactly the scope of the certificate theorem. -/
private def normalEvidence {world : World} {candidate : Program} {display : Display} {final : State world}
    (_ : Ends world display candidate (.ok () final) ∧
      ∀ n why s, runProgram world display n candidate ≠ .unknown why s) : String × Json :=
  ("candidateCertifiedNormal", .bool true)

/-- The synchronous observations shared by the two replays. Unit ownership and
declaration locations are deliberately layout-specific and reported separately. -/
private def observations (origin : String) (deployment : Deployment) (s : State (page origin deployment)) :
    List (String × Json) :=
  [("output", Lean.toJson s.out),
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
    ("performanceNowConsumed", Lean.toJson s.world.state.performanceNowConsumed),
    ("randomConsumed", Lean.toJson s.world.state.randomConsumed),
    ("arraySortsConsumed", Lean.toJson s.world.state.arraySortsConsumed),
    ("messageChannels", Json.mkObj [
      ("created", Lean.toJson (MessageChannels.count s.world.state.channels)),
      ("startedPorts", Lean.toJson (MessageChannels.started s.world.state.channels))])]

private def traceGraph (origin : String) (deployment : Deployment) (state : GraphState)
    (checkCertificate := false) : IO (Json × Option (PLift (StartupCompletes state.promises state.installed))) := do
  let world := page origin deployment
  let certificate ← if checkCertificate then do
    let ⟨admitted⟩ ← IO.ofExcept (pageEvidence origin deployment)
    some <$> IO.ofExcept (startupCertificate state promises admitted)
  else pure none
  let original ← IO.ofExcept state.originalLink
  let link := original.link.forWorld world []
  let units := unitsOf link.linked
  let step := CollectionKind.replayStep (referenceFuel - 4) (nativeCollectionAt? origin deployment)
  let ⟨traced, originalSites, ⟨originalRun⟩⟩ ← if checkCertificate then
      IO.ofExcept (replayUnits referenceFuel step 0 units link.ready #[])
    else pure ⟨traceUnits referenceFuel 0 units link.ready, #[], ⟨rfl⟩⟩
  let report ← IO.ofExcept (state.reportTrace units traced)
  -- Diagnostic runs report a prefix. A request for a certificate may publish
  -- only on the path that constructs normalEvidence below.
  let incomplete (s : State world) (fields : List (String × Json)) :
      IO (State world × List (String × Json) × Option (PLift (StartupCompletes state.promises state.installed))) := do
    if checkCertificate then
      throw (IO.userError s!"startup did not certify normal completion: {(Json.mkObj fields).compress}")
    pure (s, fields, none)
  let (s, ending, startup) ← match trace : traced with
    | .normal _ s =>
      if checkCertificate && !s.world.state.mutationObservers.observations.isEmpty then
        incomplete s [("end", Json.str "unknown"),
          ("reason", Json.str "MutationObserver delivery outside startup certification")]
      else if s.world.state.nowConsumed != deployment.now.size then
        incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused Date.now deployment inputs")]
      else if s.world.state.performanceNowConsumed != (deployment.performance.map (·.now.size)).getD 0 then
        incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused performance.now deployment inputs")]
      else if s.world.state.arraySortsConsumed != deployment.arraySorts.size then
        incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused Array.sort deployment inputs")]
      else if s.world.state.randomConsumed == deployment.random.size then do
        let mut evidence := []
        let mut startup := none
        if let some checked := certificate then
          let candidate ← IO.ofExcept (CoreJS.LinkedBehavior.checkLink checked.candidate)
          let split := candidate.forWorld world []
          let ⟨replay, candidateSites, _⟩ ← IO.ofExcept
            (replayUnits referenceFuel step 0 (unitsOf split.linked) split.ready #[])
          match replay with
          | .stopped _ _ unit _ => throw (IO.userError s!"candidate startup did not finish at unit {unit.id}")
          | .normal _ final =>
            unless final.world.state.mutationObservers.observations.isEmpty do
              throw (IO.userError "candidate startup requires MutationObserver delivery")
            let expected := observations origin deployment s
            let actual := observations origin deployment final
            for ((key, a), (_, b)) in expected.zip actual do
              unless a == b do throw (IO.userError s!"candidate startup differs from original: {key}")
            let describe := fun (sites : Array (Nat × Nat × String)) => sites.mapM fun (position, id, binding) => do
              let source ← state.locateUnitSource (GraphUnitId.ofNat id)
              return Json.mkObj [("position", Lean.toJson position), ("module", Lean.toJson source.module),
                ("ordinal", Lean.toJson source.ordinal.toNat), ("constructor", Lean.toJson binding)]
            let left ← IO.ofExcept (describe originalSites)
            let right ← IO.ofExcept (describe candidateSites)
            startup := some ⟨⟨world, referenceFuel, s, checked.admitted,
              traceProgram_normal link (originalRun.trans trace)⟩⟩
            evidence := [normalEvidence (certified_normal_of_trace checked.holds checked.admitted link (originalRun.trans trace)),
              ("collectionSites", Json.mkObj [("original", .arr left), ("candidate", .arr right)]),
              ("candidateReplayMatched", .bool true)]
        pure (s, ("end", Json.str "normal") :: evidence, startup)
      else
        incomplete s [("end", Json.str "unknown"), ("reason", Json.str "unused Math.random deployment inputs")]
    | .stopped _ s _ stop => do
      let fields := match stop with
        | .unknown reason => [("end", Json.str "unknown"), ("reason", Json.str reason)]
        | .threw v => [("end", Json.str "throw"), ("reason", Json.str (showVal v))]
        | .fuel => [("end", Json.str "fuel")]
        | .violated promise => [("end", Json.str "violated"), ("promise", Json.str promise)]
      let some failed := report.failed | throw (IO.userError "trace omitted its failing source unit")
      incomplete s (fields ++ [("module", Json.str failed.module),
        ("ordinal", Lean.toJson failed.ordinal.toNat)] ++ failed.templatePart.toList.map (fun n => ("templatePart", Lean.toJson n)))
  let mut evaluated : Std.TreeMap String (Array Nat) := {}
  let mut declarations : Std.TreeMap String (List (String × Json)) := {}
  for unit in report.completed do
    if unit.templatePart.isSome then continue
    let ordinal := unit.ordinal.toNat
    declarations := declarations.insert unit.module
      ((toString ordinal, Lean.toJson unit.declarations) :: declarations.getD unit.module [])
    evaluated := evaluated.insert unit.module ((evaluated.getD unit.module #[]).push ordinal)
  let json := Json.mkObj (ending ++ observations origin deployment s ++ [
    ("units", Lean.toJson report.count),
    ("declarations", Json.mkObj (declarations.toList.map fun (name, entries) => (name, Json.mkObj entries))),
    ("evaluated", Json.mkObj (evaluated.toList.map fun (m, ords) => (m, Lean.toJson ords)))])
  return (json, startup)

def run (origin : String) (deployment : Deployment) (path : System.FilePath)
    (registrationSlot : Option String := none) : IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an entry module path")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let files ← discover entry (← IO.ofExcept entry.dependencies) (path.parent.getD ".") work false []
    (HostPromise.importMetaAbsentKeys promises)
  let state ← IO.ofExcept (GraphState.init promises name files)
  if let some slot := registrationSlot then return ← Registration.probe origin slot state
  return (← traceGraph origin deployment state).1

/-- Observe the baseline of the actual authored CLI invocation. The observation
is included in its verdict only once the independently read output has passed
the CLI's existing identity check and been published. -/
def withOperations (origin : String) (deployment : Deployment) (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args (some fun state => do
    let (json, some startup) ← traceGraph origin deployment state true |
      throw (IO.userError "startup completion certificate missing")
    return (json, startup))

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

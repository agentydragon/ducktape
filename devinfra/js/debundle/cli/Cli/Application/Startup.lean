module

import Checker.ExecutionBudget
public import Cli.Args
public import Cli.Reporting.Guarantee
public import Checker.Deployment.Basic
public import Checker.Deployment.Request
public import Checker.Graph.Trace
public import Checker.PreviewReceipt
public import Checker.Deployment.Startup
public import Checker.Startup.Transfer
public import Checker.Graph
public import Checker.FreshGlobal
public import Checker.Move
public import Checker.NodeVm
public import Checker.Reference
public import Checker.Registration.Config

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open CoreJS.LinkedBehavior (Strength)

namespace Debundle.Cli

/-- Record a refused operation in `refusal` before failing. -/
def ofLog (refusal : IO.Ref (Option LogRefusal)) (finding : String → Json → IO Unit := fun _ _ => pure ()) :
    Except LogRefusal α → IO α
  | .ok value => pure value
  | .error refused => do
    refusal.set (some refused)
    finding "refusal" (Json.mkObj [("reason", .str refused.refusal.reason)])
    throw (IO.userError (toString refused))

/-- Linked unit ids: a move's units are ordinals of the original file of its source module. -/
private def _root_.Debundle.Checker.GraphState.unitIds (state : GraphState) : MoveOperation → List Nat := Id.run do
  let mut owners : Std.HashMap String GraphUnitId := {}
  for part in state.parts do
    for m in part.modules do
      unless owners.contains m.name do owners := owners.insert m.name part.base
  return fun move =>
    match owners[move.source]? with
    | some base => move.units.map fun unit =>
        (GraphUnitId.forOrdinal base (FileUnitOrdinal.ofNat unit)).toNat
    | none => []

private def _root_.Debundle.Checker.GraphState.locate (state : GraphState) (id : Nat) : Option ReferenceLocation :=
  (state.locateUnit (GraphUnitId.ofNat id)).map fun (source, ordinal) =>
    ⟨source, ordinal.toNat, unitRange state.nodes id⟩

def _root_.Debundle.Checker.Deployment.profile : Deployment → CoreJS.HostProfile
  | .standalone => .standaloneECMAScript
  | _ => .openWorldReferences

@[expose] def _root_.Debundle.Checker.Deployment.world (d : Deployment) (ps : List CoreJS.HostPromise) : CoreJS.World :=
  match d with
  | .window d => d.world
  | .nodeVm observations => nodeVmWorld ps observations
  | .nodeNativeSource observations => observations.world (referenceWorld [])
  | .reference errorRealm allowCompilation keys absent =>
    let base := referenceWorld ps errorRealm allowCompilation
    if keys.isEmpty && absent.isEmpty then base
    else FreshGlobal.without (FreshGlobal.world base keys) absent
  | .standalone =>
    let base := referenceWorld []
    -- Observe the intrinsic, never the mutable global binding. Writes to the
    -- host function stop; the prototype itself is an ordinary heap object.
    { base with hostRef := fun ref state =>
        match ref with
        | .property CoreJS.IntrinsicName.array "isArray" => some (.identity CoreJS.Array.isArrayHandle, state)
        | .property CoreJS.IntrinsicName.array "prototype" => some (.identity CoreJS.Array.prototypeHandle, state)
        | _ => base.hostRef ref state }

def _root_.Debundle.Checker.Deployment.json? : Deployment → Option Json
  | .reference .. => none
  | .standalone => some standaloneJson
  | .nodeNativeSource observations => some (nodeJson observations false)
  | .nodeVm observations => some (nodeJson observations true)
  | .window d => some d.json

def _root_.Debundle.Checker.Deployment.startup? : Deployment → Option WindowDeployment
  | .window d => if d.checkStartup then some d else none
  | _ => none

theorem _root_.Debundle.Checker.Deployment.startup_eq_window {deployment : Deployment} {d : WindowDeployment}
    (selected : deployment.startup? = some d) : deployment = .window d := by
  cases deployment with
  | window configured =>
    cases check : configured.checkStartup with
    | false => simp [Deployment.startup?, check] at selected
    | true =>
      have same : configured = d := Option.some.inj (by simpa [Deployment.startup?, check] using selected)
      subst d
      rfl
  | reference errorRealm allowCompilation freshGlobals absentGlobals =>
    simp [Deployment.startup?] at selected
  | standalone => simp [Deployment.startup?] at selected
  | nodeNativeSource observations => simp [Deployment.startup?] at selected
  | nodeVm observations => simp [Deployment.startup?] at selected

/-- Inputs that determine the startup and publication claims. -/
structure CheckContext where
  goal : PublicationGoal
  deployment : Deployment
  callback : Option RegistrationConfig.Config
  authored : Bool
  expected : Option (List Nat)

structure ReportSink extends CheckContext where
  budgetMs : UInt32
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none
  reportExchanges : Bool
  /-- Machine-readable findings stream independently of the final stdout verdict. -/
  finding : String → Json → IO Unit := fun _ _ => pure ()

def ReportSink.emitFinding (sink : ReportSink) (kind : String) (claims : Json) : IO Unit :=
  sink.finding kind claims

/-- An explicit exchange report can use a weaker proof to explain a failed
equivalence check. Otherwise only the final all-outcomes proof is useful. -/
def ReportSink.exactFinal (sink : ReportSink) : Bool :=
  sink.goal == .equivalence && !sink.reportExchanges

private def CheckContext.worldName (context : CheckContext) : String :=
  if context.callback.isSome then "callback-registration"
  else if context.deployment.json?.isSome then "deployment" else "reference"

def CheckContext.normalStartup (context : CheckContext) : Json :=
  Json.mkObj [("world", .str context.worldName), ("end", .str "normal"), ("candidateCertifiedNormal", .bool true)]

/-- Classify the saved route before admission. A placement level alone
does not establish either a normal startup or an all-budget checkpoint. -/
private def proofEvidence {ps p q} : MoveProof ps p q → String
  | .ordered _ => "ordered-links"
  | .certified _ | .behavioral (.machine _) | .behavioral (.conditional ..) => "checkpoint-family"
  | .initial _ => "identity"
  | .behavioral (.observation ..) => "observation"

private def proofRoute {ps p q} : MoveProof ps p q → String
  | .ordered _ => "ordered"
  | .certified _ => "machine"
  | .behavioral (.machine _) => "exchange-machine"
  | .behavioral (.conditional ..) => "conditional-exchange"
  | .behavioral (.observation ..) => "exchange-script"
  | .initial _ => "initial"

/-- AST-only clients need just the reference result. Retain the original
probe links for the one remaining check at physical publication. -/
structure StartupReport (context : CheckContext) {ps before after}
    (proof : MoveProof ps before after) (claim : Prop) where
  matched : context.goal.skipStartup = false → claim
  forFiles : Thunk (Except String (PLift (context.goal.skipStartup = false →
    MachineFamily.CheckedFor (CoreJS.HostPromise.Worlds ps) before after)))
  preview : Thunk (Option (PreviewProof (CoreJS.HostPromise.Worlds ps) before after proof.strength))

/-- Classify only a failed strict-source check. Source completion and
world admission take precedence over the layout proof, as in strictSource. -/
private def sourceBlocker {ps p d w} (run : ReferenceRun ps p d w referenceFuel) : String :=
  match run.ending with
  | .normal => if run.certificate.isOk then "schedule-proof" else "world-admission"
  | .budget => "reference-timeout"
  | .threw .. => "source-throw"
  | .stopped stop .. | .drain stop =>
    match stop with
    | .unknown (.model _) => "missing-semantics"
    | .unknown (.world _) | .unknown (.unansweredHostRef _) => "reference-world"
    | .fuel => "machine-fuel"
    | .violated _ => "promise-violated"
    | .engineError _ => "engine-error"

private def ReportSink.failStartup (sink : ReportSink) (blocker reason : String) : IO α := do
  sink.report.modify fun current => current.map fun r => { r with startupBlocker := some blocker }
  sink.emitFinding "startup-refusal" (Json.mkObj [
    ("blocker", .str blocker), ("reason", .str reason)])
  throw (IO.userError reason)

private def ReportSink.checkRun {ps before after w} (sink : ReportSink) (display : CoreJS.Display)
    (proof : MoveProof ps before after)
    (original : CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe [])
    (run : ReferenceRun ps before display w referenceFuel)
    (candidate : Except String (CoreJS.LinkedBehavior.CheckedLink after CoreJS.World.probe []))
    (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none)
    (registration : Option { host : RegistrationConfig.Host before // sink.callback = some host.config } := none) :
    IO (StartupReport sink.toCheckContext proof (StartupAt ps before after display w referenceFuel)) := do
  let strength := proof.strength
  if sink.callback.isSome && registration.isNone then
    throw (IO.userError "callback registration requires a checked graph")
  let report := guaranteeReport run strength locate ids levels sink.toCheckContext.worldName (proofRoute proof) (proofEvidence proof)
  sink.report.set (some { report with
    allOutcomesFailure := if sink.goal.skipStartup && !sink.reportExchanges then none else allOutcomesFailure.map Thunk.get })
  sink.emitFinding "proof" (Json.mkObj [
    ("guarantee", .str strength.label), ("route", .str (proofRoute proof))])
  if preview : sink.goal.skipStartup then
    return ⟨by simp [preview], Thunk.mk fun _ => .ok ⟨by simp [preview]⟩, Thunk.mk fun _ => do
      let installed ← candidate.toOption
      (CheckedSchedule.mk ⟨original, installed⟩ proof).preview?⟩
  -- A stopped execution is a startup failure at every proof strength.
  -- Report the unsupported operation even when the layout is also too weak.
  let ⟨completed, exactProof⟩ ← match run.strictSource strength with
    | .error why => sink.failStartup (sourceBlocker run) why
    | .ok result => pure result
  -- A conditional exchange can run its prefix; bound that work too.
  let installed ← IO.ofExcept candidate
  let layout : CheckedSchedule ps before after := ⟨⟨original, installed⟩, proof⟩
  let transfer ← withinBudget (α := Except (String × String)
    (StartupReport sink.toCheckContext proof (StartupAt ps before after display w referenceFuel))) sink.budgetMs fun _ =>
    let decision := layout.prepareStartup completed exactProof
    match hit : decision.atReference with
    | .error reason => Except.error ("startup-transfer", reason)
    | .ok ⟨matched⟩ =>
      Except.ok (show StartupReport sink.toCheckContext proof (StartupAt ps before after display w referenceFuel) from
        ⟨fun _ => matched, Thunk.mk fun _ => do
          let ⟨family⟩ ← decision.publicationFamily (by rw [hit]; rfl)
          return ⟨fun _ => family⟩, Thunk.mk fun _ => none⟩)
  match transfer with
  | none => sink.failStartup "transfer-timeout" "startup transfer exceeded its wall-clock budget"
  | some (.ok result) => return result
  | some (.error (blocker, why)) => sink.failStartup blocker why

private def ReportSink.check {ps before after} (sink : ReportSink) (display : CoreJS.Display)
    (proof : MoveProof ps before after)
    (link : Except String (CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe []))
    (candidate : Except String (CoreJS.LinkedBehavior.CheckedLink after CoreJS.World.probe []))
    (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none)
    (registration : Option { host : RegistrationConfig.Host before // sink.callback = some host.config } := none) :
    IO (StartupReport sink.toCheckContext proof (MatchedStartup ps before after display)) := do
  let original ← IO.ofExcept link
  if equiv : sink.goal = .equivalence then
    sink.report.set (some {
      strength := proof.strength, entry := before.entry,
      route := proofRoute proof, evidence := proofEvidence proof, reference := none,
      proved := levels.map fun (operation, strength, _) => { operation, strength, coverage := .unknown }
      allOutcomesFailure := if sink.reportExchanges then allOutcomesFailure.map Thunk.get else none })
    sink.emitFinding "proof" (Json.mkObj [
      ("guarantee", .str proof.strength.label), ("route", .str (proofRoute proof))])
    have skip : sink.goal.skipStartup = true := by rw [equiv]; rfl
    return ⟨by simp [skip], Thunk.mk fun _ => .ok ⟨by simp [skip]⟩, Thunk.mk fun _ => do
      let installed ← candidate.toOption
      (CheckedSchedule.mk ⟨original, installed⟩ proof).preview?⟩
  let base := match registration with
    | some ⟨host, _⟩ => host.runtime
    | none => sink.deployment.world ps
  let run ← ReferenceRun.bounded original sink.budgetMs ps base display
  let checked ← sink.checkRun display proof original run candidate locate ids levels allOutcomesFailure registration
  return ⟨fun strict => ⟨_, _, checked.matched strict⟩, checked.forFiles, checked.preview⟩

/-- Run and retain the ordinary deployment source result in one pass. A
callback registration uses its own runtime world and cannot supply this value. -/
private def ReportSink.checkForDeployment {ps before after} (sink : ReportSink) (display : CoreJS.Display)
    (proof : MoveProof ps before after)
    (link : Except String (CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe []))
    (candidate : Except String (CoreJS.LinkedBehavior.CheckedLink after CoreJS.World.probe []))
    (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none) :
    IO (StartupReport sink.toCheckContext proof (MatchedStartup ps before after display) ×
      Option (DeploymentSource ps before after display
        ((CoreJS.HostPromise.premisesFor ps).startupWorld (sink.deployment.world ps)))) := do
  let original ← IO.ofExcept link
  let retained ← ReferenceRun.boundedWithExecution original sink.budgetMs ps (sink.deployment.world ps) display
  let checked ← sink.checkRun display proof original retained.run candidate locate ids levels allOutcomesFailure
  return (⟨fun strict => ⟨_, _, checked.matched strict⟩, checked.forFiles, checked.preview⟩,
    retained.deploymentSource? sink.goal.skipStartup checked.matched)

/-- Keep registration tied to the state passed to the selector and output checks. -/
structure GraphReport (context : CheckContext) (state : GraphState)
    extends StartupReport context state.layout.proof
      (MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay) where
  registered : ∀ config, context.callback = some config →
    ∃ v : RegistrationConfig.Checked state config, context.authored = true → v.Shared

structure ReportedGraph (context : CheckContext) where
  val : GraphState
  property : GraphReport context val
  source : Option (DeploymentSource val.promises val.installed val.layout.installed val.startupDisplay
    ((CoreJS.HostPromise.premisesFor val.promises).startupWorld (context.deployment.world val.promises)))

def _root_.Debundle.Checker.GraphState.report (state : GraphState) (sink : ReportSink) (levels : List (Nat × Level)) :
    IO (GraphReport sink.toCheckContext state × Option (DeploymentSource state.promises state.installed
      state.layout.installed state.startupDisplay ((CoreJS.HostPromise.premisesFor state.promises).startupWorld
      (sink.deployment.world state.promises)))) := do
  let check registration := sink.check state.startupDisplay state.layout.proof
    (state.originalLink.map (·.link)) state.layout.link state.locate state.unitIds levels state.layout.allOutcomesFailure registration
  match h : sink.callback with
  | none =>
    match sink.deployment.startup? with
    | none =>
      let matched ← check none
      return (⟨matched, by simp [h]⟩, none)
    | some _ =>
      let result ← sink.checkForDeployment state.startupDisplay state.layout.proof
        (state.originalLink.map (·.link)) state.layout.link state.locate state.unitIds levels state.layout.allOutcomesFailure
      return (⟨result.1, by simp [h]⟩, result.2)
  | some config =>
    let v ← IO.ofExcept (RegistrationConfig.validate state config)
    let ⟨shared⟩ ← show IO (PLift (sink.authored = true → v.Shared)) from do
      if authored : sink.authored = true then
        let ⟨eq⟩ ← IO.ofExcept v.checkShared
        return ⟨fun _ => eq⟩
      else return ⟨fun h => False.elim (authored h)⟩
    let ⟨host, same⟩ := v.host
    let matched ← check (some ⟨host, by rw [same, h]⟩)
    return (⟨matched, by
      intro other same
      cases Option.some.inj (same.symm.trans h)
      exact ⟨v, shared⟩⟩, none)

end Debundle.Cli

end

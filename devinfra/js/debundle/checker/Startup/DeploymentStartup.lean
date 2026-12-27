module

import Checker.Startup.ExecutionBudget
public import Checker.Startup.Deployment
public import Checker.Graph.Trace
public import Checker.Startup.Reference
public import CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import CoreJS.Value.ShowVal
public import CoreJS.Equivalence.SyntaxMatch

public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- Only observable expando information is compared across layouts: heap
handles are local to each run. Primitive values are compared as JS values. -/
def deployedObservations (deployment : WindowDeployment) (ps : List HostPromise) (s : State ((HostPromise.premisesFor ps).startupWorld deployment.world)) :
    List (String × Lean.Json) :=
  let state : ReplayWindowState := s.world.state.base.base.base
  [("output", Lean.toJson s.out),
    ("expandos", Lean.toJson (deployment.startup.expandos.map fun e =>
      Lean.Json.mkObj [("owner", .str e.owner), ("key", .str e.key),
        ("value", match state.expando? e.owner e.key with
          | some (.handle _ callable) => .str (if callable then "function" else "object")
          | some (.prim v) => Lean.Json.mkObj [("primitive", .str (showVal v.val))]
          | _ => .null)])),
    ("queuedMicrotasks", Lean.toJson (s.jobs.toList.countP (· matches .microtask _))),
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
    ("messageChannels", Lean.Json.mkObj [
      ("created", Lean.toJson (MessageChannels.count state.channels)),
      ("startedPorts", Lean.toJson (MessageChannels.started state.channels))])]

/-- A native collection constructor site whose intrinsic binding is guaranteed
by the specialized world. `position` is its execution-schedule position;
`unit` is the graph-wide source identity. The machine runs the actual statement. -/
structure CollectionSite where
  position : Nat
  unit : GraphUnitId
  binding : String
  deriving Repr, BEq, DecidableEq

private def collectionSites (premises : HostPremises) (units : List LinkedUnit) :
    Except String (Array CollectionSite) := do
  let mut sites := #[]
  for u in units, position in [:units.length] do
    if let .decl _ _ (.new (.prim (.globalRef binding) []) []) := u.stmt then
      if let some k := CollectionKind.all.find? (·.global == binding) then
        unless premises.refs.lookup (.binding k.global) == some (.identity k.identity) do
          throw s!"unit {u.id}: cannot discharge the native {binding} lookup at this site"
        sites := sites.push { position, unit := GraphUnitId.ofNat u.id, binding }
  return sites

/-- Observations project the same complete machine state after both job drains. -/
structure DeploymentStartup (promises : List HostPromise) (deployment : WindowDeployment)
    (baseline raw : Program) (templates : List LinkedInput.TemplateSite) (display : Display) where
  candidate : Program
  installed : LinkedInput.installTemplates raw templates = .ok candidate
  admitted : HostPromise.Worlds promises ((HostPromise.premisesFor promises).startupWorld deployment.world)
  units : Nat
  collectionSites : Lean.Json
  observations : List (String × Lean.Json)
  completed : let w := (HostPromise.premisesFor promises).startupWorld deployment.world
              ∃ final, Machine.runProgram w display referenceFuel baseline = .ok () final ∧
                Machine.Suspending.Ends w display candidate (.ok () final) ∧
                observations = deployedObservations deployment promises final

/-- Installing templates on the independent decode yields the very program
whose run supplies the post-drain fields of the deployment report. -/
@[expose]
def DeploymentStartup.Verified (startup : DeploymentStartup ps d baseline program templates display)
    (actual : Except String Program) : Prop :=
  reinstall actual templates = .ok startup.candidate ∧
    let w := (HostPromise.premisesFor ps).startupWorld d.world
    ∃ final, Machine.runProgram w display referenceFuel baseline = .ok () final ∧
      Machine.Suspending.Ends w display startup.candidate (.ok () final) ∧
      startup.observations = deployedObservations d ps final

theorem DeploymentStartup.readback (startup : DeploymentStartup ps d baseline program templates display)
    {actual : Except String Program} (same : actual = .ok program) : startup.Verified actual := by
  refine ⟨?_, startup.completed⟩
  rw [same]
  exact startup.installed

def DeploymentStartup.report (startup : DeploymentStartup ps d baseline raw templates display)
    {α : Type} (decode : α → Except String Program) (_ : ∃ files, startup.Verified (decode files)) : Lean.Json :=
  Lean.Json.mkObj ([("world", .str "deployment"), ("end", .str "normal"),
    ("units", Lean.toJson startup.units), ("candidateCertifiedNormal", .bool true),
    ("candidateReplayMatched", .bool true), ("collectionSites", startup.collectionSites)] ++ startup.observations)

private def checkConsumed (replay : StartupReplay) (state : ReplayWindowState) : Except String Unit := do
  unless state.mutationObservers.observations.isEmpty do
    throw "MutationObserver delivery outside startup certification"
  replay.checkConsumed state.input

private def traceStopText : GraphTraceStop → String
  | .unknown reason => reason.message
  | .threw value => s!"threw {showVal value}"
  | .fuel => "evaluation fuel exhausted"
  | .violated promise => s!"violated {promise}"

/-- Certify one fully lowered output in a particular deployment. The
completed source and transfer must cover the same two installed programs.
Check replay consumption, reinstallation and both sets of sites as well. -/
def GraphState.checkDeploymentStartup (state : GraphState) (deployment : WindowDeployment)
    (reused : Option (ReferenceExecution state.promises state.installed state.startupDisplay
      ((HostPromise.premisesFor state.promises).startupWorld deployment.world) referenceFuel) := none) :
    Except String (DeploymentStartup state.promises deployment state.installed
      state.checked.program state.templates state.startupDisplay) := do
  if state.parts.any (·.standIn) then
    throw "deployment startup requires a fully lowered graph"
  let premises := HostPromise.premisesFor state.promises
  let world := premises.startupWorld deployment.world
  let link := state.originalLink.forWorld world state.startupDisplay
  let execution : ReferenceExecution state.promises state.installed state.startupDisplay world referenceFuel ← match reused with
    | some execution => pure execution
    | none => do
      let ⟨admitted⟩ ← HostPromise.admitObservations (premises.satisfied_startupWorld deployment.world) state.promises
      match traceStartup link referenceFuel with
      | .stopped _ unit stop =>
        let source ← state.locateUnitSource (GraphUnitId.ofNat unit.id)
        throw s!"startup did not certify normal completion at {source.module}#{source.ordinal.toNat}: {traceStopText stop}"
      | .drain _ => throw "deployment job drain did not complete normally"
      | .normal units final completed =>
        pure ⟨admitted, units, final, completed⟩
  let originalSites ← collectionSites premises (unitsOf link.linked)
  checkConsumed deployment.replay execution.final.world.state.base.base.base
  match installed : LinkedInput.installTemplates state.checked.program state.templates with
  | .error why => throw why
  | .ok candidate =>
    let some ⟨same⟩ := SyntaxMatch.programEq candidate state.layout.installed |
      throw "published layout differs from the checked installed program"
    let candidateSites ← collectionSites premises (unitsOf state.layout.link.linked)
    have final := (state.layout.certified.runs execution.admitted state.startupDisplay _).mp
      ⟨referenceFuel, execution.completed, nofun⟩
    let observations := deployedObservations (deployment := deployment) (ps := state.promises) execution.final
    let describe := fun (sites : Array CollectionSite) => sites.mapM fun site => do
      let source ← state.locateUnitSource site.unit
      return Lean.Json.mkObj [("position", Lean.toJson site.position), ("module", .str source.module),
        ("ordinal", Lean.toJson source.ordinal.toNat), ("constructor", .str site.binding)]
    let left ← describe originalSites
    let right ← describe candidateSites
    return { candidate, installed, admitted := execution.admitted, units := execution.units
             collectionSites := Lean.Json.mkObj [("original", .arr left), ("candidate", .arr right)]
             observations
             completed := ⟨execution.final, execution.completed,
               by rw [same]; exact final, rfl⟩ }

/-- Keep a wall-clock bound on deployment startup, including when the reference
execution spends its fuel within a single deeply nested unit. -/
def GraphState.boundedDeploymentStartup (s : GraphState) (d : WindowDeployment) (budgetMs : UInt32)
    (reused : Option (ReferenceExecution s.promises s.installed s.startupDisplay
      ((HostPromise.premisesFor s.promises).startupWorld d.world) referenceFuel) := none) :
    IO (DeploymentStartup s.promises d s.installed
      s.checked.program s.templates s.startupDisplay) := do
  match ← withinBudget budgetMs (fun _ => s.checkDeploymentStartup d reused) with
  | some finished => IO.ofExcept finished
  | none => throw (IO.userError "deployment startup exceeded its wall-clock budget")

/-- The successful production check used the installed layout, and the
checked graph contributes no stand-in modules to readback. An individual
declaration or function body can still delegate to the world. -/
theorem GraphState.checkDeploymentStartup_fullLayout {state : GraphState} {deployment startup reused}
    (accepted : state.checkDeploymentStartup deployment reused = .ok startup) :
    (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] ∧
      startup.candidate = state.layout.installed := by
  simp only [GraphState.checkDeploymentStartup, bind, Except.bind, pure, Except.pure] at accepted
  repeat' first | contradiction | split at accepted
  all_goals
    cases accepted
    exact ⟨state.noStandIns_iff.mp (Bool.eq_false_iff.mpr (by assumption)), by assumption⟩

end Debundle.Checker

end

module

public import Operations.Deployment.Basic
public import Operations.Graph.Trace
public import Operations.Reference
public import Operations.Startup.Transfer
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import EsmSplit.CoreJS.ShowVal
public import EsmSplit.CoreJS.Equivalence.SyntaxMatch

public section


namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Only observable expando information is compared across layouts: heap
handles are local to each run. Primitive values are compared as JS values. -/
def deployedObservations (deployment : WindowDeployment) (ps : List HostPromise) (s : State ((HostPromise.premisesFor ps).startupWorld deployment.world)) :
    List (String × Lean.Json) :=
  let state : ReplayWindowState := s.world.state
  [("output", Lean.toJson s.out),
    ("expandos", Lean.toJson (deployment.startup.expandos.map fun e =>
      Lean.Json.mkObj [("owner", .str e.owner), ("key", .str e.key),
        ("value", match state.expando? e.owner e.key with
          | some (.handle _ callable) => .str (if callable then "function" else "object")
          | some (.prim v) => Lean.Json.mkObj [("primitive", .str (showVal v.val))]
          | _ => .null)])),
    ("queuedMicrotasks", Lean.toJson (s.jobs.countP (· matches .microtask _))),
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

/-- Report a constructor site only when the specialized world guarantees
the intrinsic binding. The machine runs the actual statement. -/
private def collectionSites (premises : HostPremises) (units : List LinkedUnit) :
    Except String (Array (Nat × Nat × String)) := do
  let mut sites := #[]
  for u in units, position in [:units.length] do
    if let .decl _ _ (.new (.prim (.globalRef binding) []) []) := u.stmt then
      if let some k := CollectionKind.all.find? (·.global == binding) then
        unless premises.refs.lookup (.binding k.global) == some (.identity k.identity) do
          throw s!"unit {u.id}: cannot discharge the native {binding} lookup at this site"
        sites := sites.push (position, u.id, binding)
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
                Machine.runProgram w display referenceFuel candidate = .ok () final ∧
                observations = deployedObservations deployment promises final

/-- Installing templates on the independent decode yields the very program
whose run supplies the post-drain fields of the deployment report. -/
@[expose]
def DeploymentStartup.Verified (startup : DeploymentStartup ps d baseline program templates display)
    (actual : Except String Program) : Prop :=
  reinstall actual templates = .ok startup.candidate ∧
    let w := (HostPromise.premisesFor ps).startupWorld d.world
    ∃ final, Machine.runProgram w display referenceFuel baseline = .ok () final ∧
      Machine.runProgram w display referenceFuel startup.candidate = .ok () final ∧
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

/-- A preview may retain the source alone. A strict report also checked the
schedule at the same display and fuel, before draining the source jobs. -/
structure DeploymentSource (ps : List HostPromise) (p q : Program) (d : Display) (w : World)
    extends ReferenceExecution ps p d w referenceFuel where
  checkpoint : Option (PLift (beforeJobs w d referenceFuel p = beforeJobs w d referenceFuel q)) := none

/-- Only an ordinary selection supplies the equality of worlds needed to
reuse the report's schedule. A sealed spread run cannot supply it. -/
def ReferenceRunResult.deploymentSource? {p q ps base d} {link : CheckedLink p World.probe []}
    (result : ReferenceRunResult link ps base d referenceFuel) (preview : Bool)
    (checked : preview = false → StartupAt ps p q d (ReferenceRun.select link ps base).1 referenceFuel) :
    Option (DeploymentSource ps p q d ((HostPromise.premisesFor ps).startupWorld base)) :=
  match retained : result.startupExecution with
  | none => none
  | some execution =>
    some ⟨execution, if strict : preview = false then
      some ⟨by
        rw [← result.ordinary (by simp [retained])]
        exact (checked strict).checkpoint⟩
    else none⟩

/-- Certify one fully lowered output in a particular deployment. The
completed source and transfer must cover the same two installed programs.
Check replay consumption, reinstallation and both sets of sites even when
the report already transferred startup. -/
def GraphState.checkDeploymentStartup (state : GraphState) (deployment : WindowDeployment)
    (reused : Option (DeploymentSource state.promises state.installed state.layout.installed state.startupDisplay
      ((HostPromise.premisesFor state.promises).startupWorld deployment.world)) := none)
    (preview : Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds state.promises)
      state.installed state.layout.installed)) := none) :
    Except String (DeploymentStartup state.promises deployment state.installed
      state.checked.program state.templates state.startupDisplay) := do
  if state.parts.any (·.standIn) then
    throw "deployment startup requires a fully lowered graph"
  let premises := HostPromise.premisesFor state.promises
  let world := premises.startupWorld deployment.world
  let original ← state.originalLink
  let link := original.link.forWorld world state.startupDisplay
  let executionResult : Except String (DeploymentSource state.promises state.installed state.layout.installed
      state.startupDisplay world) := match reused with
    | some execution => .ok execution
    | none => do
      let ⟨evidence⟩ ← HostPromise.admitStartup (premises.satisfied_startupWorld deployment.world)
        link.ready state.promises
      match traceStartup link referenceFuel with
      | .stopped _ unit stop =>
        let source ← state.locateUnitSource (GraphUnitId.ofNat unit.id)
        throw s!"startup did not certify normal completion at {source.module}#{source.ordinal.toNat}: {traceStopText stop}"
      | .drain _ => throw "deployment job drain did not complete normally"
      | .normal units final completed =>
        return { toReferenceExecution := ⟨evidence.admitted, units, final, completed⟩ }
  let execution ← executionResult
  let originalSites ← collectionSites premises (unitsOf link.linked)
  checkConsumed deployment.replay execution.final.world.state
  match installed : LinkedInput.installTemplates state.checked.program state.templates with
  | .error why => throw why
  | .ok candidate =>
    let some ⟨same⟩ := SyntaxMatch.programEq candidate state.layout.installed |
      throw "published layout differs from the checked installed program"
    let saved ← state.layout.link
    let split := saved.forWorld world state.startupDisplay
    let candidateSites ← collectionSites premises (unitsOf split.linked)
    let ⟨checkpoint⟩ ← match execution.checkpoint, preview with
      | some proof, _ => pure proof
      | none, some ⟨family⟩ => pure ⟨family.before world execution.admitted state.startupDisplay referenceFuel⟩
      | none, none =>
        checkMachineTransfer execution.admitted link split (referenceFuel - 8)
          (some ⟨⟨original.link, saved⟩, state.layout.proof⟩)
    -- Full result equality at this world, display and fuel makes the source final the candidate final too.
    let observations := deployedObservations (deployment := deployment) (ps := state.promises) execution.final
    let describe := fun (sites : Array (Nat × Nat × String)) => sites.mapM fun (position, id, binding) => do
      let source ← state.locateUnitSource (GraphUnitId.ofNat id)
      return Lean.Json.mkObj [("position", Lean.toJson position), ("module", .str source.module),
        ("ordinal", Lean.toJson source.ordinal.toNat), ("constructor", .str binding)]
    let left ← describe originalSites
    let right ← describe candidateSites
    return { candidate, installed, admitted := execution.admitted, units := execution.units
             collectionSites := Lean.Json.mkObj [("original", .arr left), ("candidate", .arr right)]
             observations
             completed := ⟨execution.final, execution.completed,
               by rw [same]; exact (MachineCheckpoint.transfer checkpoint).symm.trans execution.completed, rfl⟩ }

/-- Keep a wall-clock bound on deployment startup, including when the reference
execution spends its fuel within a single deeply nested unit. -/
def GraphState.boundedDeploymentStartup (s : GraphState) (d : WindowDeployment) (budgetMs : UInt32)
    (reused : Option (DeploymentSource s.promises s.installed s.layout.installed s.startupDisplay
      ((HostPromise.premisesFor s.promises).startupWorld d.world)) := none)
    (preview : Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds s.promises)
      s.installed s.layout.installed)) := none) :
    IO (DeploymentStartup s.promises d s.installed
      s.checked.program s.templates s.startupDisplay) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (s.checkDeploymentStartup d reused preview)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs)
  match ← IO.waitAny [run, timer.map fun _ => none] with
  | some finished => IO.ofExcept finished
  | none => throw (IO.userError "deployment startup exceeded its wall-clock budget")

/-- The successful production check used the installed layout, and the
checked graph contributes no stand-in modules to readback. An individual
declaration or function body can still delegate to the world. -/
theorem GraphState.checkDeploymentStartup_fullLayout {state : GraphState} {deployment startup reused preview}
    (accepted : state.checkDeploymentStartup deployment reused preview = .ok startup) :
    (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] ∧
      startup.candidate = state.layout.installed := by
  simp only [GraphState.checkDeploymentStartup, bind, Except.bind, pure, Except.pure] at accepted
  repeat' first | contradiction | split at accepted
  all_goals
    cases accepted
    exact ⟨state.noStandIns_iff.mp (Bool.eq_false_iff.mpr (by assumption)), by assumption⟩

end EsmSplit.Approaches.Operations

end

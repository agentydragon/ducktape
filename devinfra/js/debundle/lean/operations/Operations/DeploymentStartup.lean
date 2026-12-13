module

public import Operations.Deployment
public import Operations.GraphTrace
public import Operations.Reference
public import EsmSplit.CoreJS.IntrinsicInitializer
public import EsmSplit.CoreJS.Run
public import EsmSplit.CoreJS.SyntaxMatch

public section


namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Only observable expando information is compared across layouts: heap
handles are local to each run. Primitive values are compared as JS values. -/
def deployedObservations (deployment : WindowDeployment) (ps : List HostPromise) (s : State ((HostPromise.premisesFor ps).specialize deployment.world)) :
    List (String × Lean.Json) :=
  let state : ReplayWindowState := s.world.state
  [("output", Lean.toJson s.out),
    ("expandos", Lean.toJson (deployment.startup.expandos.map fun e =>
      Lean.Json.mkObj [("owner", .str e.owner), ("key", .str e.key),
        ("value", match state.expando? e.owner e.key with
          | some (.handle _) => .str (if state.callableExpandos.contains (e.owner, e.key) then "function" else "object")
          | some (.prim v) => Lean.Json.mkObj [("primitive", .str (showVal v.val))]
          | _ => .null)])),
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
    ("messageChannels", Lean.Json.mkObj [
      ("created", Lean.toJson (MessageChannels.count state.channels)),
      ("startedPorts", Lean.toJson (MessageChannels.started state.channels))])]

/-- The layout proves a unique normal result. A successful candidate replay
identifies that result at the replay bound, even for up-to-stop placements.
No comparison of serialized observations enters this proof. -/
theorem deploymentFinal {worlds : World → Prop} {strength : Strength}
    {baseline candidate w display fuel count final steps observed}
    (accepted : strength.Holds worlds baseline candidate) (hw : worlds w)
    (source : CheckedLink baseline w display) (split : CheckedLink candidate w display)
    (left : traceUnits fuel 0 (unitsOf source.linked) source.ready = .normal count final)
    (right : traceUnits fuel 0 (unitsOf split.linked) split.ready = .normal steps observed) :
    observed = final := by
  have certified := (certified_normal_of_trace accepted hw source left).1
  have replayed : Ends w display candidate (.ok () observed) :=
    ⟨fuel, traceProgram_normal split right, by intro h; cases h⟩
  exact (Res.ok.inj (replayed.unique certified)).2

/-- The synchronous observations in the verdict are a projection of the
same final state for both installed programs. Constructor receipts describe
the two schedules separately. -/
structure DeploymentStartup (promises : List HostPromise) (deployment : WindowDeployment)
    (baseline raw : Program) (templates : List LinkedInput.TemplateSite) (display : Display) where
  candidate : Program
  installed : LinkedInput.installTemplates raw templates = .ok candidate
  admitted : HostPromise.Worlds promises ((HostPromise.premisesFor promises).specialize deployment.world)
  units : Nat
  collectionSites : Lean.Json
  observations : List (String × Lean.Json)
  completed : let w := (HostPromise.premisesFor promises).specialize deployment.world
              ∃ final, runProgram w display referenceFuel baseline = .ok () final ∧
                runProgram w display referenceFuel candidate = .ok () final ∧
                observations = deployedObservations deployment promises final

/-- Installing templates on the independent decode yields the very program
whose run supplies the synchronous fields of the deployment report. -/
@[expose]
def DeploymentStartup.Verified (startup : DeploymentStartup ps d baseline program templates display)
    (actual : Except String Program) : Prop :=
  (actual >>= (LinkedInput.installTemplates · templates)) = .ok startup.candidate ∧
    let w := (HostPromise.premisesFor ps).specialize d.world
    ∃ final, runProgram w display referenceFuel baseline = .ok () final ∧
      runProgram w display referenceFuel startup.candidate = .ok () final ∧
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

/-- Certify one fully lowered output in a particular deployment. Normal
baseline completion supplies the termination premise even for an up-to-stop
placement. The separate exact candidate replay collects and compares its
observable prefix and constructor sites. -/
def GraphState.checkDeploymentStartup (state : GraphState) (deployment : WindowDeployment) :
    Except String (DeploymentStartup state.promises deployment state.installed
      state.checked.program state.templates state.startupDisplay) := do
  if state.parts.any (·.standIn) then
    throw "deployment startup requires a fully lowered graph"
  let premises := HostPromise.premisesFor state.promises
  let world := premises.specialize deployment.world
  let ⟨admitted⟩ ← HostPromise.admitObservations (premises.satisfied_specialize deployment.world) state.promises
  let step := CollectionKind.replayStep (referenceFuel - 4) (w := world) fun k t =>
    if h : premises.refs.lookup (.binding k.global) = some (.identity k.identity) then
      some ⟨by simp [world, HostPremises.specialize, h]⟩
    else none
  let original ← state.originalLink
  let link := original.link.forWorld world state.startupDisplay
  let ⟨baseline, originalSites, ⟨originalRun⟩⟩ ← replayUnits referenceFuel step 0
    (unitsOf link.linked) link.ready #[]
  match trace : baseline with
  | .stopped _ _ unit stop =>
    let source ← state.locateUnitSource (GraphUnitId.ofNat unit.id)
    throw s!"startup did not certify normal completion at {source.module}#{source.ordinal.toNat}: {traceStopText stop}"
  | .normal units final =>
    checkConsumed deployment.replay final.world.state
    match installed : LinkedInput.installTemplates state.checked.program state.templates with
    | .error why => throw why
    | .ok candidate =>
      let some ⟨same⟩ := SyntaxMatch.programEq candidate state.layout.installed |
        throw "published layout differs from the checked installed program"
      let split ← CoreJS.LinkedBehavior.checkLink candidate
      let split := split.forWorld world state.startupDisplay
      let ⟨replay, candidateSites, ⟨candidateRun⟩⟩ ← replayUnits referenceFuel step 0 (unitsOf split.linked) split.ready #[]
      match outcome : replay with
      | .stopped _ _ unit stop => throw s!"candidate startup did not finish at unit {unit.id}: {traceStopText stop}"
      | .normal _ observed =>
        checkConsumed deployment.replay observed.world.state
        let expected := deployedObservations (deployment := deployment) (ps := state.promises) final
        let actual := deployedObservations (deployment := deployment) (ps := state.promises) observed
        for ((name, a), (_, b)) in expected.zip actual do
          unless a == b do throw s!"candidate startup differs from original: {name}"
        let describe := fun (sites : Array (Nat × Nat × String)) => sites.mapM fun (position, id, binding) => do
          let source ← state.locateUnitSource (GraphUnitId.ofNat id)
          return Lean.Json.mkObj [("position", Lean.toJson position), ("module", Lean.toJson source.module),
            ("ordinal", Lean.toJson source.ordinal.toNat), ("constructor", .str binding)]
        let left ← describe originalSites
        let right ← describe candidateSites
        return { candidate, installed, admitted, units
                 collectionSites := Lean.Json.mkObj [("original", .arr left), ("candidate", .arr right)]
                 observations := expected
                 completed := by
                   have source := originalRun.trans trace
                   have target := candidateRun.trans outcome
                   have eq := deploymentFinal (same.symm ▸ state.layout.holds) admitted link split source target
                   exact ⟨final, traceProgram_normal link source, eq ▸ traceProgram_normal split target, rfl⟩ }

/-- Keep the same wall-clock guard as the reference replay, including when
both replays spend their fuel within a single deeply nested unit. -/
def GraphState.boundedDeploymentStartup (s : GraphState) (d : WindowDeployment) (budgetMs : UInt32) :
    IO (DeploymentStartup s.promises d s.installed
      s.checked.program s.templates s.startupDisplay) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (s.checkDeploymentStartup d)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs)
  match ← IO.waitAny [run, timer.map fun _ => none] with
  | some finished => IO.ofExcept finished
  | none => throw (IO.userError "deployment startup exceeded its wall-clock budget")

/-- The successful production check used the installed layout, and the
checked graph contributes no stand-in modules to readback. An individual
declaration or function body can still delegate to the world. -/
theorem GraphState.checkDeploymentStartup_fullLayout {state : GraphState} {deployment startup}
    (accepted : state.checkDeploymentStartup deployment = .ok startup) :
    (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] ∧
      startup.candidate = state.layout.installed := by
  simp only [GraphState.checkDeploymentStartup, bind, Except.bind, pure, Except.pure] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  exact ⟨state.noStandIns_iff.mp (Bool.eq_false_iff.mpr (by assumption)), by assumption⟩

end EsmSplit.Approaches.Operations

end

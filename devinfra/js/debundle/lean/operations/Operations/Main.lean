module

public import Operations.ScheduleReport
public import Operations.Deployment
public import Operations.DeploymentRequest
public import Operations.DeploymentStartup
public import Operations.StartupTransfer
public import Operations.Discover
public import Operations.Graph
public import Operations.GraphOutput
public import Operations.PreviewReceipt
public import Operations.GraphRealization
public import Operations.GraphTrace
public import Operations.FrameMap
public import Operations.SpecComments
public import Operations.FreshGlobal
public import Operations.Move
public import Operations.NodeVm
public import Operations.OperationLog
public import Operations.OrderedDelivery
public import Operations.Receipt
public import Operations.Reference
public import Operations.RegistrationConfig
public import Operations.Resolved
public import Operations.SelectorCandidates
public import Operations.SelectorCoverage
public import Operations.SelectorOutput
public import Operations.SelectorReadback
public import Operations.SelectorRealization
public import Operations.SelectorResolution
public import Operations.SelectorSpecTree
public import Operations.UnitTrace
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex
public import EsmSplit.CoreJS.ConstructedOutput
public import EsmSplit.ESTreeUnits
public import EsmSplit.ModuleFiles

public section

open Lean (Json)
open EsmSplit.ModuleFiles
open CoreJS.LinkedBehavior (Strength)

namespace EsmSplit.Approaches.Operations

private def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

/-- The module name of a dependency-free input at path `name`: its first operation's module.
An input that uses `import()` or `import.meta` resolves against its path, so it keeps it. -/
private def logicalEntry (name : String) (nodes : Array ESTree.TopLevel) (requests : List Operation) :
    Except String String := do
  let some module := requests.head?.bind (·.modules.head?) | throw "expected at least one operation"
  if module != name && (← LocationUses.scan [(name, nodes)]).dependent then
    throw s!"the operation module `{module}` must name the input `{name}`, which uses import() or import.meta"
  return module

/-- Record a refused operation in `refusal` before failing. -/
private def ofLog (refusal : IO.Ref (Option LogRefusal)) : Except LogRefusal α → IO α
  | .ok value => pure value
  | .error refused => do
    refusal.set (some refused)
    throw (IO.userError (toString refused))

/-- Pair the levels of the accepted operations with their numbers. -/
private def numberLevels (accepted : List Nat) (levels : Array (Option Level)) : List (Nat × Level) :=
  (accepted.zip levels.toList).filterMap fun (n, level) => level.map (n, ·)

/-- What an accepted move or batch proved, and how much of it the reference run covers. -/
private structure Proved where
  operation : Nat
  strength : Strength
  coverage : Coverage

private def Proved.toJson (p : Proved) : Json :=
  Json.mkObj [("operation", Lean.toJson p.operation), ("level", .str p.strength.label),
    ("coverage", .str p.coverage.label)]

/-- The verdict's guarantee report: each accepted move or batch, and the reference run. -/
private structure Report where
  strength : Strength
  proved : List Proved
  reference : Json
  startupBlocker : Option String := none
  allOutcomesFailure : Option AllOutcomesFailure := none

/-- Classify each level's moved units against the reference run; `ids` gives a move's linked unit ids. -/
private def guaranteeReport {ps original display w fuel} (run : ReferenceRun ps original display w fuel)
    (strength : Strength) (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat)
    (levels : List (Nat × Level)) (world : String) : Report :=
  { strength, proved := levels.map fun (operation, strength, moves) =>
      let linked := moves.flatMap ids
      let complete := linked.length == (moves.map (·.units.length)).sum
      { operation, strength, coverage := if complete then run.coverage linked else .unknown }
    reference := run.toJson locate world }

/-- Linked unit ids: a move's units are ordinals of the original file of its source module. -/
private def GraphState.unitIds (state : GraphState) (move : MoveOperation) : List Nat :=
  match state.parts.toList.find? (·.modules.any (·.name == move.source)) with
  | some part => move.units.map fun unit =>
      (GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit)).toNat
  | none => []

private def GraphState.locate (state : GraphState) (id : Nat) : Option ReferenceLocation :=
  (state.locateUnit (GraphUnitId.ofNat id)).map fun (source, ordinal) =>
    ⟨source, ordinal.toNat, unitRange state.nodes id⟩

private def Deployment.profile : Deployment → CoreJS.HostProfile
  | .standalone => .standaloneECMAScript
  | _ => .openWorldReferences

private def Deployment.world (d : Deployment) (ps : List CoreJS.HostPromise) : CoreJS.World :=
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

private def Deployment.json? : Deployment → Option Json
  | .reference .. => none
  | .standalone => some standaloneJson
  | .nodeNativeSource observations => some (nodeJson observations false)
  | .nodeVm observations => some (nodeJson observations true)
  | .window d => some d.json

private def Deployment.startup? : Deployment → Option WindowDeployment
  | .window d => if d.checkStartup then some d else none
  | _ => none

private theorem Deployment.startup_eq_window {deployment : Deployment} {d : WindowDeployment}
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

/-- Where the guarantee report goes, and the reference run's wall-clock budget. -/
private structure ReportSink where
  budgetMs : UInt32
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none
  placementOnly : Bool
  reportExchanges : Bool
  deployment : Deployment
  callback : Option RegistrationConfig.Config
  authored : Bool
  expected : Option (List Nat)

private def ReportSink.worldName (sink : ReportSink) : String :=
  if sink.callback.isSome then "callback-registration"
  else if sink.deployment.json?.isSome then "deployment" else "reference"

private def ReportSink.normalStartup (sink : ReportSink) : Json :=
  Json.mkObj [("world", .str sink.worldName), ("end", .str "normal"), ("candidateCertifiedNormal", .bool true)]

/-- AST-only clients need just the reference result. Retain the original
probe links for the one remaining check at physical publication. -/
private structure StartupReport (sink : ReportSink) {ps before after}
    (proof : MoveProof ps before after) (claim : Prop) where
  matched : sink.placementOnly = false → claim
  forFiles : Thunk (Except String (PLift (sink.placementOnly = false →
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
  throw (IO.userError reason)

private def ReportSink.checkRun {ps before after w} (sink : ReportSink) (display : CoreJS.Display)
    (proof : MoveProof ps before after)
    (original : CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe [])
    (run : ReferenceRun ps before display w referenceFuel)
    (candidate : Except String (CoreJS.LinkedBehavior.CheckedLink after CoreJS.World.probe []))
    (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none)
    (registration : Option { host : RegistrationConfig.Host before // sink.callback = some host.config } := none) :
    IO (StartupReport sink proof (StartupAt ps before after display w referenceFuel)) := do
  let strength := proof.strength
  if sink.callback.isSome && registration.isNone then
    throw (IO.userError "callback registration requires a checked graph")
  let report := guaranteeReport run strength locate ids levels sink.worldName
  sink.report.set (some { report with
    allOutcomesFailure := if sink.placementOnly && !sink.reportExchanges then none else allOutcomesFailure.map Thunk.get })
  if preview : sink.placementOnly then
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
  let transfer := Task.spawn (prio := .dedicated) fun _ =>
    let decision := layout.prepareStartup completed exactProof
    match hit : decision.atReference with
    | .error reason => Except.error ("startup-transfer", reason)
    | .ok ⟨matched⟩ =>
      Except.ok (show StartupReport sink proof (StartupAt ps before after display w referenceFuel) from
        ⟨fun _ => matched, Thunk.mk fun _ => do
          let ⟨family⟩ ← decision.publicationFamily (by rw [hit]; rfl)
          return ⟨fun _ => family⟩, Thunk.mk fun _ => none⟩)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep sink.budgetMs)
  match ← IO.waitAny [transfer,
    timer.map fun _ => .error ("transfer-timeout", "startup transfer exceeded its wall-clock budget")] with
  | .ok result => return result
  | .error (blocker, why) => sink.failStartup blocker why

private def ReportSink.check {ps before after} (sink : ReportSink) (display : CoreJS.Display)
    (proof : MoveProof ps before after)
    (link : Except String (CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe []))
    (candidate : Except String (CoreJS.LinkedBehavior.CheckedLink after CoreJS.World.probe []))
    (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none)
    (registration : Option { host : RegistrationConfig.Host before // sink.callback = some host.config } := none) :
    IO (StartupReport sink proof (MatchedStartup ps before after display)) := do
  let original ← IO.ofExcept link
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
    IO (StartupReport sink proof (MatchedStartup ps before after display) ×
      Option (DeploymentSource ps before after display
        ((CoreJS.HostPromise.premisesFor ps).startupWorld (sink.deployment.world ps)))) := do
  let original ← IO.ofExcept link
  let retained ← ReferenceRun.boundedWithExecution original sink.budgetMs ps (sink.deployment.world ps) display
  let checked ← sink.checkRun display proof original retained.run candidate locate ids levels allOutcomesFailure
  return (⟨fun strict => ⟨_, _, checked.matched strict⟩, checked.forFiles, checked.preview⟩,
    retained.deploymentSource? sink.placementOnly checked.matched)

/-- Keep registration tied to the state passed to the selector and output checks. -/
private structure GraphReport (sink : ReportSink) (state : GraphState)
    extends StartupReport sink state.layout.proof
      (MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay) where
  registered : ∀ config, sink.callback = some config →
    ∃ v : RegistrationConfig.Checked state config, sink.authored = true → v.Shared

private structure ReportedGraph (sink : ReportSink) where
  val : GraphState
  property : GraphReport sink val
  source : Option (DeploymentSource val.promises val.installed val.layout.installed val.startupDisplay
    ((CoreJS.HostPromise.premisesFor val.promises).startupWorld (sink.deployment.world val.promises)))

private def GraphState.report (state : GraphState) (sink : ReportSink) (levels : List (Nat × Level)) :
    IO (GraphReport sink state × Option (DeploymentSource state.promises state.installed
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

private def checkedGraphLog (promises : List CoreJS.HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (record : List LogRefusal → IO Unit := fun _ => pure ())
    (expected : Option (List Nat) := none) :
    IO { result : ReportedGraph guarantees × List LogRefusal //
      OrderedDelivery.Accepted promises entry input requests existing keepGoing result.1.val ∧
      (keepGoing = true → OrderedDelivery.Ran promises entry input requests existing result.2 result.1.val ∧
        ∀ ids, expected = some ids → OrderedDelivery.Pinned requests result.2 ids) } := do
  IO.ofExcept (Operation.checkEntry entry requests)
  let start ← IO.ofExcept (show Except String { s // GraphState.init promises entry input = .ok s } from
    match GraphState.init promises entry input with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  if partialLog : keepGoing then
    match run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (start.val, #[]) requests with
    | ((state, levels), refused) =>
      -- Preserve the decisions even if pinning or startup subsequently fails.
      record refused
      let requireAccepted : IO Unit := do
        if !refused.isEmpty && refused.length == requests.length then
          throw (IO.userError "every operation was refused")
      let ⟨pinned⟩ ← show IO (PLift (∀ ids, expected = some ids →
          OrderedDelivery.Pinned requests refused ids)) from do
        match chosen : expected with
        | none => return ⟨by simp [chosen]⟩
        | some ids =>
          requireAccepted
          let ⟨proof⟩ ← IO.ofExcept (OrderedDelivery.pin requests refused ids)
          return ⟨by intro other eq; cases Option.some.inj (chosen.symm.trans eq); exact proof⟩
      let ⟨report, source⟩ ← state.report guarantees (numberLevels (acceptedNumbers requests.length refused) levels)
      if expected.isNone then requireAccepted
      return ⟨(⟨state, report, source⟩, refused), fun h => by simp [partialLog] at h,
        fun _ => ⟨⟨start.val, levels, start.property, run⟩, pinned⟩⟩
  else
    match run : applyAll (leveled (·.layout.strength) (·.apply · existing)) (start.val, #[]) requests with
    | .error why => ofLog refusal (.error why)
    | .ok (state, levels) =>
      record []
      let ⟨report, source⟩ ← state.report guarantees (numberLevels (acceptedNumbers requests.length []) levels)
      return ⟨(⟨state, report, source⟩, []), fun _ => ⟨start.val, start.property, GraphState.applyAll_accepted run⟩,
        fun h => False.elim (partialLog h)⟩

/-- The modules on the ES module linker's depth-first stack at its deepest, entry first
(the walk of `Program.evalOrder`). Linking and evaluating need host stack for this many
nested modules; the model has no stack limit. -/
private partial def deepestImportChain (program : CoreJS.Program) : List String :=
  let rec visit (m : String) (stack : List String) : StateM (Std.HashSet String × List String) Unit := do
    if (← get).1.contains m then return
    let stack := m :: stack
    modify fun (entered, best) => (entered.insert m, if stack.length > best.length then stack else best)
    for dep in ((program.find m).map (·.imports.map (·.source))).getD [] do
      visit dep stack
  ((visit program.entry []).run ({}, [])).2.2.reverse

/-- Refuse an output whose import depth exceeds `limit` (`--max-import-depth`). An emit-time
check outside the proof: it states a host requirement, not a modeled behavior. -/
private def checkImportDepth (program : CoreJS.Program) : Option Nat → Except String Unit
  | none => pure ()
  | some limit =>
    let chain := deepestImportChain program
    if chain.length ≤ limit then pure ()
    else throw s!"output import depth {chain.length} exceeds --max-import-depth {limit}: {" → ".intercalate chain}"

private def OutputLayout.physical (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodePhysical files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

private def OutputLayout.decode (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodeConstructedOutput files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

private def publish (layout : OutputLayout) (out work : System.FilePath)
    (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (frameMap : Option (IO.Ref (Option Json)))
    (post : Readback → Except String CoreJS.Program → Prop)
    (checkReadback : (tree : Readback) → (actual : Except String CoreJS.Program) →
      GraphRealization.VerifiedDecode tree (layout.physical absentKeys emptyMap (layout.restoredFiles tree))
        layout.standIns layout.program layout.literalWriter actual →
      Except String (PLift (post tree actual))) :
    IO (PLift (∃ tree, LiteralWriterRoute.Accounted tree.writtenImports (layout.physical absentKeys emptyMap (layout.restoredFiles tree)) layout.program layout.literalWriter ∧ post tree
      (CoreJS.ConstructedOutput.decodeConstructedOutput (layout.restoredFiles tree) layout.program layout.profile
        (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap))) := do
  let program := layout.program
  let parts := layout.parts
  let nodes := layout.nodes
  IO.ofExcept (checkImportDepth program maxImportDepth)
  let result ← certifyOutput parts out work
    (collectConstructorOffsets := frameMap.isSome)
    fun readback => do
      let files := layout.restoredFiles readback
      let verified : Except String (PLift (∃ tree, LiteralWriterRoute.Accounted tree.writtenImports (layout.physical absentKeys emptyMap (layout.restoredFiles tree)) layout.program layout.literalWriter ∧ post tree (layout.decode absentKeys emptyMap (layout.restoredFiles tree)))) := do
        let raw := layout.physical absentKeys emptyMap files
        let ⟨actual, read⟩ ← GraphRealization.verifyDecode readback raw layout.standIns program layout.literalWriter
        let ⟨evidence⟩ ← checkReadback readback actual read
        return ⟨readback, read.writes, (congrArg (post readback) read.finished).mp evidence⟩
      if verified.isOk then
        if let some sink := frameMap then sink.set (some (← FrameMap.build parts nodes layout.pinned program readback files))
      pure verified
  IO.ofExcept result

/-- The AST route has no files to reread. A physical result must retain
the readback of the same checked graph, including for a deployment replay. -/
private inductive StartupEntry (sink : ReportSink) : Bool → CoreJS.Program → Json → Prop where
  | ast (graph : ReportedGraph sink) (matched : MatchedStartup graph.val.promises graph.val.installed
      graph.val.layout.installed graph.val.startupDisplay) :
      StartupEntry sink false graph.val.checked.program sink.normalStartup
  | staged (graph : ReportedGraph sink) (selected : sink.deployment.startup? = none)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (read : ∃ files, graph.val.PublishedStartup (output.val.decode keys emptyMap files)) :
      StartupEntry sink true output.val.program sink.normalStartup
  | replay (graph : ReportedGraph sink) {d : WindowDeployment} (selected : sink.deployment.startup? = some d)
      (startup : DeploymentStartup graph.val.promises d graph.val.installed graph.val.checked.program
        graph.val.templates graph.val.startupDisplay)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (both : ∃ files, let actual := output.val.decode keys emptyMap files
        graph.val.PublishedStartup actual ∧ startup.Verified actual) :
      StartupEntry sink true output.val.program (startup.report (output.val.decode keys emptyMap) (by
        obtain ⟨files, _, verified⟩ := both
        exact ⟨files, verified⟩))

private inductive PreviewEntry (sink : ReportSink) : Bool → CoreJS.Program → Strength → Prop where
  | staged (graph : ReportedGraph sink) (mode : sink.placementOnly = true)
      (output : OutputLayout.For graph.val) (keys : List String) (emptyMap : Bool)
      (files : ∃ files, graph.val.PublishedPreview (output.val.decode keys emptyMap files)) :
      PreviewEntry sink true output.val.program graph.val.layout.strength

/-- Strict success requires its certificate. Preview has no way to request one. -/
private structure Completion (sink : ReportSink) (physical : Bool) where
  program : CoreJS.Program
  preview : Option { level : Strength // PreviewEntry sink physical program level }
  startup : sink.placementOnly = false → { json : Json // StartupEntry sink physical program json }

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
private def publishGraph (sink : ReportSink) (checked : ReportedGraph sink) (input : GraphInput)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (parsed : Option NativeJs.ResolvedProgram := none)
    (selection : Readback → Except String CoreJS.Program → Prop := fun _ _ => True)
    (selected : ∀ tree actual, actual = .ok checked.val.checked.program →
      (input.standIns = [] → GraphRealization.FullDecode input checked.val tree actual) → GraphReport sink checked.val →
      Except String (PLift (selection tree actual ∧ checked.val.Readback sink.placementOnly actual)) := by
        exact fun _ _ read _ report => do
          let ⟨verified⟩ ← GraphState.checkReadback _ read report.matched
          return ⟨trivial, verified⟩)
    (delivery : ∀ {spec}, RegistrationConfig.Checked checked.val spec → Except String CoreJS.Program → Prop :=
      fun _ _ => True)
    (delivered : ∀ {spec} (v : RegistrationConfig.Checked checked.val spec) {actual},
      checked.val.Readback false actual → delivery v actual := by intros; trivial)
    (comments : SpecComments.Comments := {}) : IO (Completion sink true) := do
  let state := checked.val
  let report := checked.property
  let ⟨family⟩ ← IO.ofExcept report.forFiles.get
  let parts ← IO.ofExcept (graphOutputParts state parsed comments)
  let output := graphOutput input state parts
  let absentKeys := input.absentKeys
  let emptyMap := input.emptyMap
  let layout := output.val
  let machine := report.preview.get
  let previewPost (actual : Except String CoreJS.Program) :=
    sink.placementOnly = true → machine.isSome = true → state.PublishedPreview actual
  let stage (post : Except String CoreJS.Program → Prop)
      (verify : ∀ {actual}, state.Readback sink.placementOnly actual → post actual) :
      IO (PLift (∃ files, let actual := layout.decode absentKeys emptyMap files
        state.Readback sink.placementOnly actual ∧ post actual) ×
        Option { level : Strength // PreviewEntry sink true layout.program level }) := do
    let ⟨both⟩ ← publish layout out work maxImportDepth absentKeys emptyMap sink.frameMap
      (fun tree actual => ((state.Readback sink.placementOnly actual ∧ post actual) ∧ previewPost actual) ∧ selection tree actual)
      fun tree actual read => do
        let ⟨agreed, verified⟩ ← selected tree actual read.decoded (fun full => by
          simpa only [layout, output, graphOutput, state, OutputLayout.physical, absentKeys, emptyMap,
            GraphRealization.FullDecode, GraphRealization.physical, full, ↓reduceIte] using read) report
        return ⟨⟨⟨verified, verify verified⟩, fun mode hit =>
          (mode ▸ verified).publishPreview (machine.get hit).agreement⟩, agreed⟩
    let preview := if mode : sink.placementOnly then
      if hit : machine.isSome then
        some (show { level : Strength // PreviewEntry sink true layout.program level } from
          ⟨state.layout.strength, .staged checked mode output absentKeys emptyMap (by
            obtain ⟨tree, _, ⟨_, retained⟩, _⟩ := both
            exact ⟨layout.restoredFiles tree, retained mode hit⟩)⟩)
      else none
    else none
    return (⟨by
      obtain ⟨tree, _, ⟨evidence, _⟩, _⟩ := both
      exact ⟨layout.restoredFiles tree, evidence⟩⟩, preview)
  match selectedDeployment : sink.deployment.startup? with
  | some d =>
    have deploymentIsWindow : sink.deployment = .window d :=
      Deployment.startup_eq_window selectedDeployment
    have source : Option (DeploymentSource state.promises state.installed state.layout.installed state.startupDisplay
        ((CoreJS.HostPromise.premisesFor state.promises).startupWorld d.world)) := by
      simpa [Deployment.world, deploymentIsWindow] using checked.source
    let startup ← state.boundedDeploymentStartup d sink.budgetMs source (machine.bind PreviewProof.family?)
    let (⟨published⟩, preview) ← stage startup.Verified fun read => startup.readback read.decoded
    return ⟨layout.program, preview, fun strict =>
      ⟨startup.report (layout.decode absentKeys emptyMap) (by
        obtain ⟨files, _, verified⟩ := published
        exact ⟨files, verified⟩),
        .replay checked selectedDeployment startup output absentKeys emptyMap (by
          obtain ⟨files, read, verified⟩ := published
          exact ⟨files, (strict ▸ read).publishStartup (family strict), verified⟩)⟩⟩
  | none =>
    let post := fun actual => sink.placementOnly = false → ∀ config, sink.callback = some config →
      config.propagate = false → ∃ v : RegistrationConfig.Checked state config, v.Output actual ∧ delivery v actual
    let (⟨published⟩, preview) ← stage post fun verified => by
      intro certified config selectedConfig _
      obtain ⟨v, _⟩ := report.registered config selectedConfig
      exact ⟨v, v.readback (certified ▸ verified), delivered v (certified ▸ verified)⟩
    return ⟨layout.program, preview, fun strict =>
      ⟨sink.normalStartup, .staged checked selectedDeployment output absentKeys emptyMap (by
        obtain ⟨files, read, _⟩ := published
        exact ⟨files, (strict ▸ read).publishStartup (family strict)⟩)⟩⟩

/-- `record` receives the refused operations once all are checked, before
anything is published. Without `keepGoing`, `refusal` receives the refusal. -/
private def runSource (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (requests : List Operation) (standIns keepGoing : Bool) (maxImportDepth : Option Nat)
    (refusal : IO.Ref (Option LogRefusal)) (guarantees : ReportSink)
    (record : List LogRefusal → IO Unit) (expected : Option (List Nat)) : IO (Completion guarantees true) := do
  let parsed ← loadModule path (collectConstructorOffsets := guarantees.frameMap.isSome)
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  let root := path.parent.getD "."
  let existing ← (requests.flatMap (·.targets)).filterM fun (target : String) => (root / target).pathExists
  let absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
  let profile := guarantees.deployment.profile
  -- Without dependencies, the first operation's module names the input, as in annotated AST mode.
  let name ← if deps.isEmpty then IO.ofExcept (logicalEntry name entry.nodes requests) else pure name
  let entry := { entry with name }
  IO.ofExcept (validateModulePaths [name])
  let files ← discover entry deps root standIns (requests.flatMap (·.modules))
    absentKeys emptyMap guarantees.frameMap.isSome profile
  let ⟨(graph, refused), strict, partialRun⟩ ←
    checkedGraphLog promises name files requests existing keepGoing refusal guarantees record expected
  if selected : expected.isSome then
    if h : keepGoing then
      let ids := expected.get selected
      let ⟨ran, agreed⟩ := partialRun h
      let pinned := agreed ids (Option.some_get selected).symm
      return ← publishGraph guarantees graph files out work maxImportDepth
        (delivery := RegistrationConfig.Checked.Replayed promises name files requests existing refused ids)
        (delivered := fun {_} v {_} read => RegistrationConfig.Checked.replayed ran pinned v read)
    else throw (IO.userError "accepted callback IDs require --keep-going")
  publishGraph guarantees graph files out work maxImportDepth
    (delivery := RegistrationConfig.Checked.PublishedLog promises name files requests existing keepGoing)
    (delivered := fun {_} v {_} read => RegistrationConfig.Checked.published strict v read)

/-- A refusal: the operation's number (from 1), its request, why it was
refused and, for a batch, the implicated moves. -/
private def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

/-- Validated authored-spec options. -/
private structure ResolvedArgs where
  config : String
  modulesRoot : String
  modulesManifest : Option System.FilePath := none
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the entry. -/
  chunks : Array String := #[]

/-- Raw command-line options before the input mode has been validated. -/
private structure RawResolvedArgs where
  specConfig : Option String := none
  modulesRoot : Option String := none
  modulesManifest : Option System.FilePath := none
  chunks : Array String := #[]

private def ResolvedArgs.validate (raw : RawResolvedArgs) : Except String ResolvedArgs := do
  let some config := raw.specConfig | throw "expected --spec-config"
  let some modulesRoot := raw.modulesRoot | throw "--spec-config requires --modules-root"
  pure {
    config
    modulesRoot
    modulesManifest := raw.modulesManifest
    chunks := raw.chunks
  }

/-- Inline policies and empty priorities alone are no-ops on untouched
dependencies. Every loaded module and import row requires resolution. -/
private def declaredChunks (tree : AuthoredSpec.Tree) : List String :=
  (tree.modules.toList.map (·.chunk) ++ tree.config.chunkImports.toList.map (·.1) ++
    tree.config.routingChunks.toList ++ [tree.config.mainChunkId]).eraseDups

private def moduleSpec (m : AuthoredSpec.TreeModule) : SelectorCandidates.ModuleSpec :=
  { path := m.path, canonicalPath := some m.canonicalPath, spec := m.contents }

private def modulesFor (tree : AuthoredSpec.Tree) (chunk : String) : Array SelectorCandidates.ModuleSpec :=
  (tree.modules.toList.filterMap fun m =>
    if m.chunk == chunk then some (moduleSpec m) else none).toArray

/-- Couple the original declaration to the result certified from that exact
input, including the helper expansion and the final residual ownership. -/
private structure CertifiedChunk (loaded : AuthoredSpec.Tree) (files : GraphInput) where
  file : String
  spec : SelectorCandidates.ChunkProgram
  modules : spec.modules = modulesFor loaded spec.chunk
  imports : spec.chunkImports = (loaded.config.chunkImports.find? (·.1 == spec.chunk)).map (·.2)
  priority : spec.importOrder = ((loaded.config.importOrder.find? (·.1 == spec.chunk)).map (·.2)).getD #[]
  routing : spec.mode = (Std.HashMap.ofList loaded.config.unassignedMode.toList).getD spec.chunk .inlineInEntry
  origin : SelectorResolution.WithOrigins files file spec

private def CertifiedChunk.declaration {loaded files} (c : CertifiedChunk loaded files) : SelectorRealization.Declaration :=
  ⟨c.file, c.spec, !c.origin.checked.remaining.isEmpty⟩

/-- Each original module (including all its selectors, annotations and
imports) occurs intact in the input to the certified resolver. -/
private theorem modulesConsumed {files loaded} {sources : List (CertifiedChunk loaded files)}
    (consumed : sources.map (·.spec.chunk) = declaredChunks loaded)
    (m : AuthoredSpec.TreeModule) (present : m ∈ loaded.modules.toList) :
    ∃ c ∈ sources, c.spec.chunk = m.chunk ∧ moduleSpec m ∈ c.spec.modules.toList := by
  have mem : m.chunk ∈ sources.map (·.spec.chunk) := by
    rw [consumed, declaredChunks, List.mem_eraseDups]
    exact List.mem_append_left _ (List.mem_append_left _ (List.mem_append_left _ (List.mem_map.mpr ⟨m, present, rfl⟩)))
  obtain ⟨c, found, chunk⟩ := List.mem_map.mp mem
  refine ⟨c, found, chunk, ?_⟩
  rw [c.modules, chunk, modulesFor, List.toList_toArray]
  exact List.mem_filterMap.mpr ⟨m, present, by simp⟩

/-- Explain the effective policy and the units assigned without a direct
selector. Use the certified pre-expansion claims, not a second helper scan. -/
private def CertifiedChunk.decisions {loaded files} (c : CertifiedChunk loaded files) : Json :=
  let checked := c.origin.checked
  let chunk := c.spec.chunk
  let owners := checked.chunk.placement.ownership.owners
  let mode := match c.spec.mode with
    | .inlineInEntry => "inline_in_entry"
    | .catchallFile _ => "catchall_file"
    | .perAtomicGroup => "per_atomic_group"
    | .coarseAtomicGroups _ => "coarse_atomic_groups"
  let helpers := (SelectorResolution.pins checked.modules).filterMap fun pin => do
    let [unit] := checked.index.getD pin.binding [] | none
    guard (!c.origin.taken.contains unit)
    return Json.mkObj [("owner", .str pin.owner), ("binding", .str pin.binding), ("unit", Lean.toJson unit)]
  let modules := c.spec.modules.map fun m =>
    let owner := m.canonicalPath.getD m.path
    Json.mkObj [("owner", .str owner), ("emitted", .bool (owners.contains owner)),
      ("privateHelpers", .bool m.spec.privateHelpers)]
  Json.mkObj [("chunk", .str chunk), ("file", .str c.file), ("mode", .str mode),
    ("defaultMode", .bool (!loaded.config.unassignedMode.any (·.1 == chunk))),
    ("catchall", Lean.toJson c.spec.mode.catchall), ("residualUnits", Lean.toJson checked.remaining),
    ("privateHelpers", Lean.toJson helpers), ("modules", Lean.toJson modules),
    ("priority", Lean.toJson c.spec.importOrder), ("owners", Lean.toJson owners)]

private def layoutDecisions {loaded files} (sources : List (CertifiedChunk loaded files)) : Json :=
  let active := Std.HashSet.ofList (sources.map (·.spec.chunk))
  let inactive := (loaded.config.unassignedMode.toList.map (·.1) ++
    loaded.config.importOrder.toList.map (·.1)).eraseDups.filter (!active.contains ·)
  Json.mkObj [("chunks", Lean.toJson (sources.map CertifiedChunk.decisions)),
    ("unchangedChunks", Lean.toJson inactive)]

/-- One publication contract for the staged files, their decoder and any callback. -/
private structure AuthoredPublication
    {files : GraphInput} {init : GraphState} {existing : List String}
    {facts : SelectorReadback.Facts} {enabled : Bool}
    (guarantees : ReportSink) (loaded : AuthoredSpec.Tree)
    (sources : List (CertifiedChunk loaded files)) (bindings : List Resolved.ChunkModule)
    {run : SelectorReadback.Selection init existing}
    (plan : SelectorRealization.Plan run facts enabled)
    (tree : Readback) (actual : Except String CoreJS.Program) : Prop where
  consumed : sources.map (·.spec.chunk) = declaredChunks loaded
  modules : ∀ m ∈ loaded.modules.toList,
    ∃ c ∈ sources, c.spec.chunk = m.chunk ∧ moduleSpec m ∈ c.spec.modules.toList
  inventory : SelectorRealization.ExactFiles (sources.map (·.origin.checked)) tree
  requests : ∃ rows, SelectorRealization.declaredRequests (sources.map CertifiedChunk.declaration) bindings = .ok rows ∧
    ∀ pair ∈ rows, SelectorRealization.fileRequests tree pair.1 = .ok pair.2
  staged : SelectorRealization.Staged (sources.map (·.origin.checked)) run plan tree actual
  registered : ∀ config, guarantees.callback = some config →
    RegistrationConfig.Selected guarantees.expected plan config actual

/-- Check intent before emission and close the certificate on the staged bytes. -/
private def verifyAuthored {ps entry}
    {files : GraphInput} {init : GraphState} {existing : List String}
    {facts : SelectorReadback.Facts} {enabled : Bool}
    (guarantees : ReportSink) (loaded : AuthoredSpec.Tree)
    (sources : List (CertifiedChunk loaded files)) (bindings : List Resolved.ChunkModule)
    (layout : Resolved.CompleteLayout) {run : SelectorReadback.Selection init existing}
    (plan : SelectorRealization.Plan run facts enabled)
    (initialized : GraphState.init ps entry files = .ok init) :
    IO (∀ tree actual, actual = .ok plan.names.state.checked.program →
      (files.standIns = [] → GraphRealization.FullDecode files plan.names.state tree actual) →
      GraphReport guarantees plan.names.state →
      Except String (PLift (AuthoredPublication guarantees loaded sources bindings plan tree actual ∧
        plan.names.state.Readback guarantees.placementOnly actual))) := do
  let authored := sources.map (·.origin.checked)
  let .isTrue consumed := (inferInstance : Decidable (sources.map (·.spec.chunk) = declaredChunks loaded)) |
    throw (IO.userError "certified chunks differ from the authored roster")
  let inputs := sources.map CertifiedChunk.declaration
  let names := plan.names
  let ⟨resolved⟩ ← IO.ofExcept (SelectorRealization.checkDeclarations inputs bindings layout)
  let ⟨covered⟩ ← IO.ofExcept (SelectorCoverage.check authored run)
  let ⟨agree⟩ ← IO.ofExcept (SelectorReadback.checkExecution covered.rows
    (SelectorReadback.operations run.steps.toList) names.state)
  let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained authored run.moves = true)) |
    throw (IO.userError "accepted move differs from the authored binding or alias")
  let ⟨permitted⟩ ← show IO (PLift (∀ config, guarantees.callback = some config →
      guarantees.authored = true ∧ guarantees.placementOnly = false ∧ files.standIns = [] ∧
      guarantees.expected = none)) from do
    match selected : guarantees.callback with
    | none => return ⟨by simp [selected]⟩
    | some _ =>
      let .isTrue full := (inferInstance : Decidable (guarantees.authored = true ∧
          guarantees.placementOnly = false ∧ files.standIns = [])) |
        throw (IO.userError "selector registration requires certified, fully lowered modules")
      let .isTrue pinned := (inferInstance : Decidable (guarantees.expected =
          none)) |
        throw (IO.userError "accepted callback IDs differ from the retained selector operations")
      return ⟨fun _ _ => ⟨full.1, full.2.1, full.2.2, pinned⟩⟩
  return fun tree actual read fullDecode report => do
    let ⟨inventory⟩ ← SelectorRealization.checkFiles authored tree
    let ⟨requests⟩ ← SelectorRealization.checkRequests layout tree
    let ⟨staged⟩ ← SelectorRealization.stage initialized plan covered agree kept tree actual read
      (fun full => GraphRealization.checkSites files init names.state tree full (fullDecode full))
    -- Only the full path proved the installation during physical readback.
    let ⟨verified⟩ ← if full : files.standIns = [] then
        pure (PLift.up ((staged.files full).readback report.matched))
      else names.state.checkReadback read report.matched
    return ⟨⟨consumed, modulesConsumed consumed, inventory, resolved.emitted requests, staged, by
      intro config selected
      obtain ⟨route, certified, full, pinned⟩ := permitted config selected
      obtain ⟨v, shared⟩ := report.registered config selected
      exact RegistrationConfig.selected staged full pinned (report.matched certified) v (shared route)⟩, verified⟩

/-- Apply selector placements derived from the exact `GraphInput` the caller supplies. -/
private def applyResolved (promises : List CoreJS.HostPromise) (name : String)
    (root out work : System.FilePath) (files : GraphInput) (loaded : AuthoredSpec.Tree)
    (sources : List (CertifiedChunk loaded files))
    (chunkModules : List Resolved.ChunkModule)
    (maxImportDepth : Option Nat) (renameMembers : Bool)
    (originalParse : Option NativeJs.ResolvedProgram)
    (report : IO.Ref Receipt.History) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) : IO (Completion guarantees true) := do
  let decisions := layoutDecisions sources
  let record (history : Receipt.History) := report.set { history with layoutDecisions := some decisions }
  record {}
  let authored := sources.map (·.origin.checked)
  let chunks := authored.map (·.chunk)
  let layout ← IO.ofExcept (Resolved.complete chunks chunkModules)
  let steps ← IO.ofExcept (Resolved.planSteps files layout)
  let batch := Receipt.batch steps
  let resolved := batch.moves.map Prod.snd
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (resolved.map (·.operation.target)).filterM fun (target : String) => (root / target).pathExists
  let initResult ← IO.ofExcept (show Except String { s // GraphState.init promises name files = .ok s } from
    match GraphState.init promises name files with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  let init := initResult.val
  -- Scan only chunks reached by a rename, sharing one scan across all edits to that chunk.
  let chunkFacts : Std.HashMap String (Thunk RenameFacts) := Std.HashMap.ofList <| files.files.toList.filterMap
    fun (file, _, _) => if chunks.any (·.file == file.name) then
        some (file.name, Thunk.mk fun _ => RenameFacts.ofNodes file.nodes)
      else none
  let facts (file : GraphModule) : RenameFacts :=
    match chunkFacts[file.name]? with
    | some facts => facts.get
    | none => RenameFacts.ofNodes file.nodes
  let publish
      (run : SelectorReadback.Selection init existing)
      (plan : SelectorRealization.Plan run facts renameMembers) (levels : List (Nat × Level)) := do
    let names := plan.names
    let verify ← verifyAuthored guarantees loaded sources chunkModules layout plan initResult.property
    let ⟨evidence, source⟩ ← names.state.report guarantees levels
    let comments ← IO.ofExcept (SpecComments.ofAuthored authored)
    publishGraph (comments := comments) guarantees ⟨names.state, evidence, source⟩ files out work maxImportDepth originalParse
      (AuthoredPublication guarantees loaded sources chunkModules plan) verify
  -- Diagnostics only: explain a refusal's back edges with the resolver's ownership.
  let explainLog {σ : Type} (result : Except LogRefusal σ) : Except String (Except LogRefusal σ) :=
    match result with
    | .ok state => pure (.ok state)
    | .error r => do
      let why ← Resolved.explainRefusal chunks resolved r.refusal
      return .error { r with refusal := why }
  let result ← IO.ofExcept (explainLog (SelectorReadback.execute init existing steps))
  if let .error _ := result then
    record { moves := batch.moves, rejected := batch.check }
  let (run, found) ← ofLog refusal result
  record batch.history
  -- Renames are numbered after all owners and import-only requests.
  let plan ← ofLog refusal ((SelectorRealization.planEdits run facts renameMembers).mapError
    fun (i, why) => { operation := batch.count + i, refusal := Refusal.ofReason why.reason })
  record (batch.history plan.names.kept.toList)
  return ← publish run plan (numberLevels (batch.check.toList.map (·.ids.head!)) found)

/-- Resolve authored selectors against the very same ASTs used by Operations.
The resulting placements stay in memory throughout the matching and move path. -/
private def runAuthored (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule)
    (standIns : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (report : IO.Ref Receipt.History) (refusal : IO.Ref (Option LogRefusal))
    (selectorFailure : IO.Ref (Option Json)) (guarantees : ReportSink) : IO (Completion guarantees true) := do
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let parsed ← loadModule path (collectConstructorOffsets := guarantees.frameMap.isSome)
    (identifierSpans := renameMembers)
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (validateModulePaths [name])
  let root := path.parent.getD "."
  -- Resolution filters import priority to owners with claims. Check the
  -- roster first, including chunks missing from the loaded tree entirely.
  let loaded := Std.HashSet.ofList (tree.modules.toList.map fun m => (m.chunk, m.canonicalPath))
  let modes := Std.HashMap.ofList tree.config.unassignedMode.toList
  for (chunk, mode) in tree.config.unassignedMode do
    if let .coarseAtomicGroups owners := mode then
      for owner in owners do
        unless loaded.contains (chunk, owner) do
          throw (IO.userError s!"{chunk}::{owner}: complete_partial_atomic_groups_for names a missing selector module (.yaml)")
  for (chunk, owners) in tree.config.importOrder do
    for owner in owners do
      unless loaded.contains (chunk, owner) || (modes[chunk]?.bind (·.catchall)) == some owner do
        throw (IO.userError s!"{chunk}::{owner}: import_order names a missing selector module (.yaml)")
  let sources := declaredChunks tree
  unless Resolved.ChunkModule.lookup chunkModules tree.config.mainChunkId == some name do
    throw (IO.userError s!"main chunk {tree.config.mainChunkId} must bind the entry {name}")
  let boundSources ← sources.mapM fun chunk => do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    pure file
  unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
  let files ← discover entry deps root standIns boundSources
    (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap guarantees.frameMap.isSome guarantees.deployment.profile
  let files := { files with repeatSelections := true }
  let fromSelector {α : Type} (r : Except SelectorOutput.SelectorRefusal α) : IO α := do
    match r with
    | .ok x => return x
    | .error failure =>
      selectorFailure.set failure.selectorFailure
      throw (IO.userError failure.reason)
  let mut certified : List (CertifiedChunk tree files) := []
  for chunk in sources do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    let some (source, _, _) := files.files.find? (fun (source, _, _) => source.name == file)
      | throw (IO.userError s!"chunk {chunk}: module {file} is not reached from the entry")
    if files.standIns.contains file then throw (IO.userError s!"chunk {chunk}: module {file} is an opaque stand-in")
    let modules := modulesFor tree chunk
    let digest := Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 source.source.toUTF8)
    let priority := (tree.config.importOrder.find? fun (id, _) => id == chunk).map (·.2) |>.getD #[]
    let chunkImports := (tree.config.chunkImports.find? (·.1 == chunk)).map (·.2)
    let input : SelectorCandidates.ChunkProgram := {
      chunk
      program := source.ast
      modules
      sourceSha256 := some digest
      importOrder := priority
      chunkImports
      mode := modes.getD chunk .inlineInEntry
    }
    if modules.isEmpty && chunkImports.isNone && input.mode.isInline then
      throw (IO.userError s!"missing chunk_imports.{chunk}; write [] for no requests")
    let origin ← fromSelector (SelectorResolution.certifyWithOriginsDetailed files file input)
    certified := ⟨file, input, rfl, rfl, rfl, rfl, origin⟩ :: certified
  applyResolved promises name root out work files tree certified.reverse chunkModules
    maxImportDepth renameMembers parsed.resolvedWithSpans report refusal guarantees

private partial def resolvedArgs (acc : RawResolvedArgs) : List String → Except String (RawResolvedArgs × List String)
  | "--sequential" :: _ | "--exclude" :: _ => throw "authored specs require one complete batch; edit the spec instead"
  | "--spec-config" :: file :: rest => do
    if acc.specConfig.isSome then throw "--spec-config can be specified only once"
    resolvedArgs { acc with specConfig := some file } rest
  | "--modules-root" :: dir :: rest => do
    if acc.modulesRoot.isSome then throw "--modules-root can be specified only once"
    resolvedArgs { acc with modulesRoot := some dir } rest
  | "--modules-manifest" :: file :: rest => do
    if acc.modulesManifest.isSome then throw "--modules-manifest can be specified only once"
    resolvedArgs { acc with modulesManifest := some file } rest
  | "--chunk" :: id :: rest => resolvedArgs { acc with chunks := acc.chunks.push id } rest
  | rest => pure (acc, rest)

private def usage : String :=
  "usage: operations [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "operations [FLAGS] AST.json OPERATION.json, or operations [FLAGS] [--renames=on|off] " ++
    "--spec-config CONFIG.yaml --modules-root DIR [--modules-manifest FILE.json] " ++
    "(--chunk ID=MODULE)+ ENTRY.js OUT; " ++
    "FLAGS are --placement-only, --frame-map, --lower-all, --keep-going, --host-promise ID (repeatable), --browser-empty-import-map, " ++
      "--deployment FILE.json, --callback-registration FILE.json, --reference-fresh-global KEY, " ++
      "--reference-absent-global NAME, --reference-error-realm node|standard, --reference-string-compilation, " ++
      "--max-import-depth N, --reference-budget-ms N and --report-exchanges"

/-- The verdict field listing every host promise in force: the given ones and what they imply. -/
private def hostPromisesJson (a : CoreJS.HostPromises) : Json :=
  .arr (a.entries.map fun (p, impliedBy) =>
    Json.mkObj [("id", .str p.id), ("text", .str p.text),
      ("impliedBy", match impliedBy with | some id => .str id | none => .null)]).toArray

/-- Leading flags. -/
private structure Flags where
  placementOnly : Bool := false
  frameMap : Bool := false
  reportExchanges : Bool := false
  standIns : Bool := true
  keepGoing : Bool := false
  /-- `--renames=on|off`, for authored selector inputs. -/
  renames : Option Bool := none
  host : CoreJS.HostPromises := {}
  deployment : Option System.FilePath := none
  freshGlobals : List String := []
  absentGlobals : List String := []
  errorRealm : Option CoreJS.ErrorRealmSnapshot := none
  allowCompilation : Bool := false
  callback : Option System.FilePath := none
  /-- `--browser-empty-import-map`: require a native browser without effective import mappings. -/
  emptyMap : Bool := false
  /-- `--max-import-depth N`: refuse to emit an output deeper than `N` nested modules. -/
  maxImportDepth : Option Nat := none
  /-- `--reference-budget-ms N`: the reference run's wall-clock budget (`ReferenceRun.bounded`). -/
  referenceBudgetMs : UInt32 := 20000

/-- Leading `--lower-all`, `--keep-going`, `--renames=on|off`, `--host-promise ID` (repeatable),
`--browser-empty-import-map`, `--deployment FILE.json`, `--callback-registration FILE.json`, `--max-import-depth N`,
`--reference-budget-ms N`, and `--report-exchanges`, in any order. -/
private partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--placement-only" :: rest => flags { acc with placementOnly := true } rest
  | "--frame-map" :: rest => flags { acc with frameMap := true } rest
  | "--report-exchanges" :: rest => flags { acc with reportExchanges := true } rest
  | "--lower-all" :: rest => flags { acc with standIns := false } rest
  | "--keep-going" :: rest => flags { acc with keepGoing := true } rest
  | "--browser-empty-import-map" :: rest => flags { acc with emptyMap := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--host-promise" :: id :: rest => do
    flags { acc with host := ← acc.host.add (← CoreJS.HostPromise.ofId id) } rest
  | "--reference-string-compilation" :: rest => do
    if acc.allowCompilation then throw "--reference-string-compilation can be specified only once"
    flags { acc with allowCompilation := true } rest
  | "--reference-absent-global" :: name :: rest => do
    unless FreshGlobal.optionalHost name do throw "expected an optional host global name"
    if acc.absentGlobals.contains name then throw "duplicate absent global name"
    flags { acc with absentGlobals := acc.absentGlobals ++ [name] } rest
  | "--reference-fresh-global" :: key :: rest => do
    unless FreshGlobal.eligible key do throw "expected a private fresh global name"
    if acc.freshGlobals.contains key then throw "duplicate fresh global name"
    flags { acc with freshGlobals := acc.freshGlobals ++ [key] } rest
  | "--reference-error-realm" :: name :: rest => do
    if acc.errorRealm.isSome then throw "--reference-error-realm can be specified only once"
    let snapshot ← match name with
      | "node" => pure CoreJS.ErrorRealmSnapshot.node
      | "standard" => pure CoreJS.ErrorRealmSnapshot.standard
      | _ => throw "expected --reference-error-realm node or standard"
    flags { acc with errorRealm := some snapshot } rest
  | "--callback-registration" :: file :: rest => do
    if acc.callback.isSome then throw "--callback-registration can be specified only once"
    flags { acc with callback := some file } rest
  | ["--callback-registration"] => throw "expected --callback-registration FILE.json"
  | "--deployment" :: file :: rest => do
    if acc.deployment.isSome then throw "--deployment can be specified only once"
    flags { acc with deployment := some file } rest
  | ["--deployment"] => throw "expected --deployment FILE.json"
  | "--max-import-depth" :: n :: rest => do
    let some limit := n.toNat? | throw s!"expected --max-import-depth N, got {n}"
    flags { acc with maxImportDepth := some limit } rest
  | "--reference-budget-ms" :: n :: rest => do
    let some ms := n.toNat? | throw s!"expected --reference-budget-ms N, got {n}"
    if h : ms < UInt32.size then
      flags { acc with referenceBudgetMs := UInt32.ofNatLT ms h } rest
    else
      throw s!"--reference-budget-ms exceeds {UInt32.size - 1}: {n}"
  | arg :: rest =>
    if arg.startsWith "--renames" then throw s!"expected --renames=on or --renames=off, got {arg}"
    else pure (acc, arg :: rest)
  | [] => pure (acc, [])

/-- Certified mode requires exact equivalence and normal entry execution.
Exit codes: 0 when every operation is accepted, 2 when `--keep-going`
published the accepted operations and refused others, 1 when nothing was
published (a refused input, operation log or output, or every operation refused).

An authored placement with a `startup` deployment section also requires
normal startup and matching observations in that deployment before publication.
Its evidence is reported only after the output passes readback. -/
def main (args : List String) : IO UInt32 := do
  let kept ← IO.mkRef ({} : Receipt.History)
  let refusal ← IO.mkRef (none : Option LogRefusal)
  let selectorFailure ← IO.mkRef (none : Option Json)
  let reported ← IO.mkRef (none : Option Report)
  -- Graph dependencies that no operation names as a source are read as
  -- opaque stand-ins (`CoreJS.StandIn`); `--lower-all` lowers them instead.
  let (flagged, args) ← match flags {} args with
    | .ok parsed => pure parsed
    | .error why =>
      IO.println (verdict "rejected" [("reason", .str why)]).compress
      return 1
  let authored := args.head? == some "--spec-config"
  let registration ← try
    flagged.callback.mapM fun file => do
      if flagged.deployment.isSome || flagged.errorRealm.isSome || !flagged.host.entries.isEmpty || flagged.emptyMap ||
          flagged.placementOnly || (if authored then !args.contains "--chunk" || flagged.allowCompilation
            else args.length != 3) then
        throw (IO.userError "callback registration requires an atomic certified source log without other hosts")
      IO.ofExcept (RegistrationConfig.parseLog (← readJson file) flagged.keepGoing)
    catch e =>
      IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
      return 1
  let callback := registration.map Prod.fst
  let expected := registration.bind Prod.snd
  if flagged.errorRealm.isSome && flagged.deployment.isSome then
    IO.println (verdict "rejected" [("reason", .str "--reference-error-realm conflicts with --deployment")]).compress
    return 1
  let deployment ← try
    match flagged.deployment with
    | none => pure (Deployment.reference flagged.errorRealm flagged.allowCompilation flagged.freshGlobals flagged.absentGlobals)
    | some file =>
      let json ← readJson file
      let deployment ← IO.ofExcept ((Deployment.parse json).mapError fun error => s!"{file}: {error}")
      if let .window window := deployment then
        if flagged.host.given.contains CoreJS.HostPromise.ecmascriptGlobal then
          throw (IO.userError "ecmascript-global conflicts with the Window deployment globalThis binding")
        let facts := CoreJS.HostPromise.premisesFor (flagged.host.entries.map Prod.fst)
        IO.ofExcept (window.checkPromises facts)
      pure deployment
    catch e =>
      IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
      return 1
  unless flagged.freshGlobals.isEmpty && flagged.absentGlobals.isEmpty do
    if flagged.deployment.isSome || flagged.callback.isSome || !FreshGlobal.compatible
        flagged.host.given (flagged.freshGlobals ++ flagged.absentGlobals) flagged.allowCompilation then
      IO.println (verdict "rejected" [("reason", .str "global observations require an isolated reference world")]).compress
      return 1
  let { keepGoing, host, emptyMap, .. } := flagged
  let standIns := flagged.placementOnly && flagged.standIns
  let frameMap ← IO.mkRef (none : Option Json)
  let guarantees : ReportSink :=
    { budgetMs := flagged.referenceBudgetMs, report := reported
      frameMap := if flagged.frameMap then some frameMap else none
      placementOnly := flagged.placementOnly, reportExchanges := flagged.reportExchanges, deployment, callback,
      authored, expected }
  let promises := host.given
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let fields := fields ++ [("mode", .str (if flagged.placementOnly then "placement-only" else "certified-startup"))]
    let fields := if flagged.absentGlobals.isEmpty then fields else
        fields ++ [("referenceAbsentGlobals", Lean.toJson flagged.absentGlobals)]
    let fields := if flagged.freshGlobals.isEmpty then fields else
        fields ++ [("referenceFreshGlobals", Lean.toJson flagged.freshGlobals)]
    let fields := if host.entries.isEmpty then fields else fields ++ [("hostPromises", hostPromisesJson host)]
    let fields := fields ++ callback.toList.map fun spec => ("callbackRegistration", Lean.toJson spec)
    let fields := if flagged.allowCompilation then
        fields ++ [("referenceStringCompilation", .bool true)] else fields
    let fields := fields ++ flagged.errorRealm.toList.map fun snapshot =>
      ("referenceErrorRealm", Json.str (match snapshot with
        | .node => "node" | .standard => "standard" | .chromium => "chromium"))
    let fields := fields ++ deployment.json?.toList.map fun json => ("deployment", json)
    let fields := if emptyMap then fields ++ [("browserEmptyImportMap", .bool true)] else fields
    let checked ← kept.get
    let refusalField (name : String) (refused : Option LogRefusal) : List (String × Json) :=
      (refused.map fun r => [(name, Json.mkObj (("operation", Lean.toJson r.operation) :: r.refusal.fields))]).getD []
    let fields := fields ++ refusalField "refusal" (← refusal.get)
    let selectorFailureFields := match ← selectorFailure.get with
      | none => []
      | some diagnostics => [("selectorFailure", diagnostics)]
    let fields := fields ++ selectorFailureFields
    let fields := fields ++ checked.fields keepGoing
    let fields := if args.head? == some "--spec-config" then
        fields ++ [("renameMembers", .bool (flagged.renames.getD false))] else fields
    -- Each check relates its layout to the original, so the published output has the last one's strength.
    let fields := match ← reported.get with
      | none => fields
      | some { strength, proved, reference, startupBlocker, allOutcomesFailure } =>
        let fields := fields ++ startupBlocker.toList.map fun b => ("startupBlocker", Json.str b)
        fields ++ [("guarantee", .str strength.label), ("guarantees", .arr (proved.map Proved.toJson).toArray),
          ("reference", reference)] ++ allOutcomesFailure.toList.map fun failure =>
          ("allOutcomesFailure", failure.toJson flagged.reportExchanges)
    return fields
  let finish {physical} (done : Completion guarantees physical) (extra : List (String × Json)) : IO UInt32 := do
    let refusedAny := !(← kept.get).refused.isEmpty
    let fields := extra ++ [("modules", Lean.toJson (done.program.modules.map (·.name)))]
    let evidence := if strict : guarantees.placementOnly = false then
        [("certificateStartup", (done.startup strict).val)]
      else done.preview.toList.map fun receipt => ("previewMachineGuarantee", .str receipt.val.label)
    let evidence := evidence ++ (← frameMap.get).toList.map fun result => ("frameMap", result)
    IO.println (verdict (if refusedAny then "partial" else "accepted") (← report (fields ++ evidence))).compress
    return if refusedAny then 2 else 0
  try
    if let .nodeVm _ := deployment then
      unless promises.contains .ecmascript && promises.contains .ecmascriptGlobal do
        throw (IO.userError "node-isolated-vm requires ecmascript and ecmascript-global")
      if flagged.allowCompilation || promises.contains .windowStartup || emptyMap then
        throw (IO.userError "node-isolated-vm conflicts with --reference-string-compilation and browser settings")
    if let .nodeNativeSource _ := deployment then
      if promises.contains .ecmascriptGlobal then
        throw (IO.userError "node-native-source conflicts with the isolated ecmascript-global realm")
      if promises.contains .windowStartup then
        throw (IO.userError "node-native-source conflicts with the window-startup promise")
    if let .standalone := deployment then
      unless host.entries.isEmpty do
        throw (IO.userError "standalone-ecmascript has writable globals and does not accept --host-promise")
      if emptyMap then throw (IO.userError "standalone-ecmascript does not assume a browser import map")
      if flagged.placementOnly then throw (IO.userError "standalone-ecmascript requires certified startup")
    unless (CoreJS.HostPromise.globalAbsentRootKeys promises).isEmpty || promises.contains .ecmascriptGlobal do
      throw (IO.userError "global-property-undefined requires --host-promise ecmascript-global")
    if promises.contains .ecmascriptGlobal && !promises.contains .ecmascript then
      throw (IO.userError "ecmascript-global requires --host-promise ecmascript")
    if flagged.allowCompilation && !promises.contains .ecmascriptGlobal then
      throw (IO.userError "--reference-string-compilation requires --host-promise ecmascript-global")
    if args.head? == some "--spec-config" then
      if keepGoing then throw (IO.userError "--keep-going is only available for raw operation logs")
      let (rawOptions, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let options ← IO.ofExcept (ResolvedArgs.validate rawOptions)
      if deployment.startup?.isSome && standIns then
        throw (IO.userError "deployment startup requires --lower-all and an atomic authored placement")
      let mut bound : Std.HashMap String String := {}
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let chunkModules : List Resolved.ChunkModule := bound.toList.map fun (chunk, module) => { chunk, module }
      -- A chunk binding names its module for authored `chunk:` import entries.
      let outDir ← IO.ofExcept (outputDirectory out)
      let renameMembers := flagged.renames.getD false
      let done ← IO.FS.withTempDir fun work => do
        let tree ← AuthoredSpec.loadTree options.config options.modulesRoot options.modulesManifest
        runAuthored promises emptyMap entry outDir work tree chunkModules standIns
          flagged.maxImportDepth renameMembers kept refusal selectorFailure guarantees
      return ← finish done []
    if deployment.startup?.isSome then
      throw (IO.userError "deployment startup replay requires an authored selector spec")
    if flagged.renames.isSome then throw (IO.userError "--renames requires --spec-config")
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError usage)
    let log ← readJson operationPath
    let requests ← IO.ofExcept (Operation.parseLog log)
    let rows := match log with
      | .arr rows => rows
      | _ => #[]
    let record (refused : List LogRefusal) : IO Unit := do
      kept.set {
        checks := (requests.zipIdx 1).filterMap fun (request, n) =>
          if refused.any (·.operation == n) then none else some ⟨[n], request⟩
        refused := refused.map fun r => refusalJson r rows[r.operation - 1]! }
    let done ← IO.FS.withTempDir fun work =>
      match (motive := (path : Option String) → IO (Completion guarantees path.isSome)) output with
      | none => do
        if flagged.frameMap then throw (IO.userError "--frame-map needs an output directory")
        if keepGoing then throw (IO.userError "--keep-going needs an output directory")
        let ast ← readProgram sourcePath
        let some module := requests.head?.bind (·.modules.head?) |
          throw (IO.userError "expected at least one operation")
        -- The AST has no file path. The first operation's module names the input.
        let file ← IO.ofExcept (GraphModule.fromAST module ast)
        let graph : GraphInput := {
          absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
          emptyMap
          profile := deployment.profile }
        let input ← IO.ofExcept (graph.push file)
        let ⟨(graph, _), _⟩ ← checkedGraphLog promises module input requests [] false refusal guarantees record
        return ⟨graph.val.checked.program, none, fun strict =>
          ⟨guarantees.normalStartup, .ast graph (graph.property.matched strict)⟩⟩
      | some path => do
        let out ← IO.ofExcept (outputDirectory path)
        runSource promises emptyMap sourcePath out work requests standIns keepGoing flagged.maxImportDepth refusal guarantees
          record expected
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    finish done single
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end EsmSplit.Approaches.Operations

/-- Exit explicitly: a reference run given up after its budget may still be running. -/
def main (args : List String) : IO UInt32 := do
  let code ← EsmSplit.Approaches.Operations.main args
  (← IO.getStdout).flush
  IO.Process.exit code.toUInt8
end

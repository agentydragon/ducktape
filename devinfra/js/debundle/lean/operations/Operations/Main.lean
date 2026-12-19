module

public import Operations.ScheduleReport
public import Operations.Deployment
public import Operations.DeploymentRequest
public import Operations.DeploymentStartup
public import Operations.StartupTransfer
public import Operations.Discover
public import Operations.Graph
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
public import Operations.SlicePlacement
public import Operations.SelectorRealization
public import Operations.SelectorResolution
public import Operations.SelectorSpecTree
public import Operations.UnitTrace
public import Hash.Sha256.Fast
public import Hash.Sha256.Hex
public import EsmSplit.CoreJS.ConstructedOutput
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.ESTreeEmit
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
  forFiles : Thunk (Except String (PLift (sink.placementOnly = false → proof.OrderedFamily after)))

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
    return ⟨by simp [preview], Thunk.mk fun _ => .ok ⟨by simp [preview]⟩⟩
  -- A stopped execution is a startup failure at every proof strength.
  -- Report the unsupported operation even when the layout is also too weak.
  let ⟨completed, exactProof⟩ ← IO.ofExcept (run.strictSource strength)
  -- A conditional exchange can run its prefix; bound that work too.
  let installed ← IO.ofExcept candidate
  let layout : CheckedSchedule ps before after := ⟨⟨original, installed⟩, proof⟩
  let transfer := Task.spawn (prio := .dedicated) fun _ =>
    match hit : checkStartupAt completed layout exactProof with
    | .error reason => Except.error reason
    | .ok ⟨matched⟩ =>
      Except.ok (show StartupReport sink proof (StartupAt ps before after display w referenceFuel) from
        ⟨fun _ => matched, Thunk.mk fun _ => do
          let ⟨family⟩ ← layout.publicationFamily (completed := completed) (level := exactProof)
            (by rw [hit]; rfl)
          return ⟨fun _ => family⟩⟩)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep sink.budgetMs)
  IO.ofExcept (← IO.waitAny [transfer,
    timer.map fun _ => .error "startup transfer exceeded its wall-clock budget"])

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
  return ⟨fun strict => ⟨_, _, checked.matched strict⟩, checked.forFiles⟩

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
  return (⟨fun strict => ⟨_, _, checked.matched strict⟩, checked.forFiles⟩,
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

/-- The program to print and the original source data required for readback. -/
private structure OutputLayout where
  profile : CoreJS.HostProfile
  program : CoreJS.Program
  parts : List OutputPart
  nodes : CoreJS.LinkedInput.OriginalUnits
  /-- Restore the original binding identities in a reread module. -/
  restore : String → ESTree.Program → ESTree.Program
  /-- Original paths, where location-dependent units can stay. -/
  pinned : List String
  standIns : List CoreJS.Module := []
  literalWriter : Option LiteralWriterRoute.Request := none

private def OutputLayout.physical (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodePhysical files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

private def OutputLayout.decode (layout : OutputLayout) (absentKeys : List String) (emptyMap : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodeConstructedOutput files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap

/-- Restore the files of this particular physical readback. Its import-write
reports and the raw program in the publication receipt refer to one tree. -/
private def OutputLayout.restoredFiles (layout : OutputLayout) (tree : Readback) : ESTree.Files :=
  tree.files.foldl (init := {}) fun files name p => files.insert name (layout.restore name p)

private def publish (layout : OutputLayout) (out work : System.FilePath)
    (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (frameMap : Option (IO.Ref (Option Json)))
    (post : Readback → Except String CoreJS.Program → Prop)
    (checkReadback : (tree : Readback) → (actual : Except String CoreJS.Program) → actual = .ok layout.program →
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
        let actual := CoreJS.ConstructedOutput.finish layout.standIns raw
        let ⟨same⟩ ← CoreJS.ConstructedOutput.checkDecodedOutput actual program
        let ⟨writes⟩ ← LiteralWriterRoute.account layout.literalWriter readback.writtenImports raw program
        let ⟨evidence⟩ ← checkReadback readback actual same
        return ⟨readback, writes, evidence⟩
      if verified.isOk then
        if let some sink := frameMap then sink.set (some (← FrameMap.build parts nodes layout.pinned program readback files))
      pure verified
  IO.ofExcept result

private abbrev OutputLayout.For (state : GraphState) :=
  { layout : OutputLayout // layout.program = state.checked.program }

private def graphOutput (state : GraphState) (profile : CoreJS.HostProfile)
    (parsed : Option NativeJs.ResolvedProgram := none) (comments : SpecComments.Comments := {}) :
    IO (OutputLayout.For state) := do
  let graph := state.checked
  let mut parts := #[]
  let mut offset := 0
  for part in graph.parts do
    let file := part.file
    let verbatim := match part.modules with
      | [m] => part.renames.isEmpty && m.imports == part.original.imports
      | _ => false
    let (programs, placed) ← if verbatim then pure ((∅ : ESTree.Files).insert file.name file.ast, {})
      else IO.ofExcept (ESTreeEmit.coreProgramsPlaced ⟨file.name, part.modules⟩ graph.nodes file.source
          (some file.name) part.renames.display)
    -- A comment describes the unit at its ordinal in the source file; check that this
    -- graph unit is that node before printing the comment above it.
    if comments.units.any (·.1 == file.name) then
      for (_, units) in placed.toList do
        for (id, _) in units do
          unless id ≥ offset && graph.nodes[id]? == file.nodes[id - offset]? do
            throw (IO.userError s!"{file.name}: unit {id} is not ordinal {id - offset} of its source")
    let leading := placed.foldl (init := {}) fun acc name units =>
      let text := SpecComments.leading comments file.name name offset units
      if text.isEmpty then acc else acc.insert name text
    offset := offset + file.nodes.size
    let output : OutputPart :=
      { programs := programs
        source := file.source
        sourceNodes := file.nodes
        constructorOffsets := file.constructorOffsets
        verbatim := verbatim
        writtenImports := file.writtenImports
        standIn := part.standIn
        renames := part.renames
        parsed := parsed
        leading }
    parts := parts.push output
  let paths := graph.parts.toArray.flatMap fun part => part.file.nodes.map fun _ => part.file.name
  let restore (module : String) (p : ESTree.Program) : ESTree.Program :=
    match graph.parts.find? (·.modules.any (·.name == module)) with
    | some part =>
      restoreProgram part.renames.restore
        (fun name => name != part.file.name && part.modules.any (·.name == name)) module p
    | none => p
  return ⟨{
    profile
    program := graph.program
    literalWriter := literalSplit? state.parts
    parts := parts.toList
    nodes := { nodes := graph.nodes, paths }
    restore
    pinned := graph.parts.map (·.file.name)
    standIns := graph.parts.filterMap fun part => if part.standIn then some part.original else none }, rfl⟩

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

/-- Strict success requires its certificate. Preview has no way to request one. -/
private structure Completion (sink : ReportSink) (physical : Bool) where
  program : CoreJS.Program
  startup : sink.placementOnly = false → { json : Json // StartupEntry sink physical program json }

/-- Both request logs and authored placements stage the very state whose
installed layout passed the publication gate. -/
private def publishGraph (sink : ReportSink) (checked : ReportedGraph sink)
    (out work : System.FilePath) (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (parsed : Option NativeJs.ResolvedProgram := none)
    (selection : Readback → Except String CoreJS.Program → Prop := fun _ _ => True)
    (selected : ∀ tree actual, actual = .ok checked.val.checked.program → GraphReport sink checked.val →
      Except String (PLift (selection tree actual ∧ checked.val.Readback sink.placementOnly actual)) := by
        exact fun _ _ read report => do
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
  let output ← graphOutput state sink.deployment.profile parsed comments
  let layout := output.val
  let stage (post : Except String CoreJS.Program → Prop)
      (verify : ∀ {actual}, state.Readback sink.placementOnly actual → post actual) :
      IO (PLift (∃ files, let actual := layout.decode absentKeys emptyMap files
        state.Readback sink.placementOnly actual ∧ post actual)) := do
    let ⟨both⟩ ← publish layout out work maxImportDepth absentKeys emptyMap sink.frameMap
      (fun tree actual => (state.Readback sink.placementOnly actual ∧ post actual) ∧ selection tree actual)
      fun tree actual read => do
        let same := read.trans (congrArg Except.ok output.property)
        let ⟨agreed, verified⟩ ← selected tree actual same report
        return ⟨⟨verified, verify verified⟩, agreed⟩
    return ⟨by
      obtain ⟨tree, _, evidence, _⟩ := both
      exact ⟨layout.restoredFiles tree, evidence⟩⟩
  match selectedDeployment : sink.deployment.startup? with
  | some d =>
    have deploymentIsWindow : sink.deployment = .window d :=
      Deployment.startup_eq_window selectedDeployment
    have source : Option (DeploymentSource state.promises state.installed state.layout.installed state.startupDisplay
        ((CoreJS.HostPromise.premisesFor state.promises).startupWorld d.world)) := by
      simpa [Deployment.world, deploymentIsWindow] using checked.source
    let startup ← state.boundedDeploymentStartup d sink.budgetMs source
    let ⟨published⟩ ← stage startup.Verified fun read => startup.readback read.decoded
    return ⟨layout.program, fun strict =>
      ⟨startup.report (layout.decode absentKeys emptyMap) (by
        obtain ⟨files, _, verified⟩ := published
        exact ⟨files, verified⟩),
        .replay checked selectedDeployment startup output absentKeys emptyMap (by
          obtain ⟨files, read, verified⟩ := published
          exact ⟨files, (strict ▸ read).publishStartup (family strict), verified⟩)⟩⟩
  | none =>
    let post := fun actual => sink.placementOnly = false → ∀ config, sink.callback = some config →
      config.propagate = false → ∃ v : RegistrationConfig.Checked state config, v.Output actual ∧ delivery v actual
    let ⟨published⟩ ← stage post fun verified => by
      intro certified config selectedConfig _
      obtain ⟨v, _⟩ := report.registered config selectedConfig
      exact ⟨v, v.readback (certified ▸ verified), delivered v (certified ▸ verified)⟩
    return ⟨layout.program, fun strict =>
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
      return ← publishGraph guarantees graph out work maxImportDepth absentKeys emptyMap
        (delivery := RegistrationConfig.Checked.Replayed promises name files requests existing refused ids)
        (delivered := fun {_} v {_} read => RegistrationConfig.Checked.replayed ran pinned v read)
    else throw (IO.userError "accepted callback IDs require --keep-going")
  publishGraph guarantees graph out work maxImportDepth absentKeys emptyMap
    (delivery := RegistrationConfig.Checked.PublishedLog promises name files requests existing keepGoing)
    (delivered := fun {_} v {_} read => RegistrationConfig.Checked.published strict v read)

/-- A refusal: the operation's number (from 1), its request, why it was
refused and, for a batch, the implicated moves. -/
private def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

/-- A refused selector-derived rename, with its category (`RenameRefusal.Category`). -/
private def renameRefusal (number : Nat) (rename : Resolved.Rename) (why : RenameRefusal) : Json :=
  Json.mkObj [("operation", Lean.toJson number), ("request", rename.toJson), ("reason", .str why.reason),
    ("category", .str why.category.toString)]

/-- Validated authored-spec options. -/
private structure ResolvedArgs where
  config : String
  modulesRoot : String
  modulesManifest : Option System.FilePath := none
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the entry. -/
  chunks : Array String := #[]
  /-- Owners to leave unmoved. -/
  excluded : Array ChunkOwner := #[]
  /-- Whether to check each owner's move on its own instead of all as one batch. -/
  sequential : Bool := false

/-- Raw command-line options before the input mode has been validated. -/
private structure RawResolvedArgs where
  specConfig : Option String := none
  modulesRoot : Option String := none
  modulesManifest : Option System.FilePath := none
  chunks : Array String := #[]
  excluded : Array ChunkOwner := #[]
  sequential : Bool := false

private def ResolvedArgs.validate (raw : RawResolvedArgs) : Except String ResolvedArgs := do
  let some config := raw.specConfig | throw "expected --spec-config"
  let some modulesRoot := raw.modulesRoot | throw "--spec-config requires --modules-root"
  pure {
    config
    modulesRoot
    modulesManifest := raw.modulesManifest
    chunks := raw.chunks
    excluded := raw.excluded
    sequential := raw.sequential
  }

/-- Apply selector placements derived from the exact `GraphInput` the caller supplies. -/
private def applyResolved (promises : List CoreJS.HostPromise) (name : String)
    (root out work : System.FilePath) (files : GraphInput) (routes : List (NamedSlices.Routed files)) (intervals : Bool)
    (chunkModules : List Resolved.ChunkModule) (excluded : List ChunkOwner)
    (sequentialMode keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (originalParse : Option NativeJs.ResolvedProgram)
    (report : IO.Ref Receipt.History) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) : IO (Completion guarantees true) := do
  let authored := routes.map (·.checked)
  let chunks := authored.map (·.chunk)
  if intervals then
    if sequentialMode || keepGoing || !excluded.isEmpty then
      throw (IO.userError "split_intervals requires one complete batch without exclusions")
    if chunks.any fun c => !c.placement.imports.isEmpty || c.placement.chunkImports.isSome then
      throw (IO.userError "split_intervals requires inferred imports throughout the batch")
  let steps ← IO.ofExcept (Resolved.steps files chunks chunkModules excluded)
  let index := Receipt.index steps
  let resolved := steps.flatMap (·.moves)
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (resolved.map (·.operation.target)).filterM fun (target : String) => (root / target).pathExists
  let initResult ← IO.ofExcept (show Except String { s // GraphState.init promises name files = .ok s } from
    match GraphState.init promises name files with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  let init := initResult.val
  -- Every rename names a chunk's binding, so scan each chunk once.
  let chunkFacts : Std.HashMap String RenameFacts := Std.HashMap.ofList <| files.files.toList.filterMap
    fun (file, _, _) => if chunks.any (·.file == file.name) then some (file.name, RenameFacts.ofNodes file.nodes)
      else none
  let facts (file : GraphModule) : RenameFacts :=
    match chunkFacts[file.name]? with
    | some facts => facts
    | none => RenameFacts.ofNodes file.nodes
  let publish {mode : Bool}
      (run : SelectorReadback.Selection init existing mode)
      (failed : SelectorCoverage.Refusals run)
      (plan : SelectorRealization.Plan run facts renameMembers) (levels : List (Nat × Level)) := do
    if intervals && run.state.startupUnits != init.startupUnits then
      let reason := "split_intervals could not preserve exact startup order"
      let detail := (SelectorReadback.interleavedOwners? init run.moves).map (": interleaved modules: " ++ ·)
      throw (IO.userError (reason ++ detail.getD ""))
    let names := plan.names
    let ⟨covered⟩ ← IO.ofExcept (SelectorCoverage.check authored excluded resolved run failed)
    let ⟨agree⟩ ← IO.ofExcept (SelectorReadback.check chunks run.moves
      (SelectorReadback.operations mode run.steps.toList) names.state)
    let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained authored run.moves = true)) |
      throw (IO.userError "accepted move differs from the authored binding or alias")
    let ⟨permitted⟩ ← show IO (PLift (∀ config, guarantees.callback = some config →
        guarantees.authored = true ∧ guarantees.placementOnly = false ∧ files.standIns = [] ∧
        guarantees.expected = if keepGoing then some (RegistrationConfig.acceptedIds index run plan) else none)) from do
      match selected : guarantees.callback with
      | none => return ⟨by simp [selected]⟩
      | some _ =>
        let .isTrue full := (inferInstance : Decidable (guarantees.authored = true ∧
            guarantees.placementOnly = false ∧ files.standIns = [])) |
          throw (IO.userError "selector registration requires certified, fully lowered modules")
        let .isTrue pinned := (inferInstance : Decidable (guarantees.expected =
            if keepGoing then some (RegistrationConfig.acceptedIds index run plan) else none)) |
          throw (IO.userError "accepted callback IDs differ from the retained selector operations")
        return ⟨fun _ _ => ⟨full.1, full.2.1, full.2.2, pinned⟩⟩
    let ⟨evidence, source⟩ ← names.state.report guarantees levels
    let comments ← IO.ofExcept (SpecComments.ofAuthored (routes.map (·.logical)))
    publishGraph (comments := comments) guarantees ⟨names.state, evidence, source⟩ out work maxImportDepth
      (CoreJS.HostPromise.importMetaAbsentKeys promises) files.emptyMap originalParse
      (fun tree actual => NamedSlices.Delivered routes excluded resolved run failed plan tree actual ∧
        ∀ config, guarantees.callback = some config →
          RegistrationConfig.Selected index keepGoing guarantees.expected plan config actual)
      (fun tree actual read report => do
        let ⟨staged⟩ ← SelectorRealization.stage initResult.property plan covered agree kept tree actual read
        let ⟨delivered⟩ ← NamedSlices.deliver routes staged
        -- Only the full path proved the installation during physical readback.
        let ⟨verified⟩ ← if full : files.standIns = [] then
            pure (PLift.up ((staged.files full).readback report.matched))
          else names.state.checkReadback read report.matched
        return ⟨⟨delivered, by
          intro config selected
          obtain ⟨route, certified, full, pinned⟩ := permitted config selected
          obtain ⟨v, shared⟩ := report.registered config selected
          exact RegistrationConfig.selected staged full pinned (report.matched certified) v (shared route)⟩, verified⟩)
  -- Diagnostics only: explain a refusal's back edges with the resolver's ownership.
  let explain (refused : List (ChunkOwner × String)) (why : Refusal) :=
    ({ excluded, refused } : Resolved.Progress).explainRefusal chunks resolved why
  -- A refusal names the authored import lists of the refused step: all moves of a batch.
  let explainLog {σ : Type} (result : Except LogRefusal σ) : Except String (Except LogRefusal σ) :=
    match result with
    | .ok state => pure (.ok state)
    | .error r => do
      let refused := if sequentialMode then (steps[r.operation - 1]?.map (·.moves)).getD [] else resolved
      let why ← explain [] r.refusal
      let why := ({ moves := refused, imports := [] } : Resolved.Step).hint why
      if intervals then
        if let some detail := SelectorReadback.interleavedOwners? init refused then
          return .error { r with refusal := { why with reason := why.reason ++ ": interleaved modules: " ++ detail } }
      return .error { r with refusal := why }
  unless keepGoing do
    let result ← IO.ofExcept (explainLog (SelectorReadback.execute init existing sequentialMode steps))
    if let .error _ := result then
      report.set { index, moves := resolved
                   batchAttempt := if sequentialMode then none else Receipt.attempt index steps }
    let (run, found) ← ofLog refusal result
    let checks := Receipt.checks index sequentialMode run.steps.toList
    let history : Receipt.History := { index, checks, moves := Receipt.finalMoves run.steps.toList }
    report.set history
    -- Renames are numbered after all owners and import-only requests.
    let plan ← ofLog refusal ((SelectorRealization.planEdits run facts renameMembers false).mapError
      fun (i, why) => { operation := index.size + i, refusal := Refusal.ofReason why.reason })
    let names := plan.names
    -- An atomic refusal discards the entire rename batch, including any valid prefix.
    let renameChecks := (names.kept.toList.zipIdx (index.size + 1)).map fun (r, n) =>
      ({ ids := [n], request := .rename r.operation } : Receipt.Check)
    report.set { history with checks := checks ++ renameChecks, renames := names.kept.toList }
    return ← publish run (SelectorCoverage.noneRefused run) plan (numberLevels (checks.map (·.ids.head!)) found)
  -- The state also holds each refused owner and its refusal, for later explanations.
  let Progress := Σ run : SelectorReadback.Selection init existing true,
    SelectorCoverage.Refusals run × Receipt.History × Array (ChunkOwner × String)
  let step (step : Resolved.Step) : StateT Progress (Except String) (Option Refusal) := do
    let ⟨run, failed, report, owners⟩ ← get
    let ids := index.ids step
    let number := ids.head!
    match outcome : run.push step with
    | .ok next =>
      set (σ := Progress) ⟨next, failed.advance outcome,
        { report with checks := report.checks ++ [⟨ids, step.operation⟩]
                      levels := report.levels ++ [(number, next.state.layout.strength, step.operation.moveOps)] }, owners⟩
      return none
    | .error raw =>
      let why := step.hint (← explain owners.toList raw)
      let pairs := step.moves.map fun move => ({ chunk := move.chunk, owner := move.owner } : ChunkOwner)
      if pairs.length > 1 then
        set (σ := Progress) ⟨run, failed, { report with cycleSteps := report.cycleSteps ++ [(pairs, why.reason)] }, owners⟩
        return some raw
      -- The owner's import-cycle step was refused first: a note on its final refusal.
      let note := (report.cycleSteps.find? fun (members, _) => pairs.all members.contains).map fun (_, reason) =>
        ("cycleStepRefusal", Json.str reason)
      let refused := Json.mkObj ([("operation", Lean.toJson number), ("request", step.toJson),
        ("check", Receipt.Check.toJson ⟨ids, step.operation⟩)] ++
        why.fields ++ note.toList)
      set (σ := Progress) ⟨run, failed.record outcome, { report with refused := report.refused ++ [refused] },
        owners ++ (pairs.map (·, why.reason)).toArray⟩
      return some raw
  let sequential : IO (Σ mode, Σ run : SelectorReadback.Selection init existing mode,
      SelectorCoverage.Refusals run × Receipt.History) := do
    let start := SelectorReadback.empty init existing
    let ((), ⟨run, failed, checked, _⟩) ← IO.ofExcept ((Resolved.convert files chunks chunkModules excluded step).run
      ⟨start, SelectorCoverage.noneRefused start, {}, #[]⟩)
    pure ⟨true, run, failed, checked⟩
  let ⟨_, run, failed, checked⟩ ← if sequentialMode then sequential else
    match ← IO.ofExcept (explainLog (SelectorReadback.execute init existing false steps)) with
    | .ok (run, found) =>
      let checks := Receipt.checks index false run.steps.toList
      pure ⟨false, run, SelectorCoverage.noneRefused run,
        { checks, levels := numberLevels (checks.map (·.ids.head!)) found }⟩
    | .error refused => do
      let ⟨mode, run, failed, checked⟩ ← sequential
      pure ⟨mode, run, failed, { checked with batchAttempt := Receipt.attempt index steps, batchRefusal := some refused }⟩
  let checked := { checked with index }
  if checked.accepted.isEmpty && !checked.refused.isEmpty then
    report.set checked
    throw (IO.userError "every operation was refused")
  let plan ← ofLog refusal ((SelectorRealization.planEdits run facts renameMembers true).mapError
    fun (i, why) => { operation := index.size + i, refusal := Refusal.ofReason why.reason })
  let mut checked := checked
  for (request, outcome) in plan.rows do
    let number := checked.accepted.length + checked.refused.length + 1
    match outcome with
    | none => checked := { checked with checks := checked.checks ++ [⟨[number], .rename request.operation⟩] }
    | some why => checked := { checked with refused := checked.refused ++ [renameRefusal number request why] }
  report.set { checked with moves := Receipt.finalMoves run.steps.toList, renames := plan.names.kept.toList }
  publish run failed plan checked.levels

/-- Resolve authored selectors against the very same ASTs used by Operations.
The resulting placements stay in memory throughout the matching and move path. -/
private def runAuthored (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule) (options : ResolvedArgs)
    (standIns keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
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
  let sources := (tree.modules.toList.map (·.chunk) ++ tree.config.chunkImports.toList.map (·.1) ++
    tree.config.routingChunks.toList).eraseDups
  let boundSources ← sources.mapM fun chunk => do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    pure file
  unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
  let files ← discover entry deps root standIns boundSources
    (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap guarantees.frameMap.isSome guarantees.deployment.profile
  let files := { files with repeatSelections := !options.sequential && !keepGoing }
  let fromSelector {α : Type} (r : Except SelectorOutput.SelectorRefusal α) : IO α := do
    match r with
    | .ok x => return x
    | .error failure =>
      selectorFailure.set failure.selectorFailure
      throw (IO.userError failure.reason)
  let mut routes : List (NamedSlices.Routed files) := []
  let intervals := sources.any fun chunk => (modes.getD chunk .inlineInEntry).intervalCatchall.isSome
  for chunk in sources do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    let some (source, _, _) := files.files.find? (fun (source, _, _) => source.name == file)
      | throw (IO.userError s!"chunk {chunk}: module {file} is not reached from the entry")
    if files.standIns.contains file then throw (IO.userError s!"chunk {chunk}: module {file} is an opaque stand-in")
    let modules := tree.modules.filterMap fun module =>
      if module.chunk == chunk then some ({
        path := module.path
        canonicalPath := some module.canonicalPath
        spec := module.contents
      } : SelectorCandidates.ModuleSpec)
      else none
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
    let enabled := modules.toList.filterMap fun m =>
      if m.spec.privateHelpers then some (m.canonicalPath.getD m.path) else none
    let route ← if input.mode.intervalCatchall.isSome && !enabled.isEmpty && !guarantees.placementOnly &&
        files.standIns.isEmpty && !options.sequential && !keepGoing && options.excluded.isEmpty &&
        chunkImports.isNone && modules.all (·.spec.imports.isNone) then do
      let origin ← fromSelector (SelectorResolution.certifyWithOriginsDetailed files file input)
      -- Proposal failure leaves the original checked ownership and diagnostics intact.
      match NamedSlices.propose origin enabled with
      | .ok slices =>
        if slices.any (fun s => enabled.contains s.logicalOwner && s.logicalOwner != s.physicalOwner) then
          IO.ofExcept (NamedSlices.projectSlices origin enabled slices)
        else pure (.plain origin.checked)
      | .error _ => pure (.plain origin.checked)
    else do
      let (modules, resolved, matched) ← fromSelector (SelectorResolution.resolveWithHelpers files file input)
      let intervalCatchall := matched.mode.intervalCatchall
      let checked ← IO.ofExcept (SelectorResolution.certify files modules
        { chunk, file, placement := resolved, intervalCatchall } matched)
      pure (.plain checked)
    routes := routes ++ [route]
  applyResolved promises name root out work files routes intervals chunkModules options.excluded.toList options.sequential keepGoing
    maxImportDepth renameMembers parsed.resolvedWithSpans report refusal guarantees

private partial def resolvedArgs (acc : RawResolvedArgs) : List String → Except String (RawResolvedArgs × List String)
  | "--sequential" :: rest => resolvedArgs { acc with sequential := true } rest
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
  | "--exclude" :: pair :: rest =>
    match pair.splitOn "::" with
    | [chunk, owner] => resolvedArgs { acc with excluded := acc.excluded.push { chunk, owner } } rest
    | _ => throw s!"expected --exclude CHUNK::OWNER, got {pair}"
  | rest => pure (acc, rest)

private def usage : String :=
  "usage: operations [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "operations [FLAGS] AST.json OPERATION.json, or operations [FLAGS] [--renames=on|off] " ++
    "--spec-config CONFIG.yaml --modules-root DIR [--modules-manifest FILE.json] " ++
    "(--chunk ID=MODULE)+ (--exclude ID::OWNER)* [--sequential] ENTRY.js OUT; " ++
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
    let fields := fields ++ refusalField "refusal" (← refusal.get) ++ refusalField "batchRefusal" checked.batchRefusal
    let selectorFailureFields := match ← selectorFailure.get with
      | none => []
      | some diagnostics => [("selectorFailure", diagnostics)]
    let fields := fields ++ selectorFailureFields
    let fields := fields ++ checked.fields keepGoing
    let fields := if args.head? == some "--spec-config" then
        fields ++ [("renameMembers", .bool (flagged.renames.getD keepGoing))] else fields
    -- Each check relates its layout to the original, so the published output has the last one's strength.
    let fields := match ← reported.get with
      | none => fields
      | some { strength, proved, reference, allOutcomesFailure } =>
        fields ++ [("guarantee", .str strength.label), ("guarantees", .arr (proved.map Proved.toJson).toArray),
          ("reference", reference)] ++ allOutcomesFailure.toList.map fun failure =>
          ("allOutcomesFailure", failure.toJson flagged.reportExchanges)
    return fields
  let finish {physical} (done : Completion guarantees physical) (extra : List (String × Json)) : IO UInt32 := do
    let refusedAny := !(← kept.get).refused.isEmpty
    let fields := extra ++ [("modules", Lean.toJson (done.program.modules.map (·.name)))]
    let evidence := if strict : guarantees.placementOnly = false then
        [("certificateStartup", (done.startup strict).val)]
      else []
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
      let (rawOptions, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let options ← IO.ofExcept (ResolvedArgs.validate rawOptions)
      if deployment.startup?.isSome && (standIns || keepGoing) then
        throw (IO.userError "deployment startup requires --lower-all and an atomic authored placement")
      let mut bound : Std.HashMap String String := {}
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let chunkModules : List Resolved.ChunkModule := bound.toList.map fun (chunk, module) => { chunk, module }
      -- A chunk binding names its module for authored `chunk:` import entries.
      let outDir ← IO.ofExcept (outputDirectory out)
      let renameMembers := flagged.renames.getD keepGoing
      let done ← IO.FS.withTempDir fun work => do
        let tree ← AuthoredSpec.loadTree options.config options.modulesRoot options.modulesManifest
        runAuthored promises emptyMap entry outDir work tree chunkModules options standIns keepGoing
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
        return ⟨graph.val.checked.program, fun strict =>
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

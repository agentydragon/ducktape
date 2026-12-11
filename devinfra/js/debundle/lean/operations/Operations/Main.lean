import Operations.CallableReadback
import Operations.PhysicalContext
import Operations.ScheduleReport
import Operations.Deployment
import Operations.Discover
import Operations.Graph
import Operations.GraphTrace
import Operations.FrameMap
import Operations.Move
import Operations.Reference
import Operations.Resolved
import Operations.SelectorCandidates
import Operations.SelectorOutput
import Operations.SelectorSpecTree
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.ESTreeEmit
import EsmSplit.ESTreeUnits
import EsmSplit.ModuleFiles

open Lean (Json)
open EsmSplit.ModuleFiles
open CoreJS.LinkedBehavior (Strength)

namespace EsmSplit.Approaches.Operations

private def moveOperation (json : Json) : Except String MoveOperation := do
  let source ← json.getObjValAs? String "source"
  let target ← json.getObjValAs? String "target"
  let units ← json.getObjValAs? (List Nat) "units"
  -- A listed order is the target's declared import list; an omitted one is checked as empty.
  let importOrder ←
    match json.getObjVal? "importOrder" with
    | .ok value => .declared <$> (value.getArr? >>= (·.toList.mapM (·.getStr?)))
    | .error _ => pure (.exact [])
  return { source, target, units, importOrder }

/-- A request's `imports`: declared import lists of modules that exist before it. -/
private def declaredImports (json : Json) : Except String (List (String × List String)) :=
  match json.getObjVal? "imports" with
  | .error _ => pure []
  | .ok declared => do
    (← declared.getObj?).toList.mapM fun (module, order) => do
      return (module, ← (← order.getArr?).toList.mapM (·.getStr?))

private def operation (json : Json) : Except String Operation := do
  let op ← match json.getObjVal? "op" with
    | .ok (.str value) => pure (some value)
    | .ok _ => throw "operation `op` must be a string when present"
    | .error _ => pure none
  match op with
  | some "rename" =>
    return .rename {
      module := ← json.getObjValAs? String "module"
      binding := ← json.getObjValAs? String "binding"
      to := ← json.getObjValAs? String "to" }
  | some "phases" =>
    let source ← json.getObjValAs? String "source"
    let phases ← json.getObjValAs? (Array Json) "phases"
    if phases.isEmpty then throw "expected at least one startup phase"
    let phases ← phases.toList.mapM fun phase => do
      return (⟨← phase.getObjValAs? String "target", ← phase.getObjValAs? (List Nat) "units"⟩ : StartupPhase)
    return .phases source phases
  | some "batch" =>
    let moves ← json.getObjValAs? (Array Json) "moves"
    if moves.isEmpty then throw "a batch needs at least one move"
    let imports ← declaredImports json
    let moves ← moves.toList.zipIdx.mapM fun (move, k) => do
      if let .ok op := move.getObjVal? "op" then
        unless op == .str "move" do throw s!"move {k + 1}: a batch holds only moves"
      (moveOperation move).mapError fun why => s!"move {k + 1}: {why}"
    return .batch moves imports
  | some "move" | none =>
    -- A move that redeclares existing modules' imports is a batch of one, on the graph route.
    match ← declaredImports json with
    | [] => return .move (← moveOperation json)
    | imports => return .batch [← moveOperation json] imports
  | some other => throw s!"unknown operation `{other}`"

private def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

private def operations (json : Json) : Except String (List Operation) := do
  let .arr rows := json | throw "expected a JSON array of operations"
  if rows.isEmpty then throw "expected at least one operation"
  rows.toList.zipIdx.mapM fun (item, i) =>
    (operation item).mapError fun why => s!"operation {i + 1}: {why}"

/-- The import-free constructor has no template registry and checks every
move. A source with tagged template sites, or a log with a batch, takes the
one-file graph route. `nodes` are the units of the input at path `name`; units with
nonrelocatable `import()` or `import.meta` uses stay in it. -/
private def standalone? (name : String) (nodes : Array ESTree.TopLevel) (requests : List Operation)
    (absentKeys : List String) (emptyMap : Bool) :
    Except String (Option (CoreJS.LinkedInput.DecodedSource × LocationUses)) := do
  let some module := requests.head?.bind (·.modules.head?) | throw "expected at least one operation"
  let uses ← LocationUses.scan [(name, nodes)]
  if uses.dependent && module != name then
    throw s!"the operation module `{module}` must name the input `{name}`, which uses import() or import.meta"
  let source ← CoreJS.LinkedInput.decodeOperationsSourceNodes nodes module absentKeys emptyMap
  return if source.hasTemplates || requests.any (· matches .batch .. | .phases ..) then none else some (source, uses)

/-- Record a refused operation in `refusal` before failing. -/
private def ofLog (refusal : IO.Ref (Option LogRefusal)) : Except LogRefusal α → IO α
  | .ok value => pure value
  | .error refused => do
    refusal.set (some refused)
    throw (IO.userError (toString refused))

/-- Apply operations in order. Without `keepGoing` the first refusal refuses
the log (`applyAll`) and is recorded in `refusal`; with it, refused operations
are skipped and returned (`applyKeepGoing`). -/
private def applyOperations {σ α : Type} (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) : IO (σ × List LogRefusal) :=
  if keepGoing then pure (applyKeepGoing step init operations)
  else return (← ofLog refusal (applyAll step init operations), [])

/-- The moves an operation makes. -/
private def Operation.moveOps : Operation → List MoveOperation
  | .phases source stages => stages.map (StartupPhase.move source)
  | .move m => [m]
  | .batch moves _ => moves
  | .rename _ => []

/-- What the check of an accepted move or batch established against the
original, and its moves. -/
private abbrev Level :=
  Strength × List MoveOperation

/-- `step`, also recording each accepted operation's `Level` (`none` for a
rename, which changes no layout). -/
private def leveled {σ : Type} (strength : σ → Strength) (step : σ → Operation → Except Refusal σ) :
    σ × Array (Option Level) → Operation → Except Refusal (σ × Array (Option Level)) :=
  fun (state, levels) operation => do
    let next ← step state operation
    return (next, levels.push (if operation matches .rename .. then none else some (strength next, operation.moveOps)))

/-- Numbers (from 1) of the operations among `count` that were not refused. -/
private def acceptedNumbers (count : Nat) (refused : List LogRefusal) : List Nat :=
  (List.range count).filterMap fun i => if refused.any (·.operation == i + 1) then none else some (i + 1)

/-- Pair the levels of the accepted operations with their numbers. -/
private def numberLevels (accepted : List Nat) (levels : Array (Option Level)) : List (Nat × Level) :=
  (accepted.zip levels.toList).filterMap fun (n, level) => level.map (n, ·)

/-- Execute either operation-log backend with the same numbering and keep-going rules. -/
private def checkLog {σ : Type} (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (strength : σ → Strength) (step : σ → Operation → Except Refusal σ)
    (init : σ) (requests : List Operation) : IO (σ × List (Nat × Level) × List LogRefusal) := do
  let ((state, levels), refused) ← applyOperations keepGoing refusal (leveled strength step) (init, #[]) requests
  return (state, numberLevels (acceptedNumbers requests.length refused) levels, refused)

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
private def guaranteeReport {ps original} (run : ReferenceRun ps original) (strength : Strength) (locate : Nat → Option (String × Nat)) (ids : MoveOperation → List Nat)
    (levels : List (Nat × Level)) (world : String) : Report :=
  { strength, proved := levels.map fun (operation, strength, moves) =>
      { operation, strength, coverage := run.coverage (moves.flatMap ids) }
    reference := run.toJson locate world }

/-- Linked unit ids: a move's units are ordinals of the original file of its source module. -/
private def GraphState.unitIds (state : GraphState) (move : MoveOperation) : List Nat :=
  match state.parts.toList.find? (·.modules.any (·.name == move.source)) with
  | some part => move.units.map fun unit =>
      (GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit)).toNat
  | none => []

private def GraphState.locate (state : GraphState) (id : Nat) : Option (String × Nat) :=
  (state.locateUnit (GraphUnitId.ofNat id)).map fun (source, ordinal) => (source, ordinal.toNat)

/-- Where the guarantee report goes, and the reference run's wall-clock budget. -/
private structure ReportSink where
  budgetMs : Nat
  requireCallableSource : Bool
  linkedPhysicalContext : Bool
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none
  startupPlans : IO.Ref (List Json)
  placementOnly : Bool
  reportExchanges : Bool
  orderedReadback : IO.Ref Bool
  physicalSyntax : IO.Ref (Option (Except String StockReadback.Receipt))
  startup : IO.Ref (Option Json)
  referenceDeployment : Option WindowDeployment

/-- A normal source execution transfers to the final program in the very same
world and at the same fuel, including its complete final state. -/
private theorem certifiedStartup {ps before after} (runs : Strength.Holds .runs (CoreJS.HostPromise.Worlds ps) before after)
    (completed : StartupCompletes ps before) : StartupCompletes ps after := by
  obtain ⟨w, n, s, hw, normal⟩ := completed
  exact ⟨w, n, s, hw, (runs w hw [] n).symm.trans normal⟩

private def normalEvidence {ps after} (_ : StartupCompletes ps after) (world : String) : Json :=
  Json.mkObj [("world", .str world), ("end", .str "normal"), ("candidateCertifiedNormal", .bool true)]

private def ReportSink.check {ps before after} (sink : ReportSink) (strength : Strength)
    (holds : strength.Holds (CoreJS.HostPromise.Worlds ps) before after)
    (link : Except String (CoreJS.LinkedBehavior.CheckedLink before CoreJS.World.probe []))
    (locate : Nat → Option (String × Nat)) (ids : MoveOperation → List Nat) (levels : List (Nat × Level))
    (allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none) : IO Unit := do
  if sink.linkedPhysicalContext then return
  let original ← IO.ofExcept link
  let base := (sink.referenceDeployment.map WindowDeployment.world).getD referenceWorld
  let world := if sink.referenceDeployment.isSome then "deployment" else "reference"
  let run ← ReferenceRun.bounded original sink.budgetMs ps base
  let report := guaranteeReport run strength locate ids levels world
  sink.report.set (some { report with
    allOutcomesFailure := if sink.placementOnly && !sink.reportExchanges then none else allOutcomesFailure.map Thunk.get })
  if sink.placementOnly then return
  let .isTrue exactProof := (inferInstance : Decidable (strength = .runs)) |
    throw (IO.userError s!"startup requires all-outcomes equivalence; the final layout proves {strength.label}")
  let ⟨completed⟩ ← IO.ofExcept run.certificate
  sink.startup.set (some (normalEvidence (certifiedStartup (exactProof ▸ holds) completed) world))

/-- Record the guarantee report for `levels` checked against `state`'s original graph. -/
private def GraphState.report (state : GraphState) (sink : ReportSink) (levels : List (Nat × Level)) :
    IO Unit := do
  sink.check state.layout.strength state.layout.holds (state.originalLink.map (·.link)) state.locate
    state.unitIds levels state.layout.allOutcomesFailure

/-- One operation on an import-free input. `existing` is as for `GraphState.apply`.
Renames change only the display table of the input's bindings, which is kept
beside the proven program. A batch takes the graph route (`standalone?`). -/
private def checkedStep (uses : LocationUses) (facts : RenameFacts) (existing : List String)
    (state : ProvenCoreJS × Renames) (operation : Operation) : Except Refusal (ProvenCoreJS × Renames) :=
  match operation with
  | .move request => do
    (uses.checkTarget existing request.target).mapError Refusal.ofReason
    let next ← (applyCheckedNaming state.1 request).mapError fun why =>
      { reason := why.reason, scheduleFailure := why.scheduleFailure }
    return (next, state.2)
  | .rename op => do
    let some current := state.1.program.find op.module |
      throw (Refusal.ofReason s!"the rename module `{op.module}` does not name a current module")
    let identity ←
      (op.check facts state.2 (fun unit => current.body.any (·.1 == unit))
        (opaqueMeans state.1.program.modules)).mapError (Refusal.ofReason ∘ RenameRefusal.reason)
    return (state.1, state.2.set identity op.to)
  | .batch .. | .phases .. => throw (Refusal.ofReason "multi-module operations take the graph route")

private def checked (promises : List CoreJS.HostPromise) (emptyMap : Bool)
    (source : CoreJS.LinkedInput.DecodedSource × LocationUses)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) :
    IO ((ProvenCoreJS × Renames) × List LogRefusal) := do
  let (source, uses) := source
  let ((state, renames), levels, refused) ← checkLog keepGoing refusal (·.1.strength)
    (checkedStep uses (RenameFacts.ofNodes source.nodes) existing)
    (← IO.ofExcept (initialDecoded promises source emptyMap), []) requests
  -- One module: a move's units are the linked unit ids.
  if refused.isEmpty then
    guarantees.check state.strength state.holds (CoreJS.LinkedBehavior.checkLink state.baseline)
      (fun id => some (state.baseline.entry, id)) (·.units)
      levels (allOutcomesFailure := state.allOutcomesFailure)
  return ((state, renames), refused)

private def checkedGraphLog (promises : List CoreJS.HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) : IO (CheckedGraph × List LogRefusal) := do
  let (state, levels, refused) ← checkLog keepGoing refusal (·.layout.strength) (·.apply · existing)
    (← IO.ofExcept (GraphState.init promises entry input)) requests
  if refused.isEmpty then state.report guarantees levels
  return (state.checked, refused)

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
  program : CoreJS.Program
  ordered : Option (OrderedOutput program)
  parts : List OutputPart
  nodes : CoreJS.LinkedInput.OriginalUnits
  /-- Restore the original binding identities in a reread module. -/
  restore : String → ESTree.Program → ESTree.Program
  /-- Original paths, where location-dependent units can stay. -/
  pinned : List String
  standIns : List CoreJS.Module := []

/-- The verdict marker requires evidence at the actual decode result. -/
private def orderedReadbackVerified {actual : Except String CoreJS.Program} {baseline templates}
    (_ : ∃ source candidate, CoreJS.LinkedInput.installTemplates baseline templates = .ok source ∧
      (actual >>= (CoreJS.LinkedInput.installTemplates · templates)) = .ok candidate ∧ OrderedLinks source candidate) : Bool := true

/-- Check before restoring emitted identifiers. The parser supplies the ranges;
the staged files supply the bytes, including for verbatim stand-ins. -/
private def checkCallableSource (layout : OutputLayout) (readback : Readback) : IO (Except String Unit) := do
  let mut physical : ESTree.Files := {}
  for (name, file) in readback.files do
    let text ← IO.FS.readFile (readback.directory / name)
    physical := physical.insert name { file with sourceText := some text }
  return do
    let mut sources : Std.TreeMap String String := {}
    let mut verbatim := []
    for part in layout.parts do
      let [name] := part.programs.keys.filter layout.pinned.contains |
        throw "expected one original module per output part"
      sources := sources.insert name part.source
      if part.verbatim then verbatim := name :: verbatim
    let input : CallableReadback.Input := ⟨sources, layout.nodes.paths, layout.nodes.nodes⟩
    let placement := layout.program.modules.map fun m => (m.name, m.body.map Prod.fst)
    let ⟨_evidence⟩ ← CallableReadback.check input physical placement verbatim
    pure ()

private structure PhysicalSources where
  original : PhysicalContext.Sources
  emitted : PhysicalContext.Sources
  display : PhysicalPresentation.Display

private def physicalSources (layout : OutputLayout) (readback : Readback) : IO (Except String PhysicalSources) := do
  unless layout.standIns.isEmpty do return .error "physical syntax readback requires complete original modules"
  let mut emitted := {}
  for name in readback.files.keys do emitted := emitted.insert name (← IO.FS.readFile (readback.directory / name))
  return do
    let mut original := {}
    let mut display := []
    for part in layout.parts do
      let [name] := part.programs.keys.filter layout.pinned.contains | throw "ambiguous original module path"
      original := original.insert name part.source
      display := (name, part.renames) :: display
    return ⟨original, emitted, display⟩

private def publish (layout : OutputLayout) (out work : System.FilePath)
    (maxImportDepth : Option Nat) (absentKeys : List String)
    (emptyMap : Bool) (guarantees : ReportSink)
    (checkReadback : (actual : Except String CoreJS.Program) → actual = .ok layout.program →
      Except String Unit := fun _ _ => .ok ()) :
    IO CoreJS.Program := do
  let program := layout.program
  let parts := layout.parts
  let nodes := layout.nodes
  let restore := layout.restore
  let pinned := layout.pinned
  let standIns := layout.standIns
  IO.ofExcept (checkImportDepth program maxImportDepth)
  let nativePrinter ← match ← IO.getEnv "DEBUNDLE_LEAN_OUTPUT_PRINTER" with
    | none => useNativeFrontend
    | some "node" => pure false
    | some "native" => pure true
    | some value => throw (IO.userError s!"unknown DEBUNDLE_LEAN_OUTPUT_PRINTER '{value}' (expected node or native)")
  let result ← certifyOutput parts out work (nativePrinter := nativePrinter)
    (collectConstructorOffsets := guarantees.frameMap.isSome)
    fun readback => do
      let files := readback.files.foldl (init := {}) fun (files : ESTree.Files) name p =>
        files.insert name (restore name p)
      let verified := do
        CoreJS.ConstructedOutput.checkNoWrittenImports readback.writtenImports
        CoreJS.ConstructedOutput.checkConstructedOutput files program .openWorldReferences
          (sourceNodes := some nodes) (pinned := pinned) (standIns := standIns) (absentKeys := absentKeys) (emptyMap := emptyMap)
      let .ok ⟨same⟩ := verified | return verified.map fun _ => ()
      let pair ← if !guarantees.placementOnly && layout.ordered.isSome then physicalSources layout readback
        else pure (.error "physical syntax readback requires an ordered actual-link witness")
      let presentation : Except String StockReadback.Receipt := do
        let some ordered := layout.ordered | throw "physical syntax readback requires an ordered actual-link witness"
        let bytes ← pair
        let ⟨certificate⟩ ← StockReadback.check ordered same bytes.original bytes.emitted bytes.display pinned absentKeys emptyMap
        return certificate.receipt
      unless guarantees.placementOnly do guarantees.physicalSyntax.set (some presentation)
      let extra ← if guarantees.linkedPhysicalContext then pure <| do
          let _receipt ← presentation
          let some ordered := layout.ordered | throw "linked physical context requires an ordered actual-link witness"
          let bytes ← pair
          let ⟨_certificate⟩ ← ordered.checkPhysical bytes.original bytes.emitted pinned absentKeys emptyMap
          pure ()
        else if guarantees.requireCallableSource then checkCallableSource layout readback else pure (.ok ())
      let completed : Except String Bool := do
        extra
        checkReadback _ same
        return layout.ordered.any fun output => orderedReadbackVerified (OrderedOutput.readback output same)
      if let .ok ordered := completed then
        guarantees.orderedReadback.set ordered
        if let some sink := guarantees.frameMap then sink.set (some (← FrameMap.build parts nodes pinned program readback files))
      pure (completed.map fun _ => ())
  if let .error refusal := result then throw (IO.userError refusal)

  return program

private def graphOutput (graph : CheckedGraph) (work : System.FilePath)
    (parsed : Option (String × Task (Except String NativeJs.ResolvedProgram)) := none) :
    IO OutputLayout := do
  let mut parts := #[]
  for (part, i) in graph.parts.zipIdx do
    let file := part.file
    let verbatim := match part.modules with
      | [m] => m.imports == part.original.imports
      | _ => false
    let input := work / s!"original-{i}.mjs"
    let programs ← if verbatim then pure ((∅ : ESTree.Files).insert file.name file.ast)
      else do
        IO.FS.writeFile input file.source
        IO.ofExcept (ESTreeEmit.corePrograms ⟨file.name, part.modules⟩ graph.nodes file.source (some file.name)
          part.renames.display)
    let output : OutputPart :=
      { programs := programs
        source := file.source
        sourceNodes := file.nodes
        constructorOffsets := file.constructorOffsets
        input := input
        work := work
        verbatim := verbatim
        writtenImports := file.writtenImports
        standIn := part.standIn
        renames := part.renames
        parsed := parsed }
    parts := parts.push output
  let paths := graph.parts.toArray.flatMap fun part => part.file.nodes.map fun _ => part.file.name
  let restore (module : String) (p : ESTree.Program) : ESTree.Program :=
    match graph.parts.find? (·.modules.any (·.name == module)) with
    | some part =>
      restoreProgram part.renames.restore
        (fun name => name != part.file.name && part.modules.any (·.name == name)) module p
    | none => p
  return {
    program := graph.program
    ordered := graph.ordered
    parts := parts.toList
    nodes := { nodes := graph.nodes, paths }
    restore
    pinned := graph.parts.map (·.file.name)
    standIns := graph.parts.filterMap fun part => if part.standIn then some part.original else none }

private def standaloneOutput (entry : GraphModule) (input work : System.FilePath)
    (state : ProvenCoreJS) (renames : Renames) : IO OutputLayout := do
  let program := state.program
  let name := entry.name
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms program entry.nodes entry.source (some name) renames.display)
  let worker (module : String) := module != name && (program.find module).isSome
  return {
    program
    ordered := state.ordered.map fun witness =>
      ⟨state.baseline, [], state.baseline, state.program, rfl, rfl, witness.down⟩
    parts := [{
      programs
      source := entry.source
      sourceNodes := entry.nodes
      constructorOffsets := entry.constructorOffsets
      input
      work
      renames }]
    nodes := .single name entry.nodes
    restore := restoreProgram renames.restore worker
    pinned := [name] }

/-- `record` receives the refused operations once all are checked, before
anything is published. Without `keepGoing`, `refusal` receives the refusal. -/
private def runSource (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (requests : List Operation) (standIns keepGoing : Bool) (maxImportDepth : Option Nat)
    (refusal : IO.Ref (Option LogRefusal)) (guarantees : ReportSink)
    (record : List LogRefusal → IO Unit) : IO CoreJS.Program := do
  let source ← IO.FS.readFile path
  let input := work / "input.mjs"
  IO.FS.writeFile input source
  let parsed ← loadModule input work true (collectConstructorOffsets := guarantees.frameMap.isSome)
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  let root := path.parent.getD "."
  let existing ← (requests.flatMap (·.targets)).filterM fun (target : String) => (root / target).pathExists
  let absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
  let check : IO (IO OutputLayout × List LogRefusal) := do
    if deps.isEmpty then
      if let some decoded ← IO.ofExcept (standalone? name entry.nodes requests absentKeys emptyMap) then
        let ((state, renames), refused) ← checked promises emptyMap decoded requests existing keepGoing refusal guarantees
        return (standaloneOutput entry input work state renames, refused)
    IO.ofExcept (validateModulePaths [name])
    let files ← discover entry deps root work standIns (requests.flatMap (·.modules))
      absentKeys emptyMap guarantees.frameMap.isSome
    let (graph, refused) ← checkedGraphLog promises name files requests existing keepGoing refusal guarantees
    return (graphOutput graph work, refused)
  let (prepare, refused) ← check
  record refused
  -- The checked subset is diagnostic only. A refusal invalidates the requested
  -- layout, even when every retained operation has its own proof.
  if let some first := refused.head? then
    refusal.set (some first)
    throw (IO.userError (toString first))
  publish (← prepare) out work maxImportDepth absentKeys emptyMap guarantees

/-- Modules a log operation needs from earlier operations. -/
private def Operation.requiredModules (op : Operation) : List String :=
  let imports := op.moveOps.flatMap (·.importOrder.order)
  let declared := match op with
    | .batch _ lists => lists.map (·.1) ++ lists.flatMap (·.2)
    | _ => []
  op.modules ++ imports ++ declared

/-- A refusal and any earlier refused operations whose targets it needs. -/
private def refusalJson (refused : LogRefusal) (request : Json) (blockedBy : List Nat) : Json :=
  let disposition := if blockedBy.isEmpty && refused.refusal.primaryCause != .dependencyRefused then
      "unproved" else "blocked"
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++
    refused.refusal.fields.filter (·.1 != "disposition") ++
    [("disposition", .str disposition)] ++
    (if blockedBy.isEmpty then [] else [("blockedBy", Lean.toJson blockedBy)]))

/-- A refused selector-derived rename, with its category (`RenameRefusal.Category`). -/
private def renameRefusal (number : Nat) (rename : Resolved.Rename) (why : RenameRefusal) : Json :=
  Json.mkObj [("operation", Lean.toJson number), ("request", rename.toJson), ("reason", .str why.reason),
    ("category", .str why.category.toString), ("disposition", .str "unproved")]

/-- Diagnostic results from checking every authored request. -/
private structure KeepGoingReport where
  /-- Numbers (from 1) of the accepted operations. -/
  accepted : List Nat := []
  refused : List Json := []
  /-- Refused import-cycle steps of several owners, `(chunk ID, owner)` pairs with the reason.
  Not operations: their owners are retried one at a time, and each owner's final status is
  its retry's. -/
  cycleSteps : List (List ChunkOwner × String) := []
  /-- What the check of each accepted move or batch established, by operation number. -/
  levels : List (Nat × Level) := []
  firstRefusal : Option LogRefusal := none

/-- Validated authored-spec options. -/
private structure ResolvedArgs where
  config : String
  modulesRoot : String
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the entry. -/
  chunks : Array String := #[]
  /-- Owners to leave unmoved. -/
  excluded : Array ChunkOwner := #[]
  sourceOrder : Array String := #[]
  /-- Whether to check each owner's move on its own instead of all as one batch. -/
  sequential : Bool := false

/-- Raw command-line options before the input mode has been validated. -/
private structure RawResolvedArgs where
  specConfig : Option String := none
  modulesRoot : Option String := none
  chunks : Array String := #[]
  excluded : Array ChunkOwner := #[]
  sourceOrder : Array String := #[]
  sequential : Bool := false

private def ResolvedArgs.validate (raw : RawResolvedArgs) : Except String ResolvedArgs := do
  let some config := raw.specConfig | throw "expected --spec-config"
  let some modulesRoot := raw.modulesRoot | throw "--spec-config requires --modules-root"
  pure {
    config
    modulesRoot
    chunks := raw.chunks
    excluded := raw.excluded
    sourceOrder := raw.sourceOrder
    sequential := raw.sequential
  }

/-- Apply selector placements derived from the exact `GraphInput` the caller supplies. -/
private def applyResolved (promises : List CoreJS.HostPromise) (name : String)
    (root out work : System.FilePath) (files : GraphInput) (chunks : List Resolved.ChunkPlacement)
    (chunkModules : List Resolved.ChunkModule) (excluded : List ChunkOwner)
    (sequentialMode keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (originalParse : Option (String × Task (Except String NativeJs.ResolvedProgram)))
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) : IO CoreJS.Program := do
  -- Ordinary chunks can name an opted-in chunk's new modules in their authored imports.
  let chunks := chunks.filter (·.sourceOrder) ++ chunks.filter (!·.sourceOrder)
  let steps ← IO.ofExcept (Resolved.steps name files chunks chunkModules excluded)
  guarantees.startupPlans.set (steps.filterMap fun step => step.phases.map (·.toJson))
  let resolved := steps.flatMap (·.moves)
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (steps.flatMap (·.operation.targets)).filterM fun (target : String) => (root / target).pathExists
  let init ← IO.ofExcept (GraphState.init promises name files)
  let publish (state : GraphState) := do
    let layout ← graphOutput state.checked work originalParse
    let checked : Option (Σ d : WindowDeployment,
        DeploymentStartup state.promises ((CoreJS.HostPromise.premisesFor state.promises).specialize d.world)
          state.checked.program state.templates) ← (guarantees.referenceDeployment.filter (·.checkStartup)).mapM fun d => do
      let startup ← state.boundedDeploymentStartup d guarantees.budgetMs
      pure ⟨d, startup⟩
    let verify (actual : Except String CoreJS.Program) (read : actual = .ok layout.program) : Except String Unit := do
      if let some ⟨_, startup⟩ := checked then
        let some ⟨same⟩ := CoreJS.SyntaxMatch.programEq layout.program state.checked.program |
          throw "deployment startup witness is for a different output program"
        have _evidence := startup.readback (read.trans (congrArg Except.ok same))
      return ()
    let result ← EsmSplit.Approaches.Operations.publish layout out work maxImportDepth
      (CoreJS.HostPromise.importMetaAbsentKeys promises) files.emptyMap guarantees
      (checkReadback := verify)
    if let some ⟨_, startup⟩ := checked then guarantees.startup.set (some startup.report)
    return result
  -- Every rename names a chunk's binding, so scan each chunk once.
  let chunkFacts : Std.HashMap String RenameFacts := Std.HashMap.ofList <| files.files.toList.filterMap
    fun (file, _, _) => if chunks.any (·.file == file.name) then some (file.name, RenameFacts.ofNodes file.nodes)
      else none
  let facts (file : GraphModule) : RenameFacts :=
    match chunkFacts[file.name]? with
    | some facts => facts
    | none => RenameFacts.ofNodes file.nodes
  let renamesOf (accepted : List Resolved.Move) := if renameMembers then Resolved.renames accepted else []
  let rename (claims : Resolved.RenameClaims) (state : GraphState) (rename : Resolved.Rename) :
      Except RenameRefusal GraphState := do
    Resolved.distinct claims rename
    state.rename facts rename.operation
  let phased := steps.filter (·.phases.isSome)
  let ordinary := steps.filter (·.phases.isNone)
  let attempt (step : Resolved.Step) := (step.operation, step.moves)
  let attempts := if sequentialMode then steps.map attempt else
    phased.map attempt ++ (if ordinary.isEmpty then [] else [(Resolved.Step.batch ordinary, ordinary.flatMap (·.moves))])
  let operations := attempts.map (·.1)
  -- Diagnostics only: explain a refusal's back edges with the resolver's ownership.
  let explain (refused : List (ChunkOwner × String)) (why : Refusal) :=
    ({ excluded, refused } : Resolved.Progress).explainRefusal chunks resolved why
  -- A refusal names the authored import lists of the refused step: all moves of a batch.
  let explainLog {σ : Type} (result : Except LogRefusal σ) : Except String (Except LogRefusal σ) :=
    match result with
    | .ok state => pure (.ok state)
    | .error r => do
      let refused := (attempts[r.operation - 1]?.map (·.2)).getD []
      let why ← explain [] r.refusal
      return .error { r with refusal := ({ moves := refused, imports := [] } : Resolved.Step).hint why }
  unless keepGoing do
    moves.set resolved
    let renames := renamesOf resolved
    renamed.set renames
    let (state, found) ← ofLog refusal
      (← IO.ofExcept (explainLog (applyAll (leveled (·.layout.strength) (·.apply · existing)) (init, #[]) operations)))
    -- Renames are numbered after the moves, one per move even in a batch.
    let claims := Resolved.renameClaims renames
    let state ← ofLog refusal (renames.zipIdx.foldlM (init := state) fun state (next, i) =>
      (rename claims state next).mapError fun (why : RenameRefusal) =>
        { operation := resolved.length + i + 1, refusal := Refusal.ofReason why.reason })
    state.report guarantees (numberLevels (acceptedNumbers operations.length []) found)
    return ← publish state
  -- The state also holds each refused owner and its refusal, for later explanations.
  let step (step : Resolved.Step) (known : Option Refusal) :
      StateT (GraphState × Array Resolved.Move × KeepGoingReport × Array (ChunkOwner × String))
        (Except String) (Option Refusal) := do
    let (state, accepted, report, owners) ← get
    let number := report.accepted.length + report.refused.length + 1
    let result : Except Refusal GraphState := match known with
      | some refusal => .error refusal
      | none => state.apply step.operation existing
    match result with
    | .ok next =>
      set (next, accepted ++ step.moves.toArray,
        { report with accepted := report.accepted ++ [number]
                      levels := report.levels ++ [(number, next.layout.strength, step.operation.moveOps)] }, owners)
      return none
    | .error raw =>
      let why := step.hint (← explain owners.toList raw)
      let pairs := step.moves.map fun move => ({ chunk := move.chunk, owner := move.owner } : ChunkOwner)
      if step.phases.isNone && pairs.length > 1 then
        set (state, accepted, { report with cycleSteps := report.cycleSteps ++ [(pairs, why.reason)] }, owners)
        return some raw
      -- The owner's import-cycle step was refused first: a note on its final refusal.
      let note := (report.cycleSteps.find? fun (members, _) => pairs.all members.contains).map fun (_, reason) =>
        ("cycleStepRefusal", Json.str reason)
      let refused := Json.mkObj ([("operation", Lean.toJson number), ("request", step.toJson)] ++
        why.fields ++ note.toList)
      let firstRefusal := report.firstRefusal.orElse fun _ =>
        some { operation := number, refusal := why }
      set (state, accepted, { report with refused := report.refused ++ [refused], firstRefusal },
        owners ++ (pairs.map (·, why.reason)).toArray)
      return some raw
  let sequential : IO (GraphState × Array Resolved.Move × KeepGoingReport) := do
    let ((), (state, accepted, checked, _)) ←
      IO.ofExcept ((Resolved.convert name files chunks chunkModules excluded step).run (init, #[], {}, #[]))
    pure (state, accepted, checked)
  let (state, accepted, checked) ← if sequentialMode then sequential else
    match ← IO.ofExcept (explainLog (applyAll (·.apply · existing) init operations)) with
    | .ok state =>
      let details := if phased.isEmpty then resolved.map (fun move => [move.operation]) else operations.map (·.moveOps)
      let accepted := (List.range details.length).map (· + 1)
      pure (state, resolved.toArray,
        { accepted, levels := (accepted.zip details).map fun (n, physical) => (n, state.layout.strength, physical) })
    | .error refused => do
      batchRefusal.set (some refused)
      sequential
  let renames := renamesOf accepted.toList
  let claims := Resolved.renameClaims renames
  let mut state := state
  let mut checked := checked
  let mut kept := #[]
  for request in renames do
    let number := checked.accepted.length + checked.refused.length + 1
    match rename claims state request with
    | .ok next =>
      state := next
      kept := kept.push request
      checked := { checked with accepted := checked.accepted ++ [number] }
    | .error why =>
      checked := { checked with
        refused := checked.refused ++ [renameRefusal number request why]
        firstRefusal := checked.firstRefusal.orElse fun _ =>
          some { operation := number, refusal := Refusal.ofReason why.reason } }
  moves.set accepted.toList
  renamed.set kept.toList
  report.set checked
  if let some first := checked.firstRefusal then
    refusal.set (some first)
    throw (IO.userError (toString first))
  state.report guarantees checked.levels
  publish state

/-- Resolve authored selectors against the very same ASTs used by Operations.
The resulting placements stay in memory throughout the matching and move path. -/
private def runAuthored (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule) (options : ResolvedArgs)
    (standIns keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (selectorFailure : IO.Ref (Option Json)) (guarantees : ReportSink) : IO CoreJS.Program := do
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let input := work / "input.mjs"
  let text ← IO.FS.readFile path
  IO.FS.writeFile input text
  let native ← useNativeFrontend
  let acornOriginal := if renameMembers && !native then
      some (text, Task.spawn fun _ => ESTree.OutputCheck.parseOriginal text)
    else none
  let parsed ← loadModule input work true (collectConstructorOffsets := guarantees.frameMap.isSome)
    (identifierSpans := renameMembers)
  let originalParse := match parsed.resolvedWithSpans with
    | some resolved => some (text, Task.pure (.ok resolved))
    | none => acornOriginal
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (validateModulePaths [name])
  let root := path.parent.getD "."
  let sources := (tree.modules.toList.map (·.chunk) ++ tree.config.chunkImports.toList.map (·.1)).eraseDups
  for chunk in options.sourceOrder do
    unless sources.contains chunk do throw (IO.userError s!"--source-order: no authored chunk `{chunk}`")
  let boundSources ← sources.mapM fun chunk => do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    pure file
  unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
  let files ← discover entry deps root work standIns boundSources
    (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap guarantees.frameMap.isSome
  let mut chunks : List Resolved.ChunkPlacement := []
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
    let input := {
      chunk
      program := source.ast
      modules
      sourceSha256 := some digest
      importOrder := priority
      chunkImports
    }
    let resolved ← match SelectorOutput.resolveChunkWithDiagnostics input with
      | .ok resolved => pure resolved
      | .error failure => do
        selectorFailure.set failure.selectorFailure
        throw (IO.userError failure.reason)
    let sourceOrder := options.sourceOrder.contains chunk
    if sourceOrder && (chunkImports.isSome || !resolved.imports.isEmpty) then
      throw (IO.userError s!"--source-order {chunk}: the spec declares exact imports for this chunk")
    chunks := chunks ++ [{ chunk, file, placement := resolved, sourceOrder }]
  applyResolved promises name root out work files chunks chunkModules options.excluded.toList options.sequential keepGoing
    maxImportDepth renameMembers originalParse moves renamed report refusal batchRefusal guarantees

private partial def resolvedArgs (acc : RawResolvedArgs) : List String → Except String (RawResolvedArgs × List String)
  | "--source-order" :: chunk :: rest =>
    if acc.sourceOrder.contains chunk then throw s!"--source-order: repeated chunk `{chunk}`"
    else resolvedArgs { acc with sourceOrder := acc.sourceOrder.push chunk } rest
  | "--sequential" :: rest => resolvedArgs { acc with sequential := true } rest
  | "--spec-config" :: file :: rest => resolvedArgs { acc with specConfig := some file } rest
  | "--modules-root" :: dir :: rest => resolvedArgs { acc with modulesRoot := some dir } rest
  | "--chunk" :: id :: rest => resolvedArgs { acc with chunks := acc.chunks.push id } rest
  | "--exclude" :: pair :: rest =>
    match pair.splitOn "::" with
    | [chunk, owner] => resolvedArgs { acc with excluded := acc.excluded.push { chunk, owner } } rest
    | _ => throw s!"expected --exclude CHUNK::OWNER, got {pair}"
  | rest => pure (acc, rest)

private def usage : String :=
  "usage: operations [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "operations [FLAGS] AST.json OPERATION.json, or operations [FLAGS] [--renames=on|off] " ++
    "--spec-config CONFIG.yaml --modules-root DIR " ++
    "(--chunk ID=MODULE)+ (--exclude ID::OWNER)* (--source-order ID)* [--sequential] ENTRY.js OUT; " ++
    "FLAGS are --linked-physical-context, --placement-only, --require-callable-source, --frame-map, --lower-all, --keep-going, --host-promise ID (repeatable), --browser-empty-import-map, " ++
      "--deployment FILE.json, --max-import-depth N, --reference-budget-ms N and --report-exchanges"

/-- The verdict field listing every host promise in force: the given ones and what they imply. -/
private def hostPromisesJson (a : CoreJS.HostPromises) : Json :=
  .arr (a.entries.map fun (p, impliedBy) =>
    Json.mkObj [("id", .str p.id), ("text", .str p.text),
      ("impliedBy", match impliedBy with | some id => .str id | none => .null)]).toArray

/-- Leading flags. -/
private structure Flags where
  requireCallableSource : Bool := false
  linkedPhysicalContext : Bool := false
  placementOnly : Bool := false
  frameMap : Bool := false
  reportExchanges : Bool := false
  standIns : Bool := true
  keepGoing : Bool := false
  /-- `--renames=on|off`, for authored selector inputs. -/
  renames : Option Bool := none
  host : CoreJS.HostPromises := {}
  deployment : Option System.FilePath := none
  /-- `--browser-empty-import-map`: require a native browser without effective import mappings. -/
  emptyMap : Bool := false
  /-- `--max-import-depth N`: refuse to emit an output deeper than `N` nested modules. -/
  maxImportDepth : Option Nat := none
  /-- `--reference-budget-ms N`: the reference run's wall-clock budget (`ReferenceRun.bounded`). -/
  referenceBudgetMs : Nat := 20000

/-- Leading `--lower-all`, `--keep-going`, `--renames=on|off`, `--host-promise ID` (repeatable),
`--browser-empty-import-map`, `--deployment FILE.json`, `--max-import-depth N`,
`--reference-budget-ms N`, and `--report-exchanges`, in any order. -/
private partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--placement-only" :: rest => flags { acc with placementOnly := true } rest
  | "--linked-physical-context" :: rest => flags { acc with linkedPhysicalContext := true } rest
  | "--require-callable-source" :: rest => flags { acc with requireCallableSource := true } rest
  | "--frame-map" :: rest => flags { acc with frameMap := true } rest
  | "--report-exchanges" :: rest => flags { acc with reportExchanges := true } rest
  | "--lower-all" :: rest => flags { acc with standIns := false } rest
  | "--keep-going" :: rest => flags { acc with keepGoing := true } rest
  | "--browser-empty-import-map" :: rest => flags { acc with emptyMap := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--host-promise" :: id :: rest => do
    flags { acc with host := ← acc.host.add (← CoreJS.HostPromise.ofId id) } rest
  | "--deployment" :: file :: rest => do
    if acc.deployment.isSome then throw "--deployment can be specified only once"
    flags { acc with deployment := some file } rest
  | ["--deployment"] => throw "expected --deployment FILE.json"
  | "--max-import-depth" :: n :: rest => do
    let some limit := n.toNat? | throw s!"expected --max-import-depth N, got {n}"
    flags { acc with maxImportDepth := some limit } rest
  | "--reference-budget-ms" :: n :: rest => do
    let some ms := n.toNat? | throw s!"expected --reference-budget-ms N, got {n}"
    flags { acc with referenceBudgetMs := ms } rest
  | arg :: rest =>
    if arg.startsWith "--renames" then throw s!"expected --renames=on or --renames=off, got {arg}"
    else pure (acc, arg :: rest)
  | [] => pure (acc, [])

/-- Certified mode requires exact equivalence and normal entry execution.
Exit codes: 0 when every operation is accepted and published, 1 when any
input, operation, or output is refused. Refusals never publish a partial tree.

An authored placement with a `startup` deployment section also requires
normal startup and matching observations in that deployment before publication.
Its evidence is reported only after the output passes readback. -/
def main (args : List String) : IO UInt32 := do
  let orderedReadback ← IO.mkRef false
  let physicalSyntax ← IO.mkRef none
  let startup ← IO.mkRef (none : Option Json)
  let startupPlans ← IO.mkRef ([] : List Json)
  let moves ← IO.mkRef ([] : List Resolved.Move)
  let renamed ← IO.mkRef ([] : List Resolved.Rename)
  let kept ← IO.mkRef ({} : KeepGoingReport)
  let refusal ← IO.mkRef (none : Option LogRefusal)
  let batchRefusal ← IO.mkRef (none : Option LogRefusal)
  let selectorFailure ← IO.mkRef (none : Option Json)
  let reported ← IO.mkRef (none : Option Report)
  -- Graph dependencies that no operation names as a source are read as
  -- opaque stand-ins (`CoreJS.StandIn`); `--lower-all` lowers them instead.
  let (flagged, args) ← match flags {} args with
    | .ok parsed => pure parsed
    | .error why =>
      IO.println (verdict "rejected" [("reason", .str why)]).compress
      return 1
  let referenceDeployment ← try
    if flagged.linkedPhysicalContext && (flagged.placementOnly || flagged.deployment.isSome) then
      throw (IO.userError "--linked-physical-context is a replay-free mode; omit --placement-only and --deployment")
    flagged.deployment.mapM fun file => do
      let json ← readJson file
      IO.ofExcept ((WindowDeployment.parse json).mapError fun error => s!"{file}: {error}")
    catch e =>
      IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
      return 1
  let { keepGoing, host, emptyMap, .. } := flagged
  let standIns := flagged.placementOnly && flagged.standIns
  let frameMap ← IO.mkRef (none : Option Json)
  let guarantees : ReportSink :=
    { budgetMs := flagged.referenceBudgetMs, report := reported, requireCallableSource := flagged.requireCallableSource
      linkedPhysicalContext := flagged.linkedPhysicalContext
      frameMap := if flagged.frameMap then some frameMap else none
      placementOnly := flagged.placementOnly, reportExchanges := flagged.reportExchanges,
      orderedReadback, physicalSyntax, startup, startupPlans, referenceDeployment }
  let promises := host.given
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let fields := fields ++ [("mode", .str (if flagged.linkedPhysicalContext then "linked-physical-context" else if flagged.placementOnly then "placement-only" else "certified-startup"))]
    let fields := if host.entries.isEmpty then fields else fields ++ [("hostPromises", hostPromisesJson host)]
    let fields := fields ++ referenceDeployment.toList.map fun d => ("deployment", d.json)
    let fields := if emptyMap then fields ++ [("browserEmptyImportMap", .bool true)] else fields
    let fields := match ← physicalSyntax.get with
      | none => fields
      | some (.ok receipt) => fields ++ [("physicalSyntaxReadback", Json.mkObj [
          ("status", .str "verified"), ("units", Lean.toJson receipt.units), ("emittedModules", Lean.toJson receipt.modules),
          ("authoredNames", Lean.toJson receipt.authoredNames)])]
      | some (.error why) => fields ++ [("physicalSyntaxReadback", Json.mkObj [("status", .str "unavailable"), ("obligation", .str why)])]
    let converted ← moves.get
    let refusalField (name : String) (refused : Option LogRefusal) : List (String × Json) :=
      (refused.map fun r => [(name, Json.mkObj (("operation", Lean.toJson r.operation) :: r.refusal.fields))]).getD []
    let fields := fields ++ refusalField "refusal" (← refusal.get) ++ refusalField "batchRefusal" (← batchRefusal.get)
    let selectorFailureFields := match ← selectorFailure.get with
      | none => []
      | some diagnostics => [("selectorFailure", diagnostics)]
    let plans ← startupPlans.get
    let fields := fields ++ selectorFailureFields ++
      (if plans.isEmpty then [] else [("startupPlans", Lean.toJson plans)])
    let fields := if converted.isEmpty then fields else fields ++ [("moves", .arr (converted.map (·.toJson)).toArray)]
    let renames ← renamed.get
    let fields := if renames.isEmpty then fields else fields ++ [("renames", .arr (renames.map (·.toJson)).toArray)]
    let checked ← kept.get
    let cycleSteps := checked.cycleSteps.map fun (members, reason) => Json.mkObj [
      ("owners", .arr (members.map fun owner => Json.str s!"{owner.chunk}::{owner.owner}").toArray),
      ("reason", .str reason)]
    -- Each check relates its layout to the original, so the published output has the last one's strength.
    let fields := match ← reported.get with
      | none => fields
      | some { strength, proved, reference, allOutcomesFailure } =>
        fields ++ [("guarantee", .str strength.label), ("guarantees", .arr (proved.map Proved.toJson).toArray),
          ("reference", reference)] ++ allOutcomesFailure.toList.map fun failure =>
          ("allOutcomesFailure", failure.toJson flagged.reportExchanges)
    return fields ++ [("accepted", Lean.toJson checked.accepted), ("refused", .arr checked.refused.toArray)] ++
      (if cycleSteps.isEmpty then [] else [("cycleStepRefusals", .arr cycleSteps.toArray)])
  let finish (fields : List (String × Json)) : IO UInt32 := do
    let evidence := (← startup.get).toList.map fun result => ("certificateStartup", result)
    let evidence := if ← orderedReadback.get then evidence ++ [("orderedLinkedReadback", .bool true)] else evidence
    let evidence := evidence ++ (← frameMap.get).toList.map fun result => ("frameMap", result)
    IO.println (verdict "accepted" (← report (fields ++ evidence))).compress
    return 0
  try
    if args.head? == some "--spec-config" then
      let (rawOptions, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let options ← IO.ofExcept (ResolvedArgs.validate rawOptions)
      if referenceDeployment.any (·.checkStartup) && standIns then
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
      let program ← IO.FS.withTempDir fun work => do
        let tree ← AuthoredSpec.loadTree options.config options.modulesRoot
        runAuthored promises emptyMap entry outDir work tree chunkModules options standIns true
          flagged.maxImportDepth renameMembers moves renamed kept refusal batchRefusal selectorFailure guarantees
      return ← finish [("modules", Lean.toJson (program.modules.map (·.name)))]
    if referenceDeployment.any (·.checkStartup) then
      throw (IO.userError "deployment startup replay requires an authored selector spec")
    if flagged.renames.isSome then throw (IO.userError "--renames requires --spec-config")
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError usage)
    let log ← readJson operationPath
    let requests ← IO.ofExcept (operations log)
    let rows := match log with
      | .arr rows => rows
      | _ => #[]
    let record (refused : List LogRefusal) : IO Unit := do
      kept.set {
        accepted := acceptedNumbers requests.length refused
        refused := refused.map fun r =>
          let needed := (requests[r.operation - 1]?.map (·.requiredModules)).getD []
          let blockedBy := refused.filterMap fun earlier =>
            if earlier.operation < r.operation &&
                ((requests[earlier.operation - 1]?.map (·.targets)).getD []).any needed.contains then
              some earlier.operation
            else none
          refusalJson r rows[r.operation - 1]! blockedBy }
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        if flagged.linkedPhysicalContext then throw (IO.userError "--linked-physical-context needs an output directory")
        if flagged.requireCallableSource then throw (IO.userError "--require-callable-source needs an output directory")
        if flagged.frameMap then throw (IO.userError "--frame-map needs an output directory")
        if keepGoing then throw (IO.userError "--keep-going needs an output directory")
        let ast ← readProgram sourcePath
        let nodes ← IO.ofExcept (ESTreeUnits.nodes ast)
        let some module := requests.head?.bind (·.modules.head?) |
          throw (IO.userError "expected at least one operation")
        -- Without a deployment, the first operation's module names the input.
        match ← IO.ofExcept (standalone? module nodes requests (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap) with
        | some decoded => return (← checked promises emptyMap decoded requests [] false refusal guarantees).1.1.program
        | none =>
          let file ← IO.ofExcept (GraphModule.fromAST module ast)
          let input ← IO.ofExcept (({ absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises, emptyMap } : GraphInput).push file)
          let (graph, _) ← checkedGraphLog promises module input requests [] false refusal guarantees
          return graph.program
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        runSource promises emptyMap sourcePath out work requests standIns true flagged.maxImportDepth refusal guarantees
          record
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    finish (single ++ [("modules", Lean.toJson (program.modules.map (·.name)))])
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end EsmSplit.Approaches.Operations

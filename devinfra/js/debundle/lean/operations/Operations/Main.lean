import Operations.Discover
import Operations.Graph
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
import EsmSplit.CoreJS.Fuel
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
  proved : List Proved
  reference : Json

/-- Classify each level's moved units against the reference run; `ids` gives a move's linked unit ids. -/
private def guaranteeReport (run : ReferenceRun) (locate : Nat → Option (String × Nat)) (ids : MoveOperation → List Nat)
    (levels : List (Nat × Level)) : Report :=
  { proved := levels.map fun (operation, strength, moves) =>
      { operation, strength, coverage := run.coverage (moves.flatMap ids) }
    reference := run.toJson locate }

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
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none

/-- Record the guarantee report for `levels` checked against `state`'s original graph. -/
private def GraphState.report (state : GraphState) (sink : ReportSink) (levels : List (Nat × Level)) :
    IO Unit := do
  match state.originalLink with
  | .ok link =>
    sink.report.set (some (guaranteeReport (← ReferenceRun.bounded link.link sink.budgetMs) state.locate
      state.unitIds levels))
  | .error _ => sink.report.set none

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
    IO ((CoreJS.Program × Renames) × List LogRefusal) := do
  let (source, uses) := source
  let (((state, renames), found), refused) ← applyOperations keepGoing refusal
    (leveled (·.1.strength) (checkedStep uses (RenameFacts.ofNodes source.nodes) existing))
    ((← IO.ofExcept (initialDecoded promises source emptyMap), []), #[]) requests
  -- One module: a move's units are the linked unit ids.
  match CoreJS.LinkedBehavior.checkLink state.baseline with
  | .ok link =>
    guarantees.report.set (some (guaranteeReport (← ReferenceRun.bounded link guarantees.budgetMs)
      (fun id => some (state.baseline.entry, id)) (·.units)
      (numberLevels (acceptedNumbers requests.length refused) found)))
  | .error _ => guarantees.report.set none
  return ((state.program, renames), refused)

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

/-- Normal completion of both installed programs at the end of synchronous
module evaluation in one world, before any host job-queue checkpoint. -/
structure SynchronousStartup (world : CoreJS.World) (original candidate : CoreJS.Program)
    (final : CoreJS.State world) : Prop where
  originalEnds : CoreJS.Ends world [] original (.ok () final)
  candidateEnds : CoreJS.Ends world [] candidate (.ok () final)
  candidateNeverUnknown : ∀ fuel why s, CoreJS.runProgram world [] fuel candidate ≠ .unknown why s

/-- Evidence for the exact original and final checked layout, including the
model's installed template provider. `report` describes the synchronous run. -/
structure StartupEvidence (state : GraphState) (world : CoreJS.World) where
  installed : CoreJS.LinkedInput.installTemplates state.checked.program state.templates = .ok state.layout.installed
  normal : ∃ final, SynchronousStartup world state.installed state.layout.installed final
  report : List (String × Json)

structure StartupGate where
  world : CoreJS.World
  certify : (state : GraphState) → IO (StartupEvidence state world)

/-- The decoder must use the original modules' paths and lowering premises.
`pinned` names the original modules that may hold `import()` or `import.meta`. -/
private structure ReadbackConfig where
  nodes : CoreJS.LinkedInput.OriginalUnits
  pinned : List String
  standIns : List CoreJS.Module
  absentKeys : List String
  emptyMap : Bool

private def ReadbackConfig.decode (config : ReadbackConfig) (files : ESTree.Files) (program : CoreJS.Program) :=
  CoreJS.ConstructedOutput.decodeConstructedOutput files program .openWorldReferences
    (some config.nodes) config.pinned config.standIns config.absentKeys config.emptyMap

/-- Carry the normal-completion proof across readback with the equation from
installing the same templates on the independently decoded files. -/
private theorem StartupEvidence.onReadback {state : GraphState} {world : CoreJS.World}
    (evidence : StartupEvidence state world) (config : ReadbackConfig) (files : ESTree.Files)
    (same : config.decode files state.checked.program = .ok state.checked.program) :
    (config.decode files state.checked.program >>= (CoreJS.LinkedInput.installTemplates · state.templates)) =
      .ok state.layout.installed ∧ ∃ final, SynchronousStartup world state.installed state.layout.installed final :=
  ⟨by rw [same]; exact evidence.installed, evidence.normal⟩

/-- `restore` maps the spellings of a reread module back to binding identities
(`restoreProgram`) before its CoreJS is compared with `program`. -/
private def publish {accepted : ESTree.Files → Prop} (parts : List OutputPart) (config : ReadbackConfig) (out work : System.FilePath)
    (program : CoreJS.Program) (restore : String → ESTree.Program → ESTree.Program)
    (maxImportDepth : Option Nat) (frameMap : Option (IO.Ref (Option Json)))
    (accept : (files : ESTree.Files) → config.decode files program = .ok program → accepted files) :
    IO (PLift (∃ files, accepted files)) := do
  IO.ofExcept (checkImportDepth program maxImportDepth)
  let nativePrinter ← match ← IO.getEnv "DEBUNDLE_LEAN_OUTPUT_PRINTER" with
    | none => useNativeFrontend
    | some "node" => pure false
    | some "native" => pure true
    | some value => throw (IO.userError s!"unknown DEBUNDLE_LEAN_OUTPUT_PRINTER '{value}' (expected node or native)")
  let result ← certifyOutput parts out work false false (preferNative := true) (nativePrinter := nativePrinter)
    (collectConstructorOffsets := frameMap.isSome)
    fun readback => do
      let files := readback.files.foldl (init := {}) fun (files : ESTree.Files) name p =>
        files.insert name (restore name p)
      let verified : Except String (PLift (∃ files, accepted files)) := do
        CoreJS.ConstructedOutput.checkNoWrittenImports readback.writtenImports
        let ⟨same⟩ ← CoreJS.ConstructedOutput.checkConstructedOutput files program .openWorldReferences
          (some config.nodes) config.pinned config.standIns config.absentKeys config.emptyMap
        return ⟨⟨files, accept files same⟩⟩
      if verified.isOk then
        if let some sink := frameMap then
          sink.set (some (← FrameMap.build parts config.nodes config.pinned program readback files))
      pure (verified.mapError fun reason => { reason })
  match result with
  | .ok evidence => return evidence
  | .error refusal => throw (IO.userError refusal.reason)

/-- Publish a checked graph to `out`. -/
private def publishGraph (state : GraphState) (out work : System.FilePath) (maxImportDepth : Option Nat)
    (emptyMap : Bool) (frameMap : Option (IO.Ref (Option Json))) (gate : Option StartupGate)
    (parsed : Option (String × Task (Except String NativeJs.ResolvedProgram)) := none) :
    IO (CoreJS.Program × Option Json) := do
  let graph := state.checked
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
  let config : ReadbackConfig := {
    nodes := { nodes := graph.nodes, paths }
    pinned := graph.parts.map (·.file.name)
    standIns := graph.parts.filterMap fun part => if part.standIn then some part.original else none
    absentKeys := CoreJS.HostPromise.importMetaAbsentKeys state.promises
    emptyMap }
  let emit {accepted : ESTree.Files → Prop}
      (accept : (files : ESTree.Files) → config.decode files graph.program = .ok graph.program → accepted files) :=
    publish parts.toList config out work graph.program restore maxImportDepth frameMap accept
  let startup ← match gate with
    | none => do
      let _ ← emit (accepted := fun _ => True) fun _ _ => trivial
      pure none
    | some gate => do
      let evidence ← gate.certify state
      let _ ← emit fun files same => evidence.onReadback config files same
      let report := evidence.report.filter (·.1 != "candidateCertifiedNormal")
      pure (some (Json.mkObj (("candidateCertifiedNormal", .bool true) :: report)))
  return (graph.program, startup)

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
  if deps.isEmpty then
    if let some decoded ← IO.ofExcept (standalone? name entry.nodes requests (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap) then
      let ((program, renames), refused) ← checked promises emptyMap decoded requests existing keepGoing refusal guarantees
      record refused
      let programs ← IO.ofExcept (ESTreeEmit.corePrograms program entry.nodes source (some name) renames.display)
      let worker (module : String) := module != name && (program.find module).isSome
      let _ ← publish (accepted := fun _ => True) [
        { programs := programs
          source := source
          sourceNodes := entry.nodes
          constructorOffsets := parsed.constructorOffsets
          input := input
          work := work
          renames := renames }
      ] { nodes := .single name entry.nodes, pinned := [name], standIns := [],
          absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises, emptyMap } out work program
        (restoreProgram renames.restore worker) maxImportDepth guarantees.frameMap (fun _ _ => trivial)
      return program
  IO.ofExcept (validateModulePaths [name])
  let files ← discover entry deps root work standIns (requests.flatMap (·.modules)) []
    (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap guarantees.frameMap.isSome
  let ((state, found), refused) ← applyOperations keepGoing refusal
    (leveled (·.layout.strength) (·.apply · existing))
    (← IO.ofExcept (GraphState.init promises name files), #[]) requests
  state.report guarantees (numberLevels (acceptedNumbers requests.length refused) found)
  record refused
  return (← publishGraph state out work maxImportDepth emptyMap guarantees.frameMap none).1

/-- A refusal: the operation's number (from 1), its request, why it was
refused and, for a batch, the implicated moves. -/
private def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

/-- A refused rename from `--placements`, with its category (`RenameRefusal.Category`). -/
private def renameRefusal (number : Nat) (rename : Resolved.Rename) (why : RenameRefusal) : Json :=
  Json.mkObj [("operation", Lean.toJson number), ("request", rename.toJson), ("reason", .str why.reason),
    ("category", .str why.category.toString)]

/-- What a `--keep-going` run reports before it publishes. -/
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

private inductive ResolvedInput where
  | placements (files : Array String)
  | authoredSpec (config modulesRoot : String) (ownershipSubset : Option String)
  deriving Inhabited

/-- Validated resolved-mode options shared by both input paths. -/
private structure ResolvedArgs where
  input : ResolvedInput
  /-- `ID=MODULE` bindings of each chunk ID to its module path relative to the entry. -/
  chunks : Array String := #[]
  /-- Owners to leave unmoved. -/
  excluded : Array ChunkOwner := #[]
  /-- Whether to check each owner's move on its own instead of all as one batch. -/
  sequential : Bool := false

/-- Raw command-line options before the input mode has been validated. -/
private structure RawResolvedArgs where
  placements : Array String := #[]
  specConfig : Option String := none
  modulesRoot : Option String := none
  ownershipSubset : Option String := none
  chunks : Array String := #[]
  excluded : Array ChunkOwner := #[]
  sequential : Bool := false

private def ResolvedArgs.validate (raw : RawResolvedArgs) : Except String ResolvedArgs := do
  if raw.ownershipSubset.isSome && raw.specConfig.isNone then
    throw "--ownership-subset requires --spec-config"
  if raw.specConfig.isSome && !raw.placements.isEmpty then
    throw "--spec-config and --placements cannot be combined"
  let input ← match raw.specConfig with
    | some config =>
      let some modulesRoot := raw.modulesRoot | throw "--spec-config requires --modules-root"
      pure (.authoredSpec config modulesRoot raw.ownershipSubset)
    | none =>
      if raw.modulesRoot.isSome then throw "--modules-root requires --spec-config"
      if raw.placements.isEmpty then throw "expected --placements or --spec-config"
      pure (.placements raw.placements)
  pure {
    input
    chunks := raw.chunks
    excluded := raw.excluded
    sequential := raw.sequential
  }

/-- Apply placements derived from the exact `GraphInput` the caller supplies.
The external-placement adapter authenticates source bytes before this point. -/
private def applyResolved (promises : List CoreJS.HostPromise) (name : String)
    (root out work : System.FilePath) (files : GraphInput) (chunks : List Resolved.ChunkPlacement)
    (chunkModules : List Resolved.ChunkModule) (excluded : List ChunkOwner)
    (sequentialMode keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (originalParse : Option (String × Task (Except String NativeJs.ResolvedProgram)))
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (gate : Option StartupGate) : IO (CoreJS.Program × Option Json) := do
  let steps ← IO.ofExcept (Resolved.steps files chunks chunkModules excluded)
  let resolved := steps.flatMap (·.moves)
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (resolved.map (·.operation.target)).filterM fun (target : String) => (root / target).pathExists
  let init ← IO.ofExcept (GraphState.init promises name files)
  let publish (state : GraphState) :=
    publishGraph state out work maxImportDepth files.emptyMap guarantees.frameMap gate originalParse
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
  let operations := if sequentialMode then steps.map (·.operation)
    else if steps.isEmpty then [] else [Resolved.Step.batch steps]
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
      return .error { r with refusal := ({ moves := refused, imports := [] } : Resolved.Step).hint why }
  unless keepGoing do
    moves.set resolved
    let renames := renamesOf resolved
    renamed.set renames
    let (state, found) ← ofLog refusal
      (← IO.ofExcept (explainLog (applyAll (leveled (·.layout.strength) (·.apply · existing)) (init, #[]) operations)))
    state.report guarantees (numberLevels (acceptedNumbers operations.length []) found)
    -- Renames are numbered after the moves, one per move even in a batch.
    let claims := Resolved.renameClaims renames
    let state ← ofLog refusal (renames.zipIdx.foldlM (init := state) fun state (next, i) =>
      (rename claims state next).mapError fun (why : RenameRefusal) =>
        { operation := resolved.length + i + 1, refusal := Refusal.ofReason why.reason })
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
      if pairs.length > 1 then
        set (state, accepted, { report with cycleSteps := report.cycleSteps ++ [(pairs, why.reason)] }, owners)
        return some raw
      -- The owner's import-cycle step was refused first: a note on its final refusal.
      let note := (report.cycleSteps.find? fun (members, _) => pairs.all members.contains).map fun (_, reason) =>
        ("cycleStepRefusal", Json.str reason)
      let refused := Json.mkObj ([("operation", Lean.toJson number), ("request", step.toJson)] ++
        why.fields ++ note.toList)
      set (state, accepted, { report with refused := report.refused ++ [refused] },
        owners ++ (pairs.map (·, why.reason)).toArray)
      return some raw
  let sequential : IO (GraphState × Array Resolved.Move × KeepGoingReport) := do
    let ((), (state, accepted, checked, _)) ←
      IO.ofExcept ((Resolved.convert files chunks chunkModules excluded step).run (init, #[], {}, #[]))
    pure (state, accepted, checked)
  let (state, accepted, checked) ← if sequentialMode then sequential else
    match ← IO.ofExcept (explainLog (applyAll (·.apply · existing) init operations)) with
    | .ok state =>
      let accepted := (List.range resolved.length).map (· + 1)
      pure (state, resolved.toArray,
        { accepted, levels := (accepted.zip resolved).map fun (n, move) => (n, state.layout.strength, [move.operation]) })
    | .error refused => do
      batchRefusal.set (some refused)
      sequential
  if checked.accepted.isEmpty && !checked.refused.isEmpty then
    report.set checked
    throw (IO.userError "every operation was refused")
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
    | .error why => checked := { checked with refused := checked.refused ++ [renameRefusal number request why] }
  moves.set accepted.toList
  renamed.set kept.toList
  report.set checked
  state.report guarantees checked.levels
  publish state

/-- Decode and authenticate external placements, then apply the typed values. -/
private def runResolved (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (chunks : List Resolved.ChunkPlacement) (chunkModules : List Resolved.ChunkModule) (options : ResolvedArgs)
    (standIns keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (gate : Option StartupGate) : IO (CoreJS.Program × Option Json) := do
  let digests := chunks.map fun chunk => (chunk.file, chunk.placement.sourceSha256)
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let input := work / "input.mjs"
  let text ← IO.FS.readFile path
  IO.FS.writeFile input text
  let originalParse := if renameMembers then
      some (text, Task.spawn fun _ => ESTree.OutputCheck.parseOriginal text)
    else none
  let parsed ← loadModule input work true (digests.lookup name) guarantees.frameMap.isSome
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (validateModulePaths [name])
  let root := path.parent.getD "."
  let files ← discover entry deps root work standIns (chunks.map (·.file)) digests
    (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap guarantees.frameMap.isSome
  applyResolved promises name root out work files chunks chunkModules options.excluded.toList options.sequential keepGoing
    maxImportDepth renameMembers originalParse moves renamed report refusal batchRefusal guarantees gate

/-- Resolve authored selectors against the very same ASTs used by Operations.
The resulting placements stay in memory throughout the matching and move path. -/
private def runAuthored (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule) (options : ResolvedArgs)
    (ownershipSubset : Option SelectorOutput.OwnershipSubset)
    (standIns keepGoing : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (moves : IO.Ref (List Resolved.Move)) (renamed : IO.Ref (List Resolved.Rename))
    (report : IO.Ref KeepGoingReport) (refusal batchRefusal : IO.Ref (Option LogRefusal))
    (selectorFailure : IO.Ref (Option Json)) (guarantees : ReportSink) (gate : Option StartupGate) :
    IO (CoreJS.Program × Option Json) := do
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let input := work / "input.mjs"
  let text ← IO.FS.readFile path
  IO.FS.writeFile input text
  let originalParse := if renameMembers then
      some (text, Task.spawn fun _ => ESTree.OutputCheck.parseOriginal text)
    else none
  let parsed ← loadModule input work true (collectConstructorOffsets := guarantees.frameMap.isSome)
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (validateModulePaths [name])
  let root := path.parent.getD "."
  let sources := (tree.modules.toList.map (·.chunk) ++ tree.config.chunkImports.toList.map (·.1)).eraseDups
  let boundSources ← sources.mapM fun chunk => do
    let some file := Resolved.ChunkModule.lookup chunkModules chunk | throw (IO.userError s!"chunk {chunk} has no --chunk binding")
    pure file
  unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
  let files ← discover entry deps root work standIns boundSources []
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
    let resolved ← match SelectorOutput.resolveChunkWithDiagnostics input ownershipSubset with
      | .ok resolved => pure resolved
      | .error failure => do
        selectorFailure.set failure.selectorFailure
        throw (IO.userError failure.reason)
    chunks := chunks ++ [{ chunk, file, placement := resolved }]
  applyResolved promises name root out work files chunks chunkModules options.excluded.toList options.sequential keepGoing
    maxImportDepth renameMembers originalParse moves renamed report refusal batchRefusal guarantees gate

private partial def resolvedArgs (acc : RawResolvedArgs) : List String → Except String (RawResolvedArgs × List String)
  | "--sequential" :: rest => resolvedArgs { acc with sequential := true } rest
  | "--placements" :: file :: rest => resolvedArgs { acc with placements := acc.placements.push file } rest
  | "--spec-config" :: file :: rest => resolvedArgs { acc with specConfig := some file } rest
  | "--modules-root" :: dir :: rest => resolvedArgs { acc with modulesRoot := some dir } rest
  | "--ownership-subset" :: file :: rest =>
    if acc.ownershipSubset.isSome then throw "--ownership-subset may be given only once"
    else resolvedArgs { acc with ownershipSubset := some file } rest
  | "--chunk" :: id :: rest => resolvedArgs { acc with chunks := acc.chunks.push id } rest
  | "--exclude" :: pair :: rest =>
    match pair.splitOn "::" with
    | [chunk, owner] => resolvedArgs { acc with excluded := acc.excluded.push { chunk, owner } } rest
    | _ => throw s!"expected --exclude CHUNK::OWNER, got {pair}"
  | rest => pure (acc, rest)

private def usage : String :=
  "usage: operations [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "operations [FLAGS] AST.json OPERATION.json, or operations [FLAGS] [--renames=on|off] " ++
    "((--placements RESOLVED.json)+ | --spec-config CONFIG.yaml --modules-root DIR) " ++
    "(--chunk ID=MODULE)+ (--exclude ID::OWNER)* [--ownership-subset JSON] [--sequential] ENTRY.js OUT; " ++
    "FLAGS are --frame-map, --lower-all, --keep-going, --host-promise ID (repeatable), --browser-empty-import-map, " ++
      "--max-import-depth N and --reference-budget-ms N"

/-- The verdict field listing every host promise in force: the given ones and what they imply. -/
private def hostPromisesJson (a : CoreJS.HostPromises) : Json :=
  .arr (a.entries.map fun (p, impliedBy) =>
    Json.mkObj [("id", .str p.id), ("text", .str p.text),
      ("impliedBy", match impliedBy with | some id => .str id | none => .null)]).toArray

/-- Leading flags. -/
private structure Flags where
  frameMap : Bool := false
  standIns : Bool := true
  keepGoing : Bool := false
  /-- `--renames=on|off`, for `--placements` only. -/
  renames : Option Bool := none
  host : CoreJS.HostPromises := {}
  /-- `--browser-empty-import-map`: require a native browser without effective import mappings. -/
  emptyMap : Bool := false
  /-- `--max-import-depth N`: refuse to emit an output deeper than `N` nested modules. -/
  maxImportDepth : Option Nat := none
  /-- `--reference-budget-ms N`: the reference run's wall-clock budget (`ReferenceRun.bounded`). -/
  referenceBudgetMs : Nat := 20000

/-- Leading `--lower-all`, `--keep-going`, `--renames=on|off`, `--host-promise ID` (repeatable),
`--browser-empty-import-map`, `--max-import-depth N` and `--reference-budget-ms N`, in any order. -/
private partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--frame-map" :: rest => flags { acc with frameMap := true } rest
  | "--lower-all" :: rest => flags { acc with standIns := false } rest
  | "--keep-going" :: rest => flags { acc with keepGoing := true } rest
  | "--browser-empty-import-map" :: rest => flags { acc with emptyMap := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--host-promise" :: id :: rest => do
    flags { acc with host := ← acc.host.add (← CoreJS.HostPromise.ofId id) } rest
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

/-- Exit codes: 0 when every operation is accepted, 2 when `--keep-going`
published the accepted operations and refused others, 1 when nothing was
published (a refused input, operation log or output, or every operation refused).

For authored or resolved placements, a caller may require synchronous startup
evidence at publication. The verdict includes `certificateStartup` only after
the proof has been connected to the reread files and publication succeeds. -/
def main (args : List String) (gate : Option StartupGate := none) : IO UInt32 := do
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
  let { standIns, keepGoing, host, emptyMap, .. } := flagged
  let frameMap ← IO.mkRef (none : Option Json)
  let guarantees : ReportSink :=
    { budgetMs := flagged.referenceBudgetMs, report := reported
      frameMap := if flagged.frameMap then some frameMap else none }
  let promises := host.given
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let fields := if host.entries.isEmpty then fields else fields ++ [("hostPromises", hostPromisesJson host)]
    let fields := if emptyMap then fields ++ [("browserEmptyImportMap", .bool true)] else fields
    let converted ← moves.get
    let refusalField (name : String) (refused : Option LogRefusal) : List (String × Json) :=
      (refused.map fun r => [(name, Json.mkObj (("operation", Lean.toJson r.operation) :: r.refusal.fields))]).getD []
    let fields := fields ++ refusalField "refusal" (← refusal.get) ++ refusalField "batchRefusal" (← batchRefusal.get)
    let selectorFailureFields := match ← selectorFailure.get with
      | none => []
      | some diagnostics => [("selectorFailure", diagnostics)]
    let fields := fields ++ selectorFailureFields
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
      | some { proved, reference } =>
        let final := match proved.getLast? with
          | some last => [("guarantee", .str last.strength.label)]
          | none => []
        fields ++ final ++ [("guarantees", .arr (proved.map Proved.toJson).toArray), ("reference", reference)]
    return if keepGoing then
        fields ++ [("accepted", Lean.toJson checked.accepted), ("refused", .arr checked.refused.toArray)] ++
          (if cycleSteps.isEmpty then [] else [("cycleStepRefusals", .arr cycleSteps.toArray)])
      else fields
  let finish (fields : List (String × Json)) (startup : Option Json := none) : IO UInt32 := do
    let refusedAny := !(← kept.get).refused.isEmpty
    let evidence := startup.toList.map fun result => ("certificateStartup", result)
    let evidence := evidence ++ (← frameMap.get).toList.map fun result => ("frameMap", result)
    IO.println (verdict (if refusedAny then "partial" else "accepted") (← report (fields ++ evidence))).compress
    return if refusedAny then 2 else 0
  try
    if args.head? == some "--placements" || args.head? == some "--spec-config" then
      let (rawOptions, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let options ← IO.ofExcept (ResolvedArgs.validate rawOptions)
      let mut bound : Std.HashMap String String := {}
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let chunkModules : List Resolved.ChunkModule := bound.toList.map fun (chunk, module) => { chunk, module }
      -- A binding without a placement only names its chunk's module for `chunk:` import entries.
      let outDir ← IO.ofExcept (outputDirectory out)
      -- Strict runs rename only on request: `RenameOperation.check` refuses
      -- function and class names, which resolver members routinely include.
      let renameMembers := flagged.renames.getD keepGoing
      let (program, startup) ← IO.FS.withTempDir fun work => do
        match options.input with
        | .authoredSpec config modules subsetFile => do
          let tree ← AuthoredSpec.loadTree config modules
          let ownershipSubset ← match subsetFile with
            | none => pure none
            | some file => do
              let json ← IO.ofExcept ((Lean.Json.parse (← IO.FS.readFile file)).mapError fun why => s!"{file}: {why}")
              let subset ← IO.ofExcept (SelectorOutput.OwnershipSubset.parse json)
              for selection in subset.modules do
                unless tree.modules.any (fun module => module.chunk == selection.chunk &&
                    module.canonicalPath == selection.module) do
                  throw (IO.userError s!"ownership subset names unknown module {selection.chunk}::{selection.module}")
              pure (some subset)
          runAuthored promises emptyMap entry outDir work tree chunkModules options ownershipSubset standIns keepGoing
            flagged.maxImportDepth renameMembers moves renamed kept refusal batchRefusal selectorFailure guarantees gate
        | .placements files => do
          let mut chunks : Array Resolved.ChunkPlacement := #[]
          for file in files do
            let json ← IO.ofExcept ((Lean.Json.parse (← IO.FS.readFile file)).mapError fun why => s!"{file}: {why}")
            for placement in (← IO.ofExcept (Resolved.exports file json)) do
              let id := placement.ownership.chunk
              let some module := bound[id]? | throw (IO.userError s!"{file}: chunk {id} has no --chunk binding")
              if chunks.any (·.file == module) then throw (IO.userError s!"chunk {id} is resolved twice")
              chunks := chunks.push { chunk := id, file := module, placement }
          runResolved promises emptyMap entry outDir work chunks.toList chunkModules options standIns keepGoing
            flagged.maxImportDepth renameMembers moves renamed kept refusal batchRefusal guarantees gate
      return ← finish [("modules", Lean.toJson (program.modules.map (·.name)))] startup
    if gate.isSome then throw (IO.userError "startup certification requires authored or resolved placements")
    if flagged.renames.isSome then throw (IO.userError "--renames applies only to --placements")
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
        refused := refused.map fun r => refusalJson r rows[r.operation - 1]! }
      if !refused.isEmpty && refused.length == requests.length then
        throw (IO.userError "every operation was refused")
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        if flagged.frameMap then throw (IO.userError "--frame-map needs an output directory")
        if keepGoing then throw (IO.userError "--keep-going needs an output directory")
        let ast ← readProgram sourcePath
        let nodes ← IO.ofExcept (ESTreeUnits.nodes ast)
        let some module := requests.head?.bind (·.modules.head?) |
          throw (IO.userError "expected at least one operation")
        -- Without a deployment, the first operation's module names the input.
        match ← IO.ofExcept (standalone? module nodes requests (CoreJS.HostPromise.importMetaAbsentKeys promises) emptyMap) with
        | some decoded => return (← checked promises emptyMap decoded requests [] false refusal guarantees).1.1
        | none =>
          let file ← IO.ofExcept (GraphModule.fromAST module ast)
          let input ← IO.ofExcept (({ absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises, emptyMap } : GraphInput).push file)
          let init ← IO.ofExcept (GraphState.init promises module input)
          let (state, found) ← ofLog refusal
            (applyAll (leveled (·.layout.strength) (·.apply · [])) (init, #[]) requests)
          state.report guarantees (numberLevels (acceptedNumbers requests.length []) found)
          return state.checked.program
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        runSource promises emptyMap sourcePath out work requests standIns keepGoing flagged.maxImportDepth refusal guarantees
          record
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    finish (single ++ [("modules", Lean.toJson (program.modules.map (·.name)))])
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end EsmSplit.Approaches.Operations

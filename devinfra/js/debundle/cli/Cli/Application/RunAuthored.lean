module

import Cli.Application.Profile
public import Cli.Application.PublishGraph
public import Checker.Discover
import Checker.Graph.SourceIndex
public import Checker.Resolved
public import Checker.Selector.Candidates
import Checker.Selector.Comments
public import Checker.Selector.Coverage
public import Checker.Selector.Output
public import Checker.Selector.Readback
public import Checker.Selector.Realization
public import Checker.Selector.Resolution
public import Checker.Selector.SpecTree
public import Checker.Receipt
import Hash.Sha256.Fast
import Hash.Sha256.Hex
public import EsmSplit.ModuleFiles

public section

open Debundle.Checker

open Lean (Json)
open EsmSplit.ModuleFiles

namespace Debundle.Cli

/-- Inline policies and empty priorities alone are no-ops on untouched
dependencies. Every loaded module and import row requires resolution. -/
private def declaredChunks (tree : AuthoredSpec.Tree) : List String :=
  (tree.modules.toList.map (·.chunk) ++ tree.config.chunkImports.toList.map (·.1) ++
    tree.config.routingChunks.toList ++ [tree.config.mainChunkId]).eraseDups

private def moduleSpec (m : AuthoredSpec.TreeModule) : SelectorCandidates.ModuleSpec :=
  { path := m.path, canonicalPath := some m.canonicalPath, spec := m.contents }

private def groupModules (modules : List AuthoredSpec.TreeModule) :
    Std.HashMap String (List SelectorCandidates.ModuleSpec) :=
  modules.foldr (fun m groups =>
    groups.insert m.chunk (moduleSpec m :: (groups[m.chunk]?).getD [])) {}

private theorem groupModules_lookup (ms : List AuthoredSpec.TreeModule) (chunk : String) :
    ((groupModules ms)[chunk]?).getD [] =
      ms.filterMap (fun m => if m.chunk == chunk then some (moduleSpec m) else none) := by
  induction ms with
  | nil => simp [groupModules]
  | cons m ms ih =>
    unfold groupModules at *
    by_cases h : m.chunk = chunk <;>
      simp [List.foldr_cons, Std.HashMap.getElem?_insert, h, ih]

/-- Couple the original declaration to the result certified from that exact
input, including the helper expansion and the final residual ownership. -/
private structure CertifiedChunk (loaded : AuthoredSpec.Tree) (files : GraphInput) where
  file : String
  spec : SelectorCandidates.ChunkProgram
  modules : spec.modules = (((groupModules loaded.modules.toList)[spec.chunk]?).getD []).toArray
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
  rw [c.modules, chunk, List.toList_toArray, groupModules_lookup]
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

/-- One publication contract for the staged files and their decoder. -/
private structure AuthoredPublication
    {files : GraphInput} {init : GraphState} {existing : List String}
    {facts : SelectorReadback.Facts} {enabled : Bool}
    (loaded : AuthoredSpec.Tree)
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
      GraphReport guarantees.toCheckContext plan.names.state →
      Except String (PLift (AuthoredPublication loaded sources bindings plan tree actual ∧
        plan.names.state.Readback guarantees.goal.skipStartup actual))) := do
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
  return fun tree actual read fullDecode report => do
    let ⟨inventory⟩ ← SelectorRealization.checkFiles authored tree
    let ⟨requests⟩ ← SelectorRealization.checkRequests layout tree
    let ⟨staged⟩ ← SelectorRealization.stage initialized plan covered agree kept tree actual read
      (fun full => GraphRealization.checkSites files init names.state tree full (fullDecode full))
    -- Only the full path proved the installation during physical readback.
    let ⟨verified⟩ ← if full : files.standIns = [] then
        pure (PLift.up ((staged.files full).readback report))
      else names.state.checkReadback read report
    return ⟨⟨consumed, modulesConsumed consumed, inventory, resolved.emitted requests, staged⟩, verified⟩

/-- Immutable source data shared across candidate layouts. Unselected dependencies
need neither hashing nor rename analysis. -/
structure IndexedSource where
  file : GraphModule
  digest : Thunk String
  facts : Thunk RenameFacts

private def indexSources (files : GraphInput) : Std.HashMap String IndexedSource :=
  files.sourceIndex.map fun _ item =>
    let file := item.file
    { file
      digest := Thunk.mk fun _ => Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 file.source.toUTF8)
      facts := Thunk.mk fun _ => RenameFacts.ofNodes file.nodes }

/-- One invocation fixes the entry and parsing options. Equivalence trials
fully lower dependencies, so discovery and the original link are independent
of selector ownership. Selector-only rows never force the link. -/
structure TrialInput where
  parsed : ParsedModule
  files : GraphInput
  byFile : Std.HashMap String IndexedSource
  host : AuthoredSpec.HostSpec
  promises : List CoreJS.HostPromise
  name : String
  initial : Thunk (Except String { s // GraphState.init promises name files = .ok s })

/-- Apply each placement to the same original graph, retaining the initialization
equation for publication. Candidate links and proofs belong to this row. -/
private def applyResolved (input : TrialInput) (root out work : System.FilePath)
    (loaded : AuthoredSpec.Tree)
    (sources : List (CertifiedChunk loaded input.files))
    (chunkModules : List Resolved.ChunkModule)
    (maxImportDepth : Option Nat) (renameMembers : Bool)
    (report : IO.Ref Receipt.History) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (trial : Bool) : IO (Option (Completion guarantees.toCheckContext true)) := do
  let files := input.files
  let decisions := layoutDecisions sources
  let record (history : Receipt.History) := report.set { history with layoutDecisions := some decisions }
  record {}
  let authored := sources.map (·.origin.checked)
  let chunks := authored.map (·.chunk)
  let layout ← IO.ofExcept (Resolved.complete chunks chunkModules)
  let steps ← timedStage "plan" fun _ => IO.ofExcept (Resolved.planSteps files layout)
  let batch := Receipt.batch steps
  let resolved := batch.moves.map Prod.snd
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (resolved.map (·.operation.target)).filterM fun (target : String) => (root / target).pathExists
  let initResult ← timedStage "link" fun _ => IO.ofExcept input.initial.get
  let init := initResult.val
  guarantees.warnLapse init
  -- The checks below run on one thread. What publication needs from the sources is computed beside them.
  -- Selection can change between rows. Only selected chunks use original facts.
  -- Readback asks for them once per moved unit, even without renames.
  let chunkFacts : Std.HashMap String (Task RenameFacts) :=
    .ofList <| chunks.filterMap fun chunk =>
      (input.byFile[chunk.file]?).map fun item => (chunk.file, Task.spawn fun _ => item.facts.get)
  let facts (file : GraphModule) : RenameFacts :=
    match chunkFacts[file.name]? with
    | some facts => facts.get
    | none => RenameFacts.ofNodes file.nodes
  let commenting := if trial then .pure (.ok {}) else Task.spawn fun _ => SpecComments.ofAuthored authored
  -- Rename edits need the spans of the original identifiers.
  let spanned : Std.HashMap String (Task (Except String NativeJs.ResolvedProgram)) :=
    if trial || !renameMembers then {} else .ofList <| chunks.filterMap fun chunk => do
      let item ← input.byFile[chunk.file]?
      return (chunk.file, match if chunk.file == input.name then input.parsed.resolvedWithSpans else none with
        | some resolved => .pure (.ok resolved)
        | none => Task.spawn fun _ => ESTree.OutputCheck.parseOriginal item.file.source)
  let publish
      (run : SelectorReadback.Selection init existing)
      (plan : SelectorRealization.Plan run facts renameMembers) := do
    let names := plan.names
    let verify ← verifyAuthored guarantees loaded sources chunkModules layout plan initResult.property
    let (⟨report⟩, source) ← timedStage "startup" fun _ => names.state.report guarantees
      (batch.check.toList.map fun check => (check.ids.head!, check.request))
    let comments ← IO.ofExcept commenting.get
    publishGraph (comments := comments) guarantees ⟨names.state, report, source⟩ files out work maxImportDepth
      spanned
      init (SelectorReadback.operations run.steps.toList)
      (AuthoredPublication loaded sources chunkModules plan) verify
      (fun _ _ publication full => by
        obtain ⟨_, evidence, _⟩ := publication.staged.decoded full
        exact ⟨evidence.physical, evidence.exports⟩)
  -- Diagnostics only: explain a refusal's back edges with the resolver's ownership.
  let explainLog {σ : Type} (result : Except LogRefusal σ) : Except String (Except LogRefusal σ) :=
    match result with
    | .ok state => pure (.ok state)
    | .error r => do
      let why ← Resolved.explainRefusal chunks resolved r.refusal
      return .error { r with refusal := why }
  let result ← timedStage "execute" fun _ => IO.ofExcept (explainLog (SelectorReadback.execute init existing steps))
  if let .error _ := result then
    record { moves := batch.moves, rejected := batch.check }
  let run ← ofLog refusal guarantees.finding result
  record batch.history
  -- Renames are numbered after all owners and import-only requests.
  let plan ← ofLog refusal guarantees.finding ((SelectorRealization.planEdits run facts renameMembers).mapError
    fun (i, why) => { operation := batch.count + i, refusal := Refusal.ofReason why.reason })
  record (batch.history plan.names.kept.toList)
  if trial then return none
  return some (← publish run plan)

/-- Prepare the input graph independently of any one layout. A REPL can load
the entry and its dependencies before it receives the first proposal. -/
def prepareAuthoredInput (source : EntryFile)
    (host : AuthoredSpec.HostSpec) (profile : CoreJS.HostProfile)
    (renameMembers : Bool)
    (standIns := false) (collectConstructorOffsets := false) :
    IO (List String → IO TrialInput) := do
  let { path, name, root } := source
  let promises := host.promises.given
  let staticResolve := host.resolveByPath
  let parsed ← timedStage "parse" fun _ => loadModule path (name := name)
    (collectConstructorOffsets := collectConstructorOffsets) (identifierSpans := renameMembers || staticResolve)
    (staticResolve := staticResolve) (baseUrl := host.rootUrl)
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (EsmSplit.validateModulePaths [name])
  return fun boundSources => do
    let files ← timedStage "discover" fun _ => discover entry deps root standIns boundSources
      (CoreJS.HostPromise.sharedMeta promises) host.modules host.rootUrl staticResolve collectConstructorOffsets
      profile
    let files := { files with repeatSelections := true }
    -- Linking doesn't depend on the selectors, so it runs while the caller resolves them.
    let linking := Task.spawn fun _ => match GraphState.init promises name files with
      | .error why => Except.error why
      | .ok init => .ok ⟨init, rfl⟩
    let input : TrialInput := {
      parsed, files, byFile := indexSources files, host, promises, name
      initial := Thunk.mk fun _ => linking.get
    }
    pure input

/-- Resolve authored selectors against the very same ASTs used by Operations.
The resulting placements stay in memory throughout the matching and move path. -/
def runAuthored (host : AuthoredSpec.HostSpec) (source : EntryFile) (out work : System.FilePath)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule)
    (standIns : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (report : IO.Ref Receipt.History) (refusal : IO.Ref (Option LogRefusal))
    (selectorFailure : IO.Ref (Option Json)) (selectorSelection : IO.Ref (Option Json))
    (guarantees : ReportSink)
    (trial : Option (IO.Ref (Option TrialInput))) (selectorsOnly : Bool := false) :
    IO (Option (Completion guarantees.toCheckContext true)) := do
  let { name, root, .. } := source
  let cached ← match trial with
    | some cache => cache.get
    | none => pure none
  let prepare ← show IO (List String → IO TrialInput) from do
    if let some input := cached then
      return fun _ => do
        unless input.name == name do
          throw (IO.userError s!"the graph was loaded with entry {input.name}, not {name}")
        unless input.host == host do
          throw (IO.userError "the graph was loaded under another `host` section; all trials on one graph must have the same")
        pure input
    let load ← prepareAuthoredInput source host guarantees.deployment.profile
      renameMembers standIns guarantees.frameMap.isSome
    return fun boundSources => do
      let input ← load boundSources
      if let some cache := trial then cache.set (some input)
      pure input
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
  -- First binding wins, as in ChunkModule.lookup.
  let bindings := chunkModules.foldr (fun c index => index.insert c.chunk c.module)
    ({} : Std.HashMap String String)
  unless bindings[tree.config.mainChunkId]? == some name do
    throw (IO.userError s!"main chunk {tree.config.mainChunkId} must bind the entry {name}")
  let boundSources ← sources.mapM fun chunk => do
    let some file := bindings[chunk]? | throw (IO.userError s!"chunk {chunk} has no file; add `chunks.{chunk}.file` or pass --chunk")
    pure file
  unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
  let input ← prepare boundSources
  let files := input.files
  let fromSelector {α : Type} (chunk : String) (r : Except SelectorOutput.SelectorRefusal α) : IO α := do
    match r with
    | .ok x => return x
    | .error failure =>
      selectorFailure.set failure.selectorFailure
      for claims in failure.conflicts do
        guarantees.finding "duplicate_unit_claim" (.arr (claims.map fun claim => Json.mkObj [
          ("chunk", .str chunk), ("unit", Lean.toJson claim.unit), ("owner", .str claim.owner),
          ("selector_kind", .str claim.selectorKind.label), ("selector_index", Lean.toJson claim.selectorIndex),
          ("target_position", Lean.toJson claim.targetPosition)]))
      throw (IO.userError failure.reason)
  let byFile := input.byFile
  let byChunk := groupModules tree.modules.toList
  let mut certified : List (CertifiedChunk tree files) := []
  for chunk in sources do
    let some file := bindings[chunk]? | throw (IO.userError s!"chunk {chunk} has no file; add `chunks.{chunk}.file` or pass --chunk")
    let some item := byFile.get? file
      | throw (IO.userError s!"chunk {chunk}: module {file} is not reached from the entry")
    let source := item.file
    if files.standIns.contains file then throw (IO.userError s!"chunk {chunk}: module {file} is an opaque stand-in")
    let modules := ((byChunk[chunk]?).getD []).toArray
    let digest := item.digest.get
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
      throw (IO.userError s!"missing chunks.{chunk}.imports; write [] for no requests")
    let origin ← timedStage "select" fun _ => fromSelector chunk (SelectorResolution.certifyWithOriginsDetailed files file input)
    certified := ⟨file, input, rfl, rfl, rfl, rfl, origin⟩ :: certified
  if selectorsOnly && trial.isSome then
    let rows := certified.reverse.flatMap fun chunk => Id.run do
      let checked := chunk.origin.checked
      let mut rows := checked.modules.toList.flatMap fun module =>
        module.spec.members.toList.zipIdx.filterMap fun (member, index) => do
          let [unit] := checked.index.getD member.binding.name [] | none
          guard (chunk.origin.taken.contains unit)
          some (Json.mkObj [
            ("chunk", .str chunk.spec.chunk),
            ("file", .str chunk.file),
            ("owner", .str (module.canonicalPath.getD module.path)),
            ("kind", .str "member"),
            ("selectorIndex", Lean.toJson index),
            ("unit", Lean.toJson unit),
            ("binding", .str member.binding.name),
            ("name", Lean.toJson (member.name.getD member.binding.name)),
          ])
      rows := rows ++ checked.receipt.hits.filterMap fun hit => do
        guard (chunk.origin.taken.contains hit.ordinal)
        some (Json.mkObj [
          ("chunk", .str chunk.spec.chunk),
          ("file", .str chunk.file),
          ("owner", .str hit.target.owner),
          ("kind", .str "source_match"),
          ("selectorIndex", Lean.toJson hit.target.selectorIndex),
          ("unit", Lean.toJson hit.ordinal),
          ("binding", Lean.toJson hit.binding),
          ("name", Lean.toJson (hit.target.names.map Prod.snd)),
        ])
      return rows
    selectorSelection.set (some (.arr rows.toArray))
    return none
  -- The process ends soon after a publication, so freeing the original graph is wasted time.
  if trial.isNone then Runtime.forget input
  applyResolved input root out work tree certified.reverse chunkModules
    maxImportDepth renameMembers report refusal guarantees trial.isSome

end Debundle.Cli

end

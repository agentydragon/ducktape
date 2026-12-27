module

import Cli.Application.Profile
public import Cli.Application.PublishGraph
public import Checker.Graph.Discover
import Checker.Graph.SourceIndex
public import Checker.Ownership.Moves
public import Checker.Ownership.Candidates
import Checker.Spec.Comments
public import Checker.Ownership.Coverage
public import Checker.Ownership.Candidate
public import Checker.Ownership.Readback
public import Checker.Ownership.Realization
public import Checker.Ownership.Claims
public import Checker.Spec.Tree
public import Checker.Ownership.Receipt
import Hash.Sha256.Fast
import Hash.Sha256.Hex
public import SplitPlan.ModuleFiles

public section

open Debundle.Checker

open Lean (Json)
open SplitPlan.ModuleFiles

namespace Debundle.Cli

/-- Inline policies and empty priorities alone are no-ops on untouched
dependencies. Every loaded module and import row requires resolution. -/
private def declaredChunks (tree : AuthoredSpec.Tree) : List String :=
  (tree.modules.toList.map (·.chunk) ++ tree.config.routedChunks.toList ++ [tree.config.mainChunkId]).eraseDups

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
  imports : spec.chunkImports = (loaded.config.chunk spec.chunk).imports
  priority : spec.importOrder = (loaded.config.chunk spec.chunk).importOrder.getD #[]
  routing : spec.mode = (loaded.config.chunk spec.chunk).mode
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
    exact List.mem_append_left _ (List.mem_append_left _ ((List.mem_map.mpr ⟨m, present, rfl⟩)))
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
  let helpers := (SelectorResolution.pins checked.modules).filterMap fun pin => do
    let [unit] := checked.index.getD pin.binding [] | none
    guard (!c.origin.taken.contains unit)
    return Json.mkObj [("owner", .str pin.owner), ("binding", .str pin.binding), ("unit", Lean.toJson unit)]
  let modules := c.spec.modules.map fun m =>
    let owner := m.canonicalPath.getD m.path
    Json.mkObj [("owner", .str owner), ("emitted", .bool (owners.contains owner)),
      ("privateHelpers", .bool m.spec.privateHelpers)]
  Json.mkObj [("chunk", .str chunk), ("file", .str c.file), ("mode", .str mode),
    ("defaultMode", .bool (loaded.config.chunk chunk).unassignedMode.isNone),
    ("catchall", Lean.toJson c.spec.mode.catchall), ("residualUnits", Lean.toJson checked.remaining),
    ("privateHelpers", Lean.toJson helpers), ("modules", Lean.toJson modules),
    ("priority", Lean.toJson c.spec.importOrder), ("owners", Lean.toJson owners)]

private def layoutDecisions {loaded files} (sources : List (CertifiedChunk loaded files)) : Json :=
  let active := Std.HashSet.ofList (sources.map (·.spec.chunk))
  let inactive := loaded.config.chunks.toList.filterMap fun chunk =>
    if (chunk.unassignedMode.isSome || chunk.importOrder.isSome) && !active.contains chunk.id then some chunk.id else none
  Json.mkObj [("chunks", Lean.toJson (sources.map CertifiedChunk.decisions)),
    ("unchangedChunks", Lean.toJson inactive)]

/-- One publication contract for the staged files and their decoder. -/
private structure AuthoredPublication
    {files : GraphInput} {init : LinkedGraph} {existing : List String}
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
    {files : GraphInput} {init : LinkedGraph} {existing : List String}
    {facts : SelectorReadback.Facts} {enabled : Bool}
    (guarantees : ReportSink) (loaded : AuthoredSpec.Tree)
    (sources : List (CertifiedChunk loaded files)) (bindings : List Resolved.ChunkModule)
    (layout : Resolved.CompleteLayout) {run : SelectorReadback.Selection init existing}
    (plan : SelectorRealization.Plan run facts enabled)
    (initialized : LinkedGraph.init ps entry files = .ok init) :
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
  let agree := (SelectorReadback.checkExecution covered.rows).down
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
structure IndexedSource extends SourceEntry where
  digest : Thunk String
  facts : Thunk RenameFacts

private def indexSources (files : GraphInput) : Std.HashMap String IndexedSource :=
  files.sourceIndex.map fun _ item =>
    { toSourceEntry := item
      digest := Thunk.mk fun _ => Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 item.file.source.toUTF8)
      facts := Thunk.mk fun _ => RenameFacts.ofNodes item.file.nodes }

/-- Selector batches share discovery and the source index without starting a link. -/
structure SelectionInput where
  parsed : ParsedModule
  files : GraphInput
  byFile : Std.HashMap String IndexedSource
  host : AuthoredSpec.HostSpec
  promises : List CoreJS.HostPromise
  name : String

/-- Full trials also share the original link. Its proof is tied to this graph. -/
structure TrialInput extends SelectionInput where
  initial : Task (Except String { s // LinkedGraph.init promises name files = .ok s })

/-- The index distinguishes paths that can publish from trials. -/
inductive AuthoredMode : Bool → Type where
  | publish : AuthoredMode false
  | trial (cache : IO.Ref (Option TrialInput)) : AuthoredMode true
  | selectors (cache : IO.Ref (Option SelectionInput)) : AuthoredMode true

/-- Only publication carries filesystem destinations. -/
inductive AuthoredDestination : Bool → Type where
  | publish (out work : System.FilePath) : AuthoredDestination false
  | check : AuthoredDestination true

inductive SelectionKind where
  | member
  | sourceMatch

structure SelectionRow where
  chunk : String
  file : String
  owner : String
  kind : SelectionKind
  selectorIndex : Nat
  unit : Nat
  binding : Option String
  name : Option String

inductive AuthoredResult (context : CheckContext) : Bool → Type where
  | selected (rows : List SelectionRow) : AuthoredResult context true
  | provisional : AuthoredResult context true
  | published (receipt : Completion context) : AuthoredResult context false

private def finishLayout {context : CheckContext} {trial : Bool}
    (destination : AuthoredDestination trial)
    (publish : System.FilePath → System.FilePath → IO (Completion context)) :
    IO (AuthoredResult context trial) :=
  match destination with
  | .check => pure .provisional
  | .publish out work => AuthoredResult.published <$> publish out work

/-- Retain the layout outcome even if a later stage refuses the proposal. -/
structure RunProgress where
  layoutDecisions : Option Json := none
  outcome : Receipt.Outcome := .notChecked
  comparisonBasis : Option ComparisonBasis := none
  refusal : Option IndexedRefusal := none
  selectorFailure : Option SelectorOutput.SelectorRefusal := none

def RunProgress.refuse (progress : IO.Ref RunProgress) (r : IndexedRefusal) : IO Unit :=
  progress.modify fun p => { p with refusal := some r }

/-- Start the link before resolving any selectors. The link stage in
`applyResolved` measures only the wait for this task on each layout. -/
def SelectionInput.startLink (input : SelectionInput) : IO TrialInput :=
  timedStage "schedule_link" fun _ => do
    return { toSelectionInput := input
             initial := Task.spawn fun _ => match LinkedGraph.init input.promises input.name input.files with
               | .error why => Except.error why
               | .ok init => .ok ⟨init, rfl⟩ }

/-- Apply each placement to the same original graph, retaining the initialization
equation for publication. Candidate links and proofs belong to this row. -/
private def applyResolved {trial : Bool} (input : TrialInput) (root : System.FilePath)
    (destination : AuthoredDestination trial)
    (loaded : AuthoredSpec.Tree)
    (sources : List (CertifiedChunk loaded input.files))
    (chunkModules : List Resolved.ChunkModule)
    (maxImportDepth : Option Nat) (renameMembers : Bool)
    (progress : IO.Ref RunProgress)
    (guarantees : ReportSink) : IO (AuthoredResult guarantees.toCheckContext trial) := do
  let files := input.files
  progress.modify fun p => { p with layoutDecisions := some (layoutDecisions sources) }
  let record (outcome : Receipt.Outcome) := progress.modify fun p => { p with outcome }
  let authored := sources.map (·.origin.checked)
  let chunks := authored.map (·.chunk)
  let layout ← IO.ofExcept (Resolved.complete chunks chunkModules)
  let proposal ← timedStage "plan" fun _ =>
    IO.ofExcept (Resolved.planProposal files (fun name => input.byFile[name]?.map (·.toSourceEntry)) layout)
  let batch := Receipt.batch proposal
  let resolved := proposal.moves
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
  let spanned : Std.HashMap String (Task (Except String NativeJS.ResolvedProgram)) :=
    if trial || !renameMembers then {} else .ofList <| chunks.filterMap fun chunk => do
      let item ← input.byFile[chunk.file]?
      return (chunk.file, match if chunk.file == input.name then input.parsed.resolvedWithSpans else none with
        | some resolved => .pure (.ok resolved)
        | none => Task.spawn fun _ => ESTree.OutputCheck.parseOriginal item.file.source)
  let publish (out work : System.FilePath)
      (run : SelectorReadback.Selection init existing)
      (plan : SelectorRealization.Plan run facts renameMembers) := do
    let names := plan.names
    let verify ← verifyAuthored guarantees loaded sources chunkModules layout plan initResult.property
    let (⟨report⟩, source) ← timedStage "startup" fun _ => names.state.report guarantees
    let comments ← IO.ofExcept commenting.get
    publishGraph (comments := comments) guarantees ⟨names.state, report, source⟩ files out work maxImportDepth
      spanned
      init run.proposal.layout.moves
      (AuthoredPublication loaded sources chunkModules plan) verify
      (fun _ _ publication full => by
        obtain ⟨_, evidence, _⟩ := publication.staged.decoded full
        exact ⟨evidence.physical, evidence.exports⟩)
  -- Diagnostics only: explain a refusal's back edges with the resolver's ownership.
  let explainLayout {σ : Type} (result : Except Refusal σ) : Except String (Except IndexedRefusal σ) :=
    match result with
    | .ok state => pure (.ok state)
    | .error refusal => do
      let why ← Resolved.explainRefusal chunks resolved refusal
      return .error { position := .layout, refusal := why }
  let result ← timedStage "execute" fun _ => IO.ofExcept (explainLayout (SelectorReadback.execute init existing proposal))
  if let .error _ := result then
    record (.refused batch)
  let run ← ofCheck (RunProgress.refuse progress) guarantees.finding result
  record (.accepted batch [])
  -- Renames are numbered after all owners and import-only requests.
  let plan ← ofCheck (RunProgress.refuse progress) guarantees.finding ((SelectorRealization.planEdits run facts renameMembers).mapError
    fun (i, why) => { position := .rename batch.count i, refusal := Refusal.ofReason why.reason })
  let basis := plan.names.state.comparisonBasis
  progress.modify fun p =>
    { p with outcome := .accepted batch plan.names.kept.toList, comparisonBasis := some basis }
  guarantees.warnRenames basis
  finishLayout destination (fun out work => publish out work run plan)

/-- Prepare the input graph independently of any one layout. A REPL can load
the entry and its dependencies before it receives the first proposal. -/
def prepareAuthoredInput (source : EntryFile)
    (host : AuthoredSpec.HostSpec) (profile : CoreJS.HostProfile)
    (renameMembers : Bool)
    (standIns := false) (collectConstructorOffsets := false) :
    IO (List String → IO SelectionInput) := do
  let { path, name, root } := source
  let promises := host.promises.given
  let staticResolve := host.resolveByPath
  let parsed ← timedStage "parse" fun _ => loadModule path (name := name)
    (collectConstructorOffsets := collectConstructorOffsets) (identifierSpans := renameMembers || staticResolve)
    (staticResolve := staticResolve) (baseUrl := host.rootUrl)
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (SplitPlan.validateModulePaths [name])
  return fun boundSources => do
    let files ← timedStage "discover" fun _ => discover entry deps root standIns boundSources
      (CoreJS.HostPromise.sharedMeta promises) host.modules host.rootUrl staticResolve collectConstructorOffsets
      profile parsed.usedBaseUrl
    let files := { files with repeatSelections := true }
    return { parsed, files, byFile := indexSources files, host, promises, name }

private def selectChunks (input : SelectionInput) (tree : AuthoredSpec.Tree) (sources : List String)
    (bindings : Std.HashMap String String) (progress : IO.Ref RunProgress) (guarantees : ReportSink) :
    IO (List (CertifiedChunk tree input.files)) := do
  let files := input.files
  let fromSelector {α : Type} (chunk : String) (r : Except SelectorOutput.SelectorRefusal α) : IO α := do
    match r with
    | .ok x => return x
    | .error failure =>
      progress.modify fun p => { p with selectorFailure := some failure }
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
    let config := tree.config.chunk chunk
    let input : SelectorCandidates.ChunkProgram := {
      chunk
      program := source.ast
      modules
      sourceSha256 := some digest
      importOrder := config.importOrder.getD #[]
      chunkImports := config.imports
      mode := config.mode
    }
    if modules.isEmpty && config.imports.isNone && input.mode.isInline then
      throw (IO.userError s!"missing chunks.{chunk}.imports; write [] for no requests")
    let origin ← timedStage "select" fun _ => fromSelector chunk (SelectorResolution.certifyWithOriginsDetailed files file input)
    certified := ⟨file, input, rfl, rfl, rfl, rfl, origin⟩ :: certified
  return certified.reverse

private def selectionRows {tree files} (certified : List (CertifiedChunk tree files)) : List SelectionRow :=
  certified.flatMap fun chunk =>
    let checked := chunk.origin.checked
    let members := checked.modules.toList.flatMap fun module =>
      module.spec.members.toList.zipIdx.filterMap fun (member, index) => do
        let [unit] := checked.index.getD member.binding.name [] | none
        guard (chunk.origin.taken.contains unit)
        return (⟨chunk.spec.chunk, chunk.file, module.canonicalPath.getD module.path, .member, index,
          unit, some member.binding.name, some (member.name.getD member.binding.name)⟩ : SelectionRow)
    members ++ checked.receipt.hits.filterMap fun hit => do
      guard (chunk.origin.taken.contains hit.ordinal)
      return ⟨chunk.spec.chunk, chunk.file, hit.target.owner, .sourceMatch, hit.target.selectorIndex,
        hit.ordinal, hit.binding, hit.target.names.map Prod.snd⟩

/-- Resolve authored selectors against the graph’s original ASTs.
The resulting placements stay in memory throughout the matching and move path. -/
def runAuthored (host : AuthoredSpec.HostSpec) (source : EntryFile)
    (destination : AuthoredDestination trial)
    (tree : AuthoredSpec.Tree) (chunkModules : List Resolved.ChunkModule)
    (standIns : Bool) (maxImportDepth : Option Nat) (renameMembers : Bool)
    (progress : IO.Ref RunProgress)
    (guarantees : ReportSink)
    (mode : AuthoredMode trial) : IO (AuthoredResult guarantees.toCheckContext trial) := do
  let { name, root, .. } := source
  let sources := declaredChunks tree
  -- First binding wins, as in ChunkModule.lookup.
  let bindings := chunkModules.foldr (fun c index => index.insert c.chunk c.module)
    ({} : Std.HashMap String String)
  let validate : IO (List String) := do
    -- Check the roster before resolution filters import priority to owners with claims.
    let loaded := Std.HashSet.ofList (tree.modules.toList.map fun m => (m.chunk, m.canonicalPath))
    for chunk in tree.config.chunks do
      for owner in chunk.importOrder.getD #[] do
        unless loaded.contains (chunk.id, owner) || chunk.mode.catchall == some owner do
          throw (IO.userError s!"{chunk.id}::{owner}: import_order names a missing selector module (.yaml)")
    unless bindings[tree.config.mainChunkId]? == some name do
      throw (IO.userError s!"main chunk {tree.config.mainChunkId} must bind the entry {name}")
    let boundSources ← sources.mapM fun chunk => do
      let some file := bindings[chunk]? | throw (IO.userError s!"chunk {chunk} has no file; add `chunks.{chunk}.file` or pass --chunk")
      pure file
    unless boundSources.Nodup do throw (IO.userError "multiple authored chunks are bound to the same module")
    return boundSources
  let load := do
    let prepare ← prepareAuthoredInput source host guarantees.deployment.profile
      renameMembers standIns guarantees.frameMap.isSome
    prepare (← validate)
  let cached {α : Type} (cache : IO.Ref (Option α)) (graph : α → SelectionInput)
      (start : SelectionInput → IO α) : IO α := do
    if let some input ← cache.get then
      let saved := graph input
      unless saved.name == name do
        throw (IO.userError s!"the graph was loaded with entry {saved.name}, not {name}")
      unless saved.host == host do
        throw (IO.userError "the graph was loaded under another `host` section; all trials on one graph must have the same")
      let _ ← validate
      return input
    let input ← start (← load)
    cache.set (some input)
    return input
  let select (input : SelectionInput) := selectChunks input tree sources bindings progress guarantees
  let layout {checking : Bool} (input : TrialInput) (destination : AuthoredDestination checking) :
      IO (AuthoredResult guarantees.toCheckContext checking) := do
    let certified ← select input.toSelectionInput
    -- The process ends soon after publication, so freeing the original graph is wasted time.
    unless checking do Runtime.forget input
    applyResolved input root destination tree certified chunkModules
      maxImportDepth renameMembers progress guarantees
  let dispatch {b : Bool} (action : AuthoredMode b) (destination : AuthoredDestination b) :
      IO (AuthoredResult guarantees.toCheckContext b) :=
    match action with
    | .publish => do layout (← (← load).startLink) destination
    | .trial cache => do layout (← cached cache TrialInput.toSelectionInput SelectionInput.startLink) destination
    | .selectors cache => do
      let input ← cached cache id pure
      return .selected (selectionRows (← select input))
  dispatch mode destination

end Debundle.Cli

end

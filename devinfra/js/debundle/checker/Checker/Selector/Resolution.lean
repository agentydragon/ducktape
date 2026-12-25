module

public import EsmSplit.CoreJS.Modules.LinkedInput
public import Checker.Selector.Output
public import Checker.Selector.Readback

public section

namespace Debundle.Checker.SelectorResolution

open AuthoredSpec Resolved SelectorReadback

/-- Direct name selectors, before candidate generation. A readable export
name is not the spelling to look up in the original lexical scope. -/
structure Pin where
  owner : String
  member : Member

def pins (modules : Array SelectorCandidates.ModuleSpec) : List Pin :=
  modules.toList.flatMap fun m =>
    m.spec.members.toList.map fun member => ⟨m.canonicalPath.getD m.path, member⟩

def Pin.binding (pin : Pin) := pin.member.binding.name
def Pin.readable (pin : Pin) := pin.member.name.getD pin.binding

def declaredNames (node : ESTree.TopLevel) : List String :=
  match node.item with
  | .import_ d => d.specifiers.toList.map Selector.Source.importName
  | item => Lower.topDefs item

/-- Read the split nodes used by the graph, independently of the candidate
index. Keep every occurrence: two declarations of a single var binding
do not identify a unique source unit. -/
def declarations (input : GraphInput) (file : String) : Std.HashMap String (List Nat) := Id.run do
  let some (source, _, _) := input.files.find? (·.1.name == file) | return {}
  let mut result : Std.HashMap String (List Nat) := {}
  for (node, i) in source.nodes.zipIdx do
    for name in declaredNames node do
      result := result.insert name (i :: result.getD name [])
  return result

def row (chunk : ChunkPlacement) (i : Nat) : Option (Nat × Option String) :=
  chunk.placement.ownership.units[i]?.map fun unit => (unit.ordinal, unit.owner)

def names (chunk : ChunkPlacement) (i : Nat) :=
  chunk.placement.members[i]?.getD []

private def pinOwner (chunk : ChunkPlacement) (index : Std.HashMap String (List Nat)) (pin : Pin) : Bool :=
  match index.getD pin.binding [] with
  | [i] => row chunk i == some (i, some pin.owner)
  | _ => false

def atRow (chunk : ChunkPlacement) (index : Std.HashMap String (List Nat)) (pin : Pin) : Bool :=
  match index.getD pin.binding [] with
  | [i] => row chunk i == some (i, some pin.owner) && (names chunk i).contains (pin.binding, pin.readable)
  | _ => false

open SelectorOutput

/-- Count targets, not modules: one module may mix direct and structural
selectors, or consist solely of anonymous statement claims. -/
def targets (modules : Array SelectorCandidates.ModuleSpec) : List MatchTarget :=
  modules.toList.flatMap fun m =>
    let owner := m.canonicalPath.getD m.path
    m.spec.sourceMatches.toList.zipIdx.flatMap fun (pattern, i) =>
      match pattern.kind with
      | .claimStatement .. => [⟨owner, i, pattern.matchSource, none⟩]
      | .bindings bs => bs.toArray.toList.map fun b =>
        let pair := match b with
          | .local n => (n, n)
          | .detailed n alias => (n, alias.getD n)
        ⟨owner, i, pattern.matchSource, some pair⟩

private def hitOwner (chunk : ChunkPlacement) (hit : Matched) : Bool :=
  row chunk hit.ordinal == some (hit.ordinal, some hit.target.owner)

def placed (chunk : ChunkPlacement) (hit : Matched) : Bool :=
  hitOwner chunk hit &&
    match hit.target.names with
    | none => true
    | some (_, alias) => hit.binding.any fun n => (names chunk hit.ordinal).contains (n, alias)

/-- Inspect the graph's actual split node, independently of selector placement. -/
def sourceNode (input : GraphInput) (file : String) (ordinal : Nat) : Option ESTree.TopLevel := do
  let (source, _, _) ← input.files.find? (·.1.name == file)
  source.nodes[ordinal]?

def witnesses (hit : Matched) (node : ESTree.TopLevel) : Bool :=
  match hit.target.names, hit.binding with
  | some _, some binding => (declaredNames node).contains binding
  | none, none => Selector.Source.isAnonymousStatement node
  | _, _ => false

def witnessed (input : GraphInput) (file : String) (hit : Matched) :=
  (sourceNode input file hit.ordinal).any (witnesses hit)

def graphSource (input : GraphInput) (file : String) : Option String :=
  (input.files.find? (·.1.name == file)).map (·.1.source)

/-- Use the graph's split ordinals and the original decisions, before exclusions
or retries. A packed declaration may contain both claimed and unclaimed units. -/
def claimed (index : Std.HashMap String (List Nat)) (direct : List Pin) (hits : List Matched) :
    Std.HashSet Nat :=
  Std.HashSet.ofList (hits.map (·.ordinal) ++ direct.flatMap fun pin => index.getD pin.binding [])

/-- Expand only from named selectors that already resolved. A private function
belongs to an enabled owner once every other unit reading it belongs to that
owner. A shared, exported, reassigned or multiply declared helper stays out.
Self-recursion is harmless; mutually dependent unclaimed groups stay put. -/
private def addHelpers (files : GraphInput) (file : String) (specs : Array SelectorCandidates.ModuleSpec)
    (hits : List Matched) (index : Std.HashMap String (List Nat)) (taken : Std.HashSet Nat) :
    Option SelectorCandidates.ExtraPins := Id.run do
  unless specs.any (·.spec.privateHelpers) do return none
  let some (source, _, _) := files.files.find? (·.1.name == file) | return none
  let direct := pins specs
  let mut owned : Std.HashMap Nat String := {}
  for pin in direct do
    if let [i] := index.getD pin.binding [] then owned := owned.insert i pin.owner
  for h in hits do
    if h.binding.isSome then owned := owned.insert h.ordinal h.target.owner
  let mut readers : Std.HashMap String (List Nat) := {}
  let mut blocked : Std.HashSet String := {}
  let mut candidates := #[]
  for (node, i) in source.nodes.zipIdx do
    let facts := Lower.analyzeTop node.item
    for name in facts.rawEager ++ facts.rawLazy do
      -- Nodes arrive in source order, so duplicate reads by this unit
      -- (including both eager and lazy uses) are contiguous per name.
      let uses := readers.getD name []
      if uses.head? != some i then readers := readers.insert name (i :: uses)
    for name in Lower.exportedBindings node.item ++ facts.assignedEager.toList ++ facts.assignedLazy.toList do
      blocked := blocked.insert name
    if facts.hoisted && !taken.contains i then
      if let [name] := facts.defs then
        if index.getD name [] == [i] then candidates := candidates.push (i, name)
  let enabled := Std.HashSet.ofList <| specs.toList.filterMap fun m =>
    if m.spec.privateHelpers then some (m.canonicalPath.getD m.path) else none
  -- A reader outside the queue keeps its provider pending. Conflicting
  -- owners disqualify a provider as soon as the second owner arrives.
  let mut pending : Std.HashMap Nat (Nat × Option String) := {}
  let mut providers : Std.HashMap Nat (List Nat) := {}
  for (i, name) in candidates do
    if blocked.contains name then continue
    let uses := (readers.getD name []).filter (· != i)
    pending := pending.insert i (uses.length, none)
    for reader in uses do
      providers := providers.insert reader (i :: providers.getD reader [])
  let mut queue := #[]
  for i in [:source.nodes.size] do
    if let some owner := owned[i]? then
      if enabled.contains owner then queue := queue.push (i, owner)
  -- Each anchor enters once and each helper can reach zero only once.
  for cursor in [:source.nodes.size] do
    let some (reader, owner) := queue[cursor]? | break
    for i in providers.getD reader [] do
      let some (count, prior) := pending[i]? | continue
      if prior.any (· != owner) then
        pending := pending.erase i
      else if count == 1 then
        pending := pending.erase i
        owned := owned.insert i owner
        queue := queue.push (i, owner)
      else
        pending := pending.insert i (count - 1, some owner)
  -- Pin order is source order, independent of discovery depth.
  let mut extra : Std.HashMap String (List Member) := {}
  for (i, name) in candidates do
    let some owner := owned[i]? | continue
    let member : Member := { name := none, binding := { name, kind := some .function_declaration } }
    extra := extra.insert owner (member :: extra.getD owner [])
  if extra.isEmpty then return none
  return some extra

/-- Resolve public names against the original chunk's decoded ESM interface.
The local spelling goes through the ordinary pin and coverage checks. -/
private def exportPins (files : GraphInput) (file : String) (input : SelectorCandidates.ChunkProgram) :
    Except SelectorRefusal (Array SelectorCandidates.ModuleSpec) := do
  let found := files.files.find? (·.1.name == file)
  unless input.modules.any (·.spec.members.any (·.binding.byExport)) do
    -- Without export pins, let ordinary selectors reach the source identity check.
    let exports := (found.map (·.2.1.exports)).getD []
    return input.modules.map fun m => { m with sourceExports := exports }
  let some (_, source, _) := found | throw { reason := s!"missing source chunk {file}" }
  let mut bindings : Std.HashMap String String := {}
  for (pub, binding) in source.exports do
    if bindings.contains pub then throw { reason := s!"{file}: duplicate public export {repr pub}" }
    bindings := bindings.insert pub binding
  input.modules.mapM fun m => do
    let members ← m.spec.members.mapM fun member => do
      unless member.binding.byExport do return member
      let pub := member.binding.name
      let some binding := bindings[pub]? |
        throw { reason := s!"{input.chunk}::{m.path}: missing public export {repr pub}" }
      return { name := some (member.name.getD pub), binding := { name := binding } }
    return { m with spec := { m.spec with members }, sourceExports := source.exports }

abbrev Stage := Array SelectorCandidates.ModuleSpec × Placement × Receipt

private def originalStage (files : GraphInput) (file : String) (input : SelectorCandidates.ChunkProgram) :
    Except SelectorRefusal (Stage × SelectorOutput.Prepared) := do
  let modules ← exportPins files file input
  let prepared ← (SelectorOutput.prepare {input with modules}).mapError fun reason => { reason }
  let (placement, receipt) ← resolvePrepared prepared
  return ((modules, placement, receipt), prepared)

/-- The resolver's first decisions, before adding any private helper pins. -/
def originalClaims (files : GraphInput) (file : String) (input : SelectorCandidates.ChunkProgram) :
    Except SelectorRefusal (Std.HashSet Nat) := do
  let result ← originalStage files file input
  return claimed (declarations files file) (pins result.1.1) result.1.2.2.hits

def resolveStages (files : GraphInput) (file : String) (input : SelectorCandidates.ChunkProgram) :
    Except SelectorRefusal (Stage × {v // originalClaims files file input = .ok v}) := do
  let base ← (match eq : originalStage files file input with
    | .error why => .error why
    | .ok v => Except.ok (α := {v // originalStage files file input = .ok v}) ⟨v, eq⟩)
  let authored := base.val.1.1
  let placement := base.val.1.2.1
  let receipt := base.val.1.2.2
  let prepared := base.val.2
  let index := declarations files file
  let taken := claimed index (pins authored) receipt.hits
  let saved : {v // originalClaims files file input = .ok v} :=
    ⟨taken, by
      unfold originalClaims
      rw [base.property]
      rfl⟩
  let some extra := addHelpers files file authored receipt.hits index taken |
    return ((authored, placement, receipt), saved)
  let modules := SelectorCandidates.withPins authored extra
  let (expanded, finalReceipt) ← resolvePrepared prepared extra
  let positions := fun (r : Receipt) => r.hits.map fun h => (h.target, h.ordinal, h.binding)
  unless positions receipt == positions finalReceipt do
    throw { reason := "private helpers changed an authored selector" }
  return ((modules, expanded, finalReceipt), saved)

def executable (input : GraphInput) (file : String) : List Nat :=
  match input.files.find? (·.1.name == file) with
  | none => []
  | some (source, _, _) => (CoreJS.LinkedInput.executableSlots source.nodes).toList

def unclaimed (input : GraphInput) (file : String) (index : Std.HashMap String (List Nat))
    (direct : List Pin) (hits : List Matched) : List Nat :=
  let taken := claimed index direct hits
  (executable input file).filter fun i => !taken.contains i

/-- Where each earlier catchall run ends, from the authored claims rather than
the resolved placement. -/
def residualBounds (input : GraphInput) (file : String) (mode : UnassignedMode)
    (index : Std.HashMap String (List Nat)) (direct : List Pin) (hits : List Matched) :
    Except String (List (Nat × String)) :=
  mode.bounds fun owner =>
    let units := hits.filterMap (fun hit => if hit.target.owner == owner then some hit.ordinal else none) ++
      direct.flatMap fun pin => if pin.owner == owner then index.getD pin.binding [] else []
    (units.filter fun i => (sourceNode input file i).any SelectorOutput.runsInPlace).min?

def routed (chunk : ChunkPlacement) (target : Option String) (i : Nat) : Bool :=
  row chunk i == some (i, target) && (names chunk i).isEmpty

structure MemberClaim where
  ordinal : Nat
  binding : String
  readable : String
  deriving DecidableEq, Ord, Hashable

/-- A destructuring unit can declare several bindings. Each readable name
needs its own pin or named match at that ordinal. Anonymous matches add none. -/
def requestedMembers (index : Std.HashMap String (List Nat)) (direct : List Pin) (hits : List Matched) :
    List MemberClaim :=
  (direct.flatMap fun pin => (index.getD pin.binding []).map (⟨·, pin.binding, pin.readable⟩)) ++
    hits.filterMap fun hit => match hit.binding, hit.target.names with
      | some binding, some (_, readable) => some ⟨hit.ordinal, binding, readable⟩
      | _, _ => none

def placedMembers (chunk : ChunkPlacement) : List MemberClaim :=
  chunk.placement.members.toList.zipIdx.flatMap fun (members, i) =>
    members.map fun (binding, readable) => ⟨i, binding, readable⟩

private theorem mem_placedMembers {chunk : ChunkPlacement} {i : Nat} {binding readable : String} :
    (⟨i, binding, readable⟩ : MemberClaim) ∈ placedMembers chunk ↔ (binding, readable) ∈ names chunk i := by
  simp [placedMembers, List.mem_zipIdx_iff_getElem?, names]
  constructor
  · rintro ⟨pairs, _, row, _, _, mem, rfl, rfl, rfl⟩
    simpa [row] using mem
  · cases row : chunk.placement.members[i]? with
    | none => simp
    | some pairs => exact fun mem => ⟨pairs, i, row, binding, readable, mem, rfl, rfl, rfl⟩

/-- Exact membership supplies both inclusion checks. Only the owner and the
source witness need to be checked separately for each selector. -/
private theorem inclusions {chunk : ChunkPlacement} {index : Std.HashMap String (List Nat)}
    {direct : List Pin} {hits : List Matched} {input : GraphInput}
    (owners : direct.all (pinOwner chunk index) = true)
    (rows : hits.all (hitOwner chunk) = true)
    (observed : hits.all (witnessed input chunk.file) = true)
    (members : (placedMembers chunk).Perm (requestedMembers index direct hits)) :
    direct.all (atRow chunk index) = true ∧ hits.all (placed chunk) = true := by
  have present {i binding readable} (h : ⟨i, binding, readable⟩ ∈ requestedMembers index direct hits) :
      (names chunk i).contains (binding, readable) = true := by
    simpa using mem_placedMembers.mp (members.mem_iff.mpr h)
  constructor
  · refine List.all_eq_true.mpr fun pin hp => ?_
    have owner := List.all_eq_true.mp owners pin hp
    unfold pinOwner at owner
    split at owner
    · rename_i i hi
      simp only [atRow, hi, owner, Bool.true_and]
      exact present (List.mem_append.mpr (.inl (List.mem_flatMap.mpr ⟨pin, hp, by simp [hi]⟩)))
    · contradiction
  · refine List.all_eq_true.mpr fun hit hh => ?_
    simp only [placed, List.all_eq_true.mp rows hit hh, Bool.true_and]
    cases named : hit.target.names with
    | none => rfl
    | some pair =>
      cases bound : hit.binding with
      | none =>
        have valid := List.all_eq_true.mp observed hit hh
        cases node : sourceNode input chunk.file hit.ordinal <;>
          simp [witnessed, node, witnesses, bound, named] at valid
      | some binding =>
        exact present (List.mem_append.mpr (.inr (List.mem_filterMap.mpr ⟨hit, hh, by simp [named, bound]⟩)))

private def stalePin (chunk : ChunkPlacement) (pin : Pin) (i : Nat) :=
  s!"{chunk.chunk}::{pin.owner}: binding {pin.binding} has stale resolved ownership or alias at source ordinal {i}"

/-- Compare sorted copies once, including multiplicities. The permutation
is a proof, so no pairwise search runs on the successful path. -/
private def checkMembers (chunk : ChunkPlacement) (index : Std.HashMap String (List Nat))
    (direct : List Pin) (hits : List Matched) :
    Except String (PLift ((placedMembers chunk).Perm (requestedMembers index direct hits))) := do
  let actual := placedMembers chunk
  let expected := requestedMembers index direct hits
  let le := fun (a b : MemberClaim) => compare a b != .gt
  if same : actual.mergeSort le = expected.mergeSort le then
    return ⟨by
      refine (List.mergeSort_perm actual le).symm.trans ?_
      rw [same]
      exact List.mergeSort_perm expected le⟩
  -- Diagnose missing aliases only on failure. Avoid a scan of the same row per pin.
  let present := Std.HashSet.ofList actual
  if let some missing := expected.find? (fun m => !present.contains m) then
    if let some pin := direct.find? (fun p => p.binding == missing.binding && p.readable == missing.readable) then
      throw (stalePin chunk pin missing.ordinal)
    throw s!"{chunk.chunk}: resolved ownership or alias differs from structural decisions"
  throw s!"{chunk.chunk}: resolved members differ from authored bindings and aliases"

structure Checked (input : GraphInput) where
  chunk : ChunkPlacement
  modules : Array SelectorCandidates.ModuleSpec
  receipt : Receipt
  origin : receipt.chunkId = chunk.chunk ∧ receipt.source = graphSource input chunk.file
  complete : receipt.hits.map (·.target) = targets modules
  structural : receipt.hits.all (placed chunk) = true
  observed : receipt.hits.all (witnessed input chunk.file) = true
  index : Std.HashMap String (List Nat)
  indexed : index = declarations input chunk.file
  checked : (pins modules).all (atRow chunk index) = true
  remaining : List Nat
  computed : remaining = unclaimed input chunk.file index (pins modules) receipt.hits
  bounds : List (Nat × String)
  bounded : residualBounds input chunk.file receipt.mode index (pins modules) receipt.hits = .ok bounds
  assigned : remaining.all (fun i => routed chunk (receipt.mode.route bounds i) i) = true
  members : (placedMembers chunk).Perm (requestedMembers index (pins modules) receipt.hits)

/-- The catchall targets that receive units. -/
def Checked.residualOwners {input : GraphInput} (source : Checked input) : List String :=
  (source.remaining.filterMap (source.receipt.mode.route source.bounds)).eraseDups

/-- Run at the authored boundary, including for an excluded or refused owner.
The resolver cannot redirect a name by changing both the rows and the log. -/
def certify (input : GraphInput) (modules : Array SelectorCandidates.ModuleSpec) (chunk : ChunkPlacement)
    (receipt : Receipt) : Except String (Checked input) := do
  let .isTrue origin := (inferInstance : Decidable
    (receipt.chunkId = chunk.chunk ∧ receipt.source = graphSource input chunk.file)) |
    throw s!"{chunk.chunk}: selector decisions belong to another source"
  let hits := receipt.hits
  let index := declarations input chunk.file
  let direct := pins modules
  if h : direct.all (pinOwner chunk index) = true then
    if complete : hits.map (·.target) = targets modules then
      if placedAll : hits.all (hitOwner chunk) = true then
        if observed : hits.all (witnessed input chunk.file) = true then
          let remaining := unclaimed input chunk.file index direct hits
          if let i :: _ := remaining then
            let unsupported := fun (kind : String) =>
              s!"{chunk.chunk}: {kind} is unsupported for unclaimed executable unit {i}; claim all units or use inline_in_entry"
            match receipt.mode with
            | .perAtomicGroup => throw (unsupported "per_atomic_group")
            | .coarseAtomicGroups _ => throw (unsupported "coarse_atomic_groups")
            | _ => pure ()
          let ⟨bounds, bounded⟩ ← (match eq : residualBounds input chunk.file receipt.mode index direct hits with
            | .error why => .error s!"{chunk.chunk}: {why}"
            | .ok v => Except.ok (α := {v // residualBounds input chunk.file receipt.mode index direct hits = .ok v}) ⟨v, eq⟩)
          if assigned : remaining.all (fun i => routed chunk (receipt.mode.route bounds i) i) = true then
            let ⟨members⟩ ← checkMembers chunk index direct hits
            have valid := inclusions h placedAll observed members
            return ⟨chunk, modules, receipt, origin, complete, valid.2, observed, index, rfl, valid.1,
              remaining, rfl, bounds, bounded, assigned, members⟩
          let some i := remaining.find? (fun i => !routed chunk (receipt.mode.route bounds i) i)
            | throw s!"{chunk.chunk}: invalid unclaimed unit"
          let target := (receipt.mode.route bounds i).getD "the entry"
          throw s!"{chunk.chunk}: unclaimed executable unit {i} must stay in {target} without an alias"
        throw s!"{chunk.chunk}: structural decision lacks a matching source node"
      throw s!"{chunk.chunk}: resolved ownership or alias differs from structural decisions"
    throw s!"{chunk.chunk}: structural decisions differ from authored targets"
  let some pin := direct.find? (fun pin => !pinOwner chunk index pin) | throw "invalid direct selector"
  let where_ := s!"{chunk.chunk}::{pin.owner}: binding {pin.binding}"
  match index.getD pin.binding [] with
  | [] => throw s!"{where_} has no declaration"
  | [i] => throw (stalePin chunk pin i)
  | _ => throw s!"{where_} has multiple source declarations; a name pin needs one ordinal"

/-- The saved set and the certified final rows come from one run on this spec. -/
structure WithOrigins (files : GraphInput) (file : String) (spec : SelectorCandidates.ChunkProgram) where
  checked : Checked files
  taken : Std.HashSet Nat
  original : originalClaims files file spec = .ok taken
  finished : ∃ stage : Stage, resolveStages files file spec = .ok (stage, ⟨taken, original⟩) ∧
    certify files stage.1 ⟨spec.chunk, file, stage.2.1⟩ stage.2.2 = .ok checked

/-- Preserve resolver diagnostics for the CLI; certification itself has only a reason. -/
def certifyWithOriginsDetailed (files : GraphInput) (file : String) (spec : SelectorCandidates.ChunkProgram) :
    Except SelectorRefusal (WithOrigins files file spec) := do
  match h : resolveStages files file spec with
  | .error why => throw why
  | .ok (stage, taken) =>
    match c : certify files stage.1 ⟨spec.chunk, file, stage.2.1⟩ stage.2.2 with
    | .error reason => throw { reason }
    | .ok checked =>
      return ⟨checked, taken.val, taken.property, ⟨stage, h, c⟩⟩

def certifyWithOrigins (files : GraphInput) (file : String) (spec : SelectorCandidates.ChunkProgram) :
    Except String (WithOrigins files file spec) :=
  (certifyWithOriginsDetailed files file spec).mapError (·.reason)

variable {input : GraphInput}

theorem Checked.remaining_iff (source : Checked input) {i : Nat} :
    i ∈ source.remaining ↔ i ∈ executable input source.chunk.file ∧
      (claimed (declarations input source.chunk.file) (pins source.modules) source.receipt.hits).contains i = false := by
  rw [source.computed, source.indexed]
  simp [unclaimed]

/-- Before exclusions or retries, every unclaimed executable unit has the
configured target for its position or stays in the entry (`none`), with no alias.
Explicit claims are covered by `binding` and `matched` even on the catchall. -/
theorem Checked.residual (source : Checked input) {i : Nat}
    (slot : i ∈ executable input source.chunk.file)
    (free : (claimed (declarations input source.chunk.file) (pins source.modules)
      source.receipt.hits).contains i = false) :
    i ∈ source.remaining ∧ row source.chunk i = some (i, source.receipt.mode.route source.bounds i) ∧
      names source.chunk i = [] := by
  have mem := source.remaining_iff.mpr ⟨slot, free⟩
  have ok := List.all_eq_true.mp source.assigned i mem
  exact ⟨mem, by simpa [routed] using ok⟩

theorem Checked.matched (source : Checked input) {target : MatchTarget} (wanted : target ∈ targets source.modules) :
    ∃ hit ∈ source.receipt.hits, hit.target = target ∧ placed source.chunk hit = true := by
  rw [← source.complete] at wanted
  obtain ⟨hit, mem, eq⟩ := List.mem_map.mp wanted
  exact ⟨hit, mem, eq, List.all_eq_true.mp source.structural hit mem⟩

theorem Checked.witness (source : Checked input) {hit : Matched} (mem : hit ∈ source.receipt.hits) :
    ∃ node, sourceNode input source.chunk.file hit.ordinal = some node ∧ witnesses hit node = true := by
  have ok := List.all_eq_true.mp source.observed hit mem
  unfold witnessed at ok
  cases eq : sourceNode input source.chunk.file hit.ordinal with
  | none => simp [eq] at ok
  | some node => exact ⟨node, rfl, by simpa [eq] using ok⟩

/-- An authored anonymous claim has a real statement at the owned ordinal,
even when the same owner also requested named declarations. -/
theorem Checked.anonymousStatement (source : Checked input) {target : MatchTarget}
    (wanted : target ∈ targets source.modules) (unnamed : target.names = none) :
    ∃ hit ∈ source.receipt.hits, hit.target = target ∧ hit.binding = none ∧
      row source.chunk hit.ordinal = some (hit.ordinal, some target.owner) ∧
      ∃ node, sourceNode input source.chunk.file hit.ordinal = some node ∧
        Selector.Source.isAnonymousStatement node = true := by
  obtain ⟨hit, mem, same, owned⟩ := source.matched wanted
  obtain ⟨node, found, valid⟩ := source.witness mem
  cases binding : hit.binding with
  | some _ => simp [witnesses, same, unnamed, binding] at valid
  | none =>
    exact ⟨hit, mem, same, binding, by simpa [placed, hitOwner, same, unnamed] using owned,
      node, found, by simpa [witnesses, same, unnamed, binding] using valid⟩

theorem Checked.binding (source : Checked input) (pin : Pin) (direct : pin ∈ pins source.modules) :
    ∃ i, (declarations input source.chunk.file).getD pin.binding [] = [i] ∧
      row source.chunk i = some (i, some pin.owner) ∧
      (pin.binding, pin.readable) ∈ names source.chunk i := by
  have ok := List.all_eq_true.mp source.checked pin direct
  unfold atRow at ok
  rw [← source.indexed]
  split at ok
  · rename_i i h
    exact ⟨i, h, by simpa using ok⟩
  · contradiction

/-- Conversely, every member on a resolved row comes from an authored pin
or a named structural decision for that exact source binding. -/
theorem Checked.authorized (source : Checked input) {i : Nat} {binding readable : String}
    (mem : (binding, readable) ∈ names source.chunk i) :
    (∃ pin ∈ pins source.modules, (declarations input source.chunk.file).getD pin.binding [] = [i] ∧
      pin.binding = binding ∧ pin.readable = readable) ∨
    (∃ hit ∈ source.receipt.hits, hit.target ∈ targets source.modules ∧
      hit.ordinal = i ∧ hit.binding = some binding ∧
      ∃ localName, hit.target.names = some (localName, readable)) := by
  have requested := source.members.mem_iff.mp (mem_placedMembers.mpr mem)
  rw [source.indexed] at requested
  rcases List.mem_append.mp requested with direct | structural
  · obtain ⟨pin, present, here⟩ := List.mem_flatMap.mp direct
    obtain ⟨j, unique, _⟩ := source.binding pin present
    simp [unique] at here
    exact .inl ⟨pin, present, here.1 ▸ unique, here.2.1.symm, here.2.2.symm⟩
  · obtain ⟨hit, present, here⟩ := List.mem_filterMap.mp structural
    have authored : hit.target ∈ targets source.modules := by
      rw [← source.complete]
      exact List.mem_map.mpr ⟨hit, present, rfl⟩
    split at here
    · rename_i name localName alias bound named
      simp at here
      exact .inr ⟨hit, present, authored, here.1, here.2.1 ▸ bound, localName, here.2.2 ▸ named⟩
    · contradiction

/-- A refused or excluded owner has no selected move. A retained one must
carry the exact declaration into its own target, including its alias. -/
def carries (source : Checked input) (pin : Pin) (move : Move) : Bool :=
  if move.chunk == source.chunk.chunk && move.owner == pin.owner then
    match source.index.getD pin.binding [] with
    | [i] => move.operation.source == source.chunk.file &&
        move.operation.target == moduleTarget source.chunk.file source.chunk.chunk pin.owner &&
        move.operation.units.contains i &&
        ((move.members.lookup i).getD []).contains (pin.binding, pin.readable)
    | _ => false
  else true

def retained (sources : List (Checked input)) (moves : List Move) : Bool :=
  sources.all fun source => (pins source.modules).all fun pin => moves.all (carries source pin)

variable {initial : GraphState} {existing : List String}
  {facts : Facts} {claims : RenameClaims}

structure Published (sources : List (Checked input)) (run : Selection initial existing)
    (edits : Names run.state facts claims) (actual : Except String CoreJS.Program) : Prop where
  graph : SelectorReadback.Published input (sources.map (·.chunk)) run edits actual
  accepted : retained sources run.moves = true

theorem published {ps entry actual} {sources : List (Checked input)}
    (initialized : GraphState.init ps entry input = .ok initial)
    (run : Selection initial existing) (edits : Names run.state facts claims)
    (agree : Agrees (sources.map (·.chunk)) run.moves (operations run.steps.toList) edits.state)
    (kept : retained (input := input) sources run.moves = true)
    (read : actual = .ok edits.state.checked.program) :
    Published sources run edits actual :=
  ⟨SelectorReadback.published initialized run edits agree read, kept⟩

/-- Join a direct authored name to the requested and published selection
at one original ordinal, even if another declaration has the same value. -/
theorem Published.selected {sources : List (Checked input)} {run : Selection initial existing}
    {edits : Names run.state facts claims} {actual}
    (proof : Published sources run edits actual)
    {source : Checked input} (present : source ∈ sources)
    {pin : Pin} (direct : pin ∈ pins source.modules)
    {move : Move} (accepted : move ∈ run.moves)
    (chunk : move.chunk = source.chunk.chunk) (owner : move.owner = pin.owner) :
    ∃ i, (declarations input source.chunk.file).getD pin.binding [] = [i] ∧
      row source.chunk i = some (i, some pin.owner) ∧
      (pin.binding, pin.readable) ∈ names source.chunk i ∧
      move.operation.source = source.chunk.file ∧
      move.operation.target = moduleTarget source.chunk.file source.chunk.chunk pin.owner ∧
      i ∈ move.operation.units ∧
      (pin.binding, pin.readable) ∈ (move.members.lookup i).getD [] ∧
      requested (sources.map (·.chunk)) run.moves =
        .ok ((run.moves.map (·.operation)).map PlacementIntent.selection) ∧
      PlacementIntent.Verified initial.before input.widths (run.moves.map (·.operation)) actual := by
  obtain ⟨i, unique, placed, named⟩ := source.binding pin direct
  have carriesMove := List.all_eq_true.mp (List.all_eq_true.mp
    (List.all_eq_true.mp proof.accepted source present) pin direct) move accepted
  simp [carries, chunk, owner, source.indexed, unique] at carriesMove
  exact ⟨i, unique, placed, named, carriesMove.1.1.1, carriesMove.1.1.2, carriesMove.1.2,
    carriesMove.2, proof.graph.exactSelections.rows, proof.graph.selected⟩

end Debundle.Checker.SelectorResolution

end

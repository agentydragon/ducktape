module

public import Operations.SelectorResolution

@[expose] public section

namespace EsmSplit.Approaches.Operations.NamedSlices

/-- Physical selection in a single source chunk, retaining the logical owner
and the original split-node ordinals in their execution order. -/
structure Slice where
  logicalOwner : String
  physicalOwner : String
  units : List Nat
  deriving BEq, Repr, DecidableEq

open SelectorResolution

variable {files : GraphInput} {file : String} {spec : SelectorCandidates.ChunkProgram}

/-- Executable ordinals in source order. Keep inline rows: they separate runs. -/
def stream (c : SelectorResolution.Checked files) : List (Nat × Option String) :=
  (executable files c.chunk.file).map fun i => (i, (row c.chunk i).bind Prod.snd)

def owned (c : SelectorResolution.Checked files) : List (Nat × String) :=
  (stream c).filterMap fun (i, owner) => owner.map (i, ·)

def assigned (slices : List Slice) : List (Nat × String) :=
  slices.flatMap fun s => s.units.map (·, s.logicalOwner)

/-- Label every executable row by the start of its uninterrupted owner run.
Non-executable syntax between two rows is immaterial. -/
def starts (c : SelectorResolution.Checked files) : Std.HashMap Nat Nat := Id.run do
  let mut table := ∅
  let mut prev := none
  let mut first := 0
  for (i, owner) in stream c do
    if prev != some owner then first := i
    table := table.insert i first
    prev := some owner
  return table

/-- Evidence comes from final named pins at unique ordinals, independently of
the candidate's labels. The original claims set excludes authored pins/hits. -/
def added (o : WithOrigins files file spec) : Std.HashSet (Nat × String) :=
  Std.HashSet.ofList ((pins o.checked.modules).filterMap fun p =>
    match o.checked.index.getD p.binding [] with
    | [i] => if o.taken.contains i then none else some (i, p.owner)
    | _ => none)

def routesOK (o : WithOrigins files file spec) (enabled : List String) (slices : List Slice) : Bool := Id.run do
  let c := o.checked
  let exec := executable files c.chunk.file
  unless exec.all (fun i => ((row c.chunk i).map Prod.fst) == some i) do return false
  let named := c.modules.toList.filterMap fun m =>
    if m.spec.privateHelpers then some (m.canonicalPath.getD m.path) else none
  let enabledSet := Std.HashSet.ofList enabled
  unless enabledSet.size == enabled.length && enabled.all (fun k => named.contains k && some k != c.receipt.mode.catchall) do return false
  -- Reserve all authored keys, including empty/import-only owners.
  let reserved := Std.HashSet.ofList (c.chunk.placement.ownership.owners ++
    c.modules.toList.flatMap (fun m => [m.path, m.canonicalPath.getD m.path]) ++ c.receipt.mode.catchall.toList)
  let groups := starts c
  let helpers := added o
  let interval := c.receipt.mode.intervalCatchall
  unless c.chunk.intervalCatchall == interval do return false
  if let some k := interval then
    let rows := (owned c).filterMap fun (i, owner) => if owner == k then some i else none
    let expected := (SelectorReadback.residualRuns k c.remaining).toList.map fun (p, is) => (p, is.toList)
    let given := (slices.filter (fun s => s.logicalOwner == k)).map fun s => (s.physicalOwner, s.units)
    unless rows == c.remaining && given == expected do return false
  let mut names : Std.HashSet String := ∅
  let mut primary : Std.HashSet String := ∅
  let mut previous : Option Nat := none
  for s in slices do
    let head :: tail := s.units | return false
    unless (previous.all (· < head)) && ((head :: tail).zip tail).all (fun (a, b) => a < b) do return false
    previous := some head
    let logical := s.logicalOwner
    let physical := s.physicalOwner
    if names.contains physical || !safeModulePath (Resolved.moduleTarget file spec.chunk physical) then return false
    names := names.insert physical
    if logical != physical && reserved.contains physical then return false
    if some logical == interval then continue
    if enabledSet.contains logical then
      unless s.units.all (fun i => groups[i]? == some head) do return false
      if physical == logical then
        unless s.units.any o.taken.contains do return false
        primary := primary.insert logical
      else
        unless physical == s!"{logical}-part-{head}" && s.units.all (fun i => helpers.contains (i, logical)) do
          return false
    else if physical != logical then return false
  return enabled.all primary.contains

/-- Dropping the physical part name recovers all and only the resolved
executable owner rows, including multiplicity. The route law separately
checks canonical protected rows, helper identity, and file boundaries. -/
structure Valid (origin : WithOrigins files file spec) (enabled : List String) (slices : List Slice) : Prop where
  complete : (assigned slices).Perm (owned origin.checked)
  routes : routesOK origin enabled slices = true

def check (origin : WithOrigins files file spec) (enabled : List String) (slices : List Slice) :
    Except String (PLift (Valid origin enabled slices)) := do
  let byOrdinal := fun (a b : Nat × String) => decide (a.1 ≤ b.1)
  let given := assigned slices
  let expected := owned origin.checked
  let .isTrue exactRows := (inferInstance : Decidable (given.mergeSort byOrdinal = expected.mergeSort byOrdinal)) |
    throw "selector slices: missing, duplicate, or reassigned owner row"
  let .isTrue legal := (inferInstance : Decidable (routesOK origin enabled slices = true)) |
    throw "selector slices: invalid owner, helper, or physical run"
  return ⟨⟨(List.mergeSort_perm given byOrdinal).symm.trans (by rw [exactRows]; exact List.mergeSort_perm expected byOrdinal),
    legal⟩⟩

end EsmSplit.Approaches.Operations.NamedSlices

end

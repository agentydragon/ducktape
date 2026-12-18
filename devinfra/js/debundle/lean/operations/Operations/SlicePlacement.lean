module

public import Operations.NamedSlices
public import Operations.SelectorRealization

public section

namespace EsmSplit.Approaches.Operations.NamedSlices

open CoreJS ModuleFiles Resolved SelectorReadback SelectorCoverage SelectorRealization

variable {files : GraphInput} {file : String} {spec : SelectorCandidates.ChunkProgram}

/-- Re-key only the newly inferred pins. Interval catchalls retain their logical
rows: conversion and readback already expand them independently. -/
def physical (old : SelectorResolution.Checked files) (slices : List Slice) :
    Except String (SelectorResolution.Checked files) := do
  let rows := old.chunk.placement.ownership
  let mut units := rows.units
  let mut owners := []
  let mut modules := old.modules
  for s in slices do
    if s.logicalOwner == s.physicalOwner then
      owners := s.physicalOwner :: owners
      continue
    if old.chunk.intervalCatchall == some s.logicalOwner then continue
    owners := s.physicalOwner :: owners
    for i in s.units do units := units.set! i ⟨i, some s.physicalOwner⟩
    let some k := modules.findIdx? (fun m => m.canonicalPath.getD m.path == s.logicalOwner)
      | throw s!"unknown logical owner {s.logicalOwner}"
    let m := modules[k]!
    let (moved, retained) := m.spec.members.partition fun p =>
      match old.index.getD p.binding.name [] with
      | [i] => s.units.contains i
      | _ => false
    modules := modules.set! k { m with spec := { m.spec with members := retained } }
    modules := modules.push { path := s.physicalOwner, spec := { members := moved } }
  let ownership := { rows with units, owners := owners.reverse }
  let chunk := { old.chunk with placement := { old.chunk.placement with ownership } }
  SelectorResolution.certify files modules chunk old.receipt

/-- A physical request keeps the checked logical assignment that authorized it. -/
structure Routed (files : GraphInput) where
  /-- Annotation names belong to the logical module, before its pins are partitioned. -/
  logical : SelectorResolution.Checked files
  checked : SelectorResolution.Checked files
  slices : Option (List Slice)
  authorized : ∀ ss, slices = some ss →
    ∃ file spec, ∃ origin : SelectorResolution.WithOrigins files file spec, ∃ enabled,
      logical = origin.checked ∧ Valid origin enabled ss ∧ physical logical ss = .ok checked

def Routed.plain (checked : SelectorResolution.Checked files) : Routed files :=
  ⟨checked, checked, none, by simp⟩

/-- Once a plan has been selected, refuse any invalid route instead of falling
back to the original layout. -/
def projectSlices (origin : SelectorResolution.WithOrigins files file spec) (enabled : List String)
    (slices : List Slice) : Except String (Routed files) := do
  let ⟨valid⟩ ← check origin enabled slices
  match h : physical origin.checked slices with
  | .error why => throw why
  | .ok checked =>
    return ⟨origin.checked, checked, some slices, by
      intro ss same
      cases same
      exact ⟨file, spec, origin, enabled, rfl, valid, h⟩⟩

def project (origin : SelectorResolution.WithOrigins files file spec) (enabled : List String) :
    Except String (Routed files) := do
  projectSlices origin enabled (← propose origin enabled)

/-- Compare full targets and ordered original ordinals, allowing only a
permutation of moves. Unsplit chunks still use ordinary selector coverage. -/
def wanted (routes : List (Routed files)) :=
  routes.flatMap fun r =>
    let c := r.checked.chunk
    (r.slices.getD []).map fun s =>
      (c.chunk, c.file, s.physicalOwner, moduleTarget c.file c.chunk s.physicalOwner, s.units)

def accepted (routes : List (Routed files)) (moves : List Move) :=
  let chunks := Std.HashSet.ofList (routes.filterMap fun r =>
    r.slices.map fun _ => r.checked.chunk.chunk)
  (moves.filter fun m => chunks.contains m.chunk).map fun m =>
    (m.chunk, m.operation.source, m.owner, m.operation.target, m.operation.units)

variable {initial : GraphState} {existing : List String} {mode : Bool}
  {excluded : List ChunkOwner} {attempts : List Move} {run : Selection initial existing mode}
  {failed : Refusals run} {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled}
  {tree : Readback} {actual : Except String Program}

def inferred (r : Routed files) : Bool :=
  let p := r.checked.chunk.placement
  p.imports.isEmpty && p.chunkImports.isNone

structure Delivered (routes : List (Routed files)) (excluded : List ChunkOwner)
    (attempts : List Move) (run : Selection initial existing mode) (failed : Refusals run)
    {scan : Facts} {enabled : Bool} (plan : Plan run scan enabled)
    (tree : Readback) (actual : Except String Program) : Prop where
  staged : Staged (routes.map (·.checked)) excluded attempts run failed plan tree actual
  strict : routes.any (·.slices.isSome) = true →
    files.standIns = [] ∧ (excluded.isEmpty && failed.moves.isEmpty && !mode && routes.all inferred) = true
  exactRoutes : (accepted routes run.moves).Perm (wanted routes)

def deliver (routes : List (Routed files))
    (staged : Staged (routes.map (·.checked)) excluded attempts run failed plan tree actual) :
    Except String (PLift (Delivered routes excluded attempts run failed plan tree actual)) := do
  let .isTrue strict := (inferInstance : Decidable (routes.any (·.slices.isSome) = true →
    files.standIns = [] ∧ (excluded.isEmpty && failed.moves.isEmpty && !mode && routes.all inferred) = true)) |
      throw "named slices require a complete decoded batch with inferred imports"
  let .isTrue exactRoutes := (inferInstance : Decidable ((accepted routes run.moves).Perm (wanted routes))) |
    throw "accepted moves differ from checked physical selector slices"
  return ⟨⟨staged, strict, exactRoutes⟩⟩

end EsmSplit.Approaches.Operations.NamedSlices

end

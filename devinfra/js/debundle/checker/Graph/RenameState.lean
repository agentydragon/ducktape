module

public import Checker.Graph.State
public import Checker.Graph.Rename

public section

open Debundle.Request

/-! Graph renames affect display names only. Check the binding in its current part and prove that the installed programs and source rows survive. -/

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- Apply a rename to the part that holds its module. `facts` gives an
original module's rename facts, so a caller renaming many bindings can scan
each module once. -/
def GraphState.rename (state : GraphState) (facts : GraphModule → RenameFacts) (op : RenameOperation) :
    Except RenameRefusal GraphState := do
  let refuse {α : Type} (reason : String) : Except RenameRefusal α := throw { category := .module, reason }
  let parts := state.parts
  let some (part, index) := parts.toList.zipIdx.find? (fun (pair : GraphPart × Nat) =>
      pair.1.modules.any (·.name == op.module)) |
    refuse s!"the rename module `{op.module}` does not name a current module"
  if part.standIn then
    refuse s!"the rename module `{op.module}` was read as an opaque stand-in"
  let some current := part.modules.find? (·.name == op.module) |
    refuse s!"the rename module `{op.module}` does not name a current module"
  let identity ← op.check (facts part.file) part.renames
    (fun unit => current.body.any (·.1 ==
      (GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat unit)).toNat)) (opaqueMeans part.modules)
  return { state with parts := parts.set! index { part with renames := part.renames.set identity op.to } }

/-- A successful graph rename leaves both checked CoreJS programs intact.
Their units, links and runs can be reused at any common display table. -/
theorem GraphState.rename_programs {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (accepted : state.rename facts op = .ok next) :
    next.installed = state.installed ∧ next.layout.installed = state.layout.installed := by
  dsimp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  exact ⟨rfl, rfl⟩

/-- Display edits leave the template registry used by output decoding intact. -/
theorem GraphState.rename_templates {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (accepted : state.rename facts op = .ok next) :
    next.templates = state.templates := by
  dsimp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  rfl

/-- Requests may use spellings introduced by earlier requests. Each step
checks the updated graph, but both installed programs stay fixed. -/
theorem GraphState.rename_sequence {state next : GraphState} {facts : GraphModule → RenameFacts}
    {ops : List RenameOperation}
    (accepted : ops.foldlM (fun s op => s.rename facts op) state = .ok next) :
    next.installed = state.installed ∧ next.layout.installed = state.layout.installed := by
  induction ops generalizing state with
  | nil => cases accepted; exact ⟨rfl, rfl⟩
  | cons op ops ih =>
    rw [List.foldlM_cons] at accepted
    cases step : state.rename facts op with
    | error why => rw [step] at accepted; contradiction
    | ok mid =>
      rw [step] at accepted
      obtain ⟨a, b⟩ := rename_programs step
      obtain ⟨c, d⟩ := ih (state := mid) accepted
      exact ⟨c.trans a, d.trans b⟩

private def GraphState.SafeNames (state : GraphState) (facts : GraphModule → RenameFacts) : Prop :=
  ∀ (i : Nat) (part : GraphPart), state.parts[i]? = some part →
    part.renames.Separated (facts part.file) ∧
    ∀ x, (facts part.file).namedInBody.contains x → part.renames.display x = x

private theorem GraphState.rename_safeNames {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (initial : state.SafeNames facts) (accepted : state.rename facts op = .ok next) :
    next.SafeNames facts := by
  dsimp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  rename_i part i found _ _ _ _ _ _ checked
  have atIndex : state.parts[i]? = some part := by
    simpa using List.mem_zipIdx_iff_getElem?.mp (List.mem_of_find?_eq_some found)
  obtain ⟨separated, named⟩ := initial _ _ atIndex
  obtain ⟨bound, rfl⟩ := Array.getElem?_eq_some_iff.mp atIndex
  intro j other member
  by_cases same : i = j
  · subst j
    simp [Array.set!, bound] at member
    subst other
    exact ⟨op.check_separated separated checked,
      fun x hx => (RenameOperation.check_preserves_body_name checked hx).trans (named x hx)⟩
  · apply initial j other
    simpa [Array.set!, same] using member

/-- Starting with fresh tables, renames may interleave parts and use intermediate
spellings. Each final table restores resolved identities and leaves targets that
the body scan flagged for inferred names unchanged. -/
theorem GraphState.rename_readback {state next : GraphState} {facts : GraphModule → RenameFacts}
    {ops : List RenameOperation}
    (fresh : ∀ (i : Nat) (part : GraphPart), state.parts[i]? = some part → part.renames = [])
    (accepted : ops.foldlM (fun s op => s.rename facts op) state = .ok next)
    {i : Nat} {part : GraphPart} (member : next.parts[i]? = some part) :
    (∀ x, (facts part.file).resolved.contains x → part.renames.restore (part.renames.display x) = x) ∧
    ∀ x, (facts part.file).namedInBody.contains x → part.renames.display x = x := by
  have initial : state.SafeNames facts := by
    intro j p hp
    rw [fresh j p hp]
    exact ⟨Renames.separated_empty _, fun _ _ => rfl⟩
  clear fresh
  have final : next.SafeNames facts := by
    induction ops generalizing state with
    | nil => cases accepted; exact initial
    | cons op ops ih =>
      rw [List.foldlM_cons] at accepted
      cases step : state.rename facts op with
      | error why => rw [step] at accepted; contradiction
      | ok mid =>
        rw [step] at accepted
        exact ih accepted (rename_safeNames initial step)
  obtain ⟨separated, named⟩ := final _ _ member
  exact ⟨fun _ hx => separated.restore_display hx, named⟩

private theorem modules_set {parts : Array GraphPart} {part : GraphPart} {i : Nat} {p : GraphPart × Nat → Bool}
    (found : parts.toList.zipIdx.find? p = some (part, i)) (renames : Renames) :
    (parts.set! i { part with renames }).toList.flatMap (·.modules) = parts.toList.flatMap (·.modules) := by
  have atIndex : parts[i]? = some part := by
    simpa using List.mem_zipIdx_iff_getElem?.mp (List.mem_of_find?_eq_some found)
  simp only [List.flatMap_def]
  congr 1
  apply List.ext_getElem?
  intro j
  by_cases h : i = j
  · subst j
    obtain ⟨bound, rfl⟩ := Array.getElem?_eq_some_iff.mp atIndex
    simp [Array.set!, bound]
  · simp [Array.set!, h]

theorem GraphState.rename_checked {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (accepted : state.rename facts op = .ok next) :
    next.checked.program = state.checked.program := by
  simp only [GraphState.rename, bind, Except.bind] at accepted
  repeat' first | contradiction | split at accepted
  cases accepted
  simp only [checked, GraphView.together]
  rw [modules_set (by assumption)]

/-- A rename keeps the installation and records no moves. -/
theorem GraphState.rename_invariant {state next : GraphState} {facts : GraphModule → RenameFacts}
    {op : RenameOperation} (result : state.rename facts op = .ok next) :
    state.TransitionInvariant next ∧ (state.Installed → next.Installed) ∧
      next.layout.moves = state.layout.moves ∧ next.widths = state.widths := by
  simp only [GraphState.rename, bind, Except.bind] at result
  repeat' first | contradiction | split at result
  cases result
  have index := List.mem_zipIdx_iff_getElem?.mp (List.mem_of_find?_eq_some (by assumption))
  simp at index
  refine ⟨⟨rfl, rfl, rfl, sourceRows_set index rfl⟩, ?_, rfl, rfl⟩
  simp only [Installed, checked, GraphView.together]
  rw [modules_set (by assumption)]
  exact id

end Debundle.Checker

end

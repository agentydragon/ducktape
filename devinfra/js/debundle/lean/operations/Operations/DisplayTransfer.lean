module

public import Operations.DisplayRegistration
public import EsmSplit.CoreJS.Schedule
import EsmSplit.CoreJS.OrderedRunComparison

@[expose] public section

/-! The recursive evaluator's two-tick transfer laws share the checked display
and registration data with machine startup. Only the former use this module. -/

namespace EsmSplit.Approaches.Operations.DisplayWriter

open CoreJS CoreJS.LinkedBehavior

/-- The recursive placement and registration proofs still use the two-tick
initializer law. The machine startup proof uses its own statement budget. -/
theorem initializeCells_run {units : List LinkedUnit} {s t : State World.probe}
    (checked : initializeCells units s = some t) (w : World) (d : Display) (n : Nat) :
    runUnits (n + 2) units (linkState w d s) = .ok () (linkState w d t) := by
  induction units generalizing s with
  | nil => cases checked; rfl
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    unfold initializeCells at checked
    split at checked
    · exact ih checked
    · split at checked
      · rename_i cell found
        rw [runUnits]
        simp only [runUnit, CoreJS.inRegion, M.bind_apply, execStmt, evalExpr, initVar, found, setCell, modifyState]
        exact ih checked
      · contradiction
    · contradiction

end EsmSplit.Approaches.Operations.DisplayWriter

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

variable {mode : Exit} {state : GraphState} {valueName callback : Name}

/-- Two different presentations and one linked namespace. Every world
gets the same startup state except for its display. Calling the exported
writer through either namespace changes the same live cell. -/
theorem Checked.transfer (c : Checked state valueName callback mode none) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    let before := linkState w [] c.ready
    let after := linkState w d c.ready
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ published, exports w state.layout.installed = some published ∧ c.names.Perm published ∧
      (valueName, c.cell) ∈ published ∧ (callback, c.fnCell) ∈ published) ∧
    runProgram w [] (n + 2) state.installed = .ok () before ∧
    runProgram w d (n + 2) state.layout.installed = .ok () after ∧
    Observed c w n before ∧ Observed c w n after := by
  intro d before after
  have links := state.orderedLinks c.ordered
  have start (display : Display) : runProgram w display (n + 2) state.installed =
      .ok () (linkState w display c.ready) := by
    rw [run_after_link _ (c.link.forWorld w display)]
    exact initializeCells_run c.startup w display n
  have different : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render c.key = c.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr different]
  refine ⟨?_, ?_, start [], (links.equalRuns w d (n + 2)).symm.trans (start d),
    c.observe w n [] rfl, c.observe w n d stable⟩
  · simpa [Display.render, d] using c.changed
  · obtain ⟨names, published, source, output, perm⟩ := links.sameExports w
    rw [exports, link_from_probe c.link w [], readExports, c.resolved] at source
    cases source
    exact ⟨published, output, perm, perm.mem_iff.mp c.exported, perm.mem_iff.mp c.callable⟩

/-- Start at the input to the actual operation log. The name-to-address
pairs are those resolved at each run's display, including the callback
and the changed cell. -/
theorem Checked.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (c : Checked state valueName callback mode none) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    let before := linkState w [] c.ready
    let after := linkState w d c.ready
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 2) initial.installed = .ok () before ∧
    runProgram w d (n + 2) state.layout.installed = .ok () after ∧
    Observed c w n before ∧ Observed c w n after := by
  intro d before after
  have links := GraphState.applyAll_orderedLinks accepted c.ordered
  obtain ⟨distinct, ⟨published, found, _, value, fn⟩, start, finish, both⟩ := c.transfer w n
  have original := (links.equalRuns w [] (n + 2)).trans
    (((state.orderedLinks c.ordered).equalRuns w [] (n + 2)).symm.trans start)
  refine ⟨distinct, ?_, original, finish, both⟩
  obtain ⟨input, output, left, right, perm⟩ := links.sameExports w
  rw [found] at right
  cases right
  obtain ⟨pair, _⟩ := links
  exact ⟨input, published, published_of_exports pair.before [] left,
    published_of_exports pair.after d found, perm, perm.mem_iff.mpr value, perm.mem_iff.mpr fn⟩

end EsmSplit.Approaches.Operations.DisplayMove

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

variable {state : GraphState} {valueName callback late : Name} {k : Nat} {param : Option Name}

variable {c : Checked state valueName callback (.tdz late) (some k) param}

/-- The remaining schedule starts with the actual call. Neither the host's
decision to invoke the writer nor a completed reply is needed. -/
def Registration.remaining (r : Registration c) (w : World) (d : Display) (n : Nat) : Res w Unit :=
  runUnits (n + 2) ((r.id, .expr (.call (.prim (.globalRef r.host) []) [.var r.arg]), r.env) :: r.rest)
    (linkState w d c.ready)

theorem Registration.start (r : Registration c) (w : World) (d : Display) (n : Nat) :
    runProgram w d (n + 2) state.installed = r.remaining w d n := by
  rw [run_after_link _ (c.link.forWorld w d)]
  change runUnits (n + 2) (unitsOf c.link.linked) (linkState w d c.link.ready) = _
  rw [← List.take_append_drop k (unitsOf c.link.linked), r.suffix, runUnits_append, M.bind_apply]
  have pre := initializeCells_run c.startup w d n
  unfold through at pre
  rw [pre]
  rfl

/-- Evaluate the argument in the registration unit's own scope, at any
private host state following the ambient lookup. -/
theorem Registration.argument (r : Registration c) (w : World) (d : Display) (n : Nat) (st : w.σ) :
    let s := RetainedCallback.withHostState {linkState w d c.ready with region := r.id + 1} st
    evalArgs (n + 2) r.env [.var r.arg] s = .ok [.obj c.fn] s := by
  intro s
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := c.saved
  have read : readVar r.env r.arg s = .ok (.obj c.fn) s := by
    simp only [readVar, r.target, M.bind_apply, getState, saved]
    rfl
  change ((readVar r.env r.arg >>= fun v => pure [v]) s) = _
  rw [M.bind_apply, read]
  rfl

variable {c : Checked state valueName callback (.tdz late) (some k)}

def Registration.delivery (r : Registration c) (w : World) (d : Display) (n : Nat) (st : w.σ) : Prop :=
  let s := RetainedCallback.withHostState {linkState w d c.ready with region := r.id + 1} st
  evalArgs (n + 2) r.env [.var r.arg] s = .ok [.obj c.fn] s ∧ Observed c w n s

/-- Match the public live cells and the reachable registration at the late
read, on each side of the accepted operation log. -/
theorem Registration.linked {c : Checked state valueName callback (.tdz late) (some k) param}
    {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (r : Registration c) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 2) initial.installed = r.remaining w [] n ∧
    runProgram w d (n + 2) state.layout.installed = r.remaining w d n := by
  intro d
  have links := GraphState.applyAll_orderedLinks accepted c.ordered
  have layout := state.orderedLinks c.ordered
  refine ⟨?_, ?_, (links.equalRuns w [] _).trans ((layout.equalRuns w [] _).symm.trans (r.start w [] n)),
    (layout.equalRuns w d _).symm.trans (r.start w d n)⟩
  · simpa [Display.render, d] using c.changed
  · obtain ⟨original, published, left, right, perm⟩ := links.sameExports w
    obtain ⟨names, output, source, dest, same⟩ := layout.sameExports w
    rw [exports, link_from_probe c.link w [], readExports, c.resolved] at source
    cases source
    rw [right] at dest
    cases dest
    obtain ⟨pair, _⟩ := links
    exact ⟨original, published, published_of_exports pair.before [] left, published_of_exports pair.after d right,
      perm, perm.mem_iff.mpr (same.mem_iff.mp c.exported), perm.mem_iff.mpr (same.mem_iff.mp c.callable)⟩

/-- Match the public live cells and the actual host delivery at the late
read, on each side of the accepted operation log. -/
theorem Registration.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (r : Registration c) (w : World) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    runProgram w [] (n + 2) initial.installed = r.remaining w [] n ∧
    runProgram w d (n + 2) state.layout.installed = r.remaining w d n ∧
    ∀ st : w.σ, r.delivery w [] n st ∧ r.delivery w d n st := by
  intro d
  have ne : c.key ≠ c.scalar := fun eq => c.distinct (congrArg DisplayKey.spelling eq)
  have stable : d.render c.key = c.key.spelling := by
    simp [Display.render, d, List.lookup, beq_eq_false_iff_ne.mpr ne]
  obtain ⟨changed, published, src, dst⟩ := r.linked accepted w n
  exact ⟨changed, published, src, dst,
    fun st => ⟨⟨r.argument w [] n st, c.observeAt w n [] rfl _ st⟩,
      ⟨r.argument w d n st, c.observeAt w n d stable _ st⟩⟩⟩

end EsmSplit.Approaches.Operations.DisplayMove

end

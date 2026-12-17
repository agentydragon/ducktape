module

public import Operations.DisplayRegistration
import EsmSplit.CoreJS.OrderedRows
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
    Published state.installed w [] c.names ∧
    (∃ published, exports w state.layout.installed = some published ∧
      Published state.layout.installed w d published ∧ c.names.Perm published ∧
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
  obtain ⟨source, published, output, dest, perm⟩ := c.publishedNames w d
  exact ⟨c.rendered.1, source,
    ⟨published, output, dest, perm, perm.mem_iff.mp c.exported, perm.mem_iff.mp c.callable⟩,
    start [], (links.equalRuns w d (n + 2)).symm.trans (start d),
    c.observe w n [] rfl, c.observe w n d c.rendered.2⟩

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
  rw [← (GraphState.applyAll_context accepted).1]
  obtain ⟨distinct, source, ⟨published, _, dest, perm, _⟩, runs⟩ := c.transfer w n
  exact ⟨distinct, ⟨_, published, source, dest, perm, c.exported, c.callable⟩, runs⟩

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
  rw [← List.take_append_drop k (unitsOf c.link.linked), r.suffix,
    OrderedRows.append (runUnits (n+2)) (execStmt (n+2)) (fun _ _ => rfl) rfl, M.bind_apply]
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
  rw [← (GraphState.applyAll_context accepted).1]
  obtain ⟨source, output, _, dest, perm⟩ := c.publishedNames w d
  exact ⟨c.rendered.1, ⟨_, output, source, dest, perm, c.exported, c.callable⟩, r.start w [] n,
    ((state.orderedLinks c.ordered).equalRuns w d _).symm.trans (r.start w d n)⟩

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
  obtain ⟨changed, published, src, dst⟩ := r.linked accepted w n
  exact ⟨changed, published, src, dst,
    fun st => ⟨⟨r.argument w [] n st, c.observeAt w n [] rfl _ st⟩,
      ⟨r.argument w d n st, c.observeAt w n d c.rendered.2 _ st⟩⟩⟩

end EsmSplit.Approaches.Operations.DisplayMove

end

module

public import Operations.DisplayRegistration
public import Operations.MachineSchedule
import EsmSplit.CoreJS.LinkedRun
import EsmSplit.CoreJS.MachineArgumentRead
import EsmSplit.CoreJS.MachineJob

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

variable {worlds : World → Prop} {mode : Exit} {state : GraphState} {valueName callback : Name}

/-- Two different presentations and one linked namespace. Each admitted world
gets the same startup state except for its display. Calling the exported
writer through either namespace changes the same live cell. -/
theorem Checked.transfer (c : Checked state valueName callback mode none)
    (family : MachineFamily.CheckedFor worlds state.installed state.layout.installed)
    (w : World) (admitted : worlds w) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    let before := linkState w [] c.ready
    let after := linkState w d c.ready
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    Published state.installed w [] c.names ∧
    (∃ published, exports w state.layout.installed = some published ∧
      Published state.layout.installed w d published ∧ c.names.Perm published ∧
      (valueName, c.cell) ∈ published ∧ (callback, c.fnCell) ∈ published) ∧
    Machine.runProgram w [] (n + 5) state.installed = .ok () before ∧
    Machine.runProgram w d (n + 5) state.layout.installed = .ok () after ∧
    Observed c w n before ∧ Observed c w n after := by
  intro d before after
  have start (display : Display) : Machine.runProgram w display (n + 5) state.installed =
      .ok () (linkState w display c.ready) := by
    have hit : beforeJobs w display (n + 5) state.installed = .ok () (linkState w display c.ready) := by
      simp only [beforeJobs, M.bind_apply, link_from_probe c.link w display]
      exact initializeCells_machine c.startup w display n
    rw [MachineCheckpoint.finish, hit]
    exact (Machine.drainJobs_of_empty (s := linkState w display c.ready) rfl).trans
      (Machine.finishCheckpoint_ok_iff.mpr ⟨rfl, rfl⟩)
  obtain ⟨source, published, output, dest, perm⟩ := c.publishedNames w d
  exact ⟨c.rendered.1, source,
    ⟨published, output, dest, perm, perm.mem_iff.mp c.exported, perm.mem_iff.mp c.callable⟩,
    start [], (MachineCheckpoint.transfer (family.before w admitted d (n + 5))).symm.trans (start d),
    c.observe w n [] rfl, c.observe w n d c.rendered.2⟩

/-- Start at the input to the actual operation log. The name-to-address
pairs are those resolved at each run's display, including the callback
and the changed cell. -/
theorem Checked.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (c : Checked state valueName callback mode none)
    (family : MachineFamily.CheckedFor worlds state.installed state.layout.installed)
    (w : World) (admitted : worlds w) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    let before := linkState w [] c.ready
    let after := linkState w d c.ready
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    Machine.runProgram w [] (n + 5) initial.installed = .ok () before ∧
    Machine.runProgram w d (n + 5) state.layout.installed = .ok () after ∧
    Observed c w n before ∧ Observed c w n after := by
  intro d before after
  rw [← (GraphState.applyAll_context accepted).1]
  obtain ⟨distinct, source, ⟨published, _, dest, perm, _⟩, runs⟩ := c.transfer family w admitted n
  exact ⟨distinct, ⟨_, published, source, dest, perm, c.exported, c.callable⟩, runs⟩

end EsmSplit.Approaches.Operations.DisplayMove

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

variable {worlds : World → Prop} {state : GraphState} {valueName callback late : Name} {k : Nat} {param : Option Name}

variable {c : Checked state valueName callback (.tdz late) (some k) param}

/-- The remaining schedule starts with the actual call. Neither the host's
decision to invoke the writer nor a completed reply is needed. -/
def Registration.remaining (r : Registration c) (w : World) (d : Display) (n : Nat) : Res w Unit :=
  Machine.runUnits (n + 5) ((r.id, .expr (.call (.prim (.globalRef r.host) []) [.var r.arg]), r.env) :: r.rest)
    (linkState w d c.ready)

theorem Registration.start (r : Registration c) (w : World) (d : Display) (n : Nat) :
    beforeJobs w d (n + 5) state.installed = r.remaining w d n :=
  (c.link.forWorld w d).run_after_prefix (Machine.runUnits (n+5))
    (fun u => inRegion u.id (Machine.execStmt (n+5) u.env u.stmt)) rfl (fun _ _ => rfl)
    ((List.take_append_drop k (unitsOf c.link.linked)).symm.trans
      (congrArg ((unitsOf c.link.linked).take k ++ ·) r.suffix))
    (initializeCells_machine c.startup w d n)

/-- Evaluate the argument in the registration unit's own scope, at any
private host state following the ambient lookup. -/
theorem Registration.argument (r : Registration c) (w : World) (d : Display) (n : Nat) (st : w.σ) :
    let s := RetainedCallback.withHostState {linkState w d c.ready with region := r.id + 1} st
    Machine.run (n + 6) (.args r.env [.var r.arg], []) s = .ok (.vals [.obj c.fn]) s := by
  intro s
  have saved : s.cellAt c.fnCell = some ⟨some (.obj c.fn), c.mutable⟩ := c.saved
  have read : readVar r.env r.arg s = .ok (.obj c.fn) s := by
    simp only [readVar, r.target, M.bind_apply, getState, saved]
    rfl
  rw [Machine.captureArgument read [] [] (n+3)]
  rfl

variable {c : Checked state valueName callback (.tdz late) (some k)}

def Registration.delivery (r : Registration c) (w : World) (d : Display) (n : Nat) (st : w.σ) : Prop :=
  let s := RetainedCallback.withHostState {linkState w d c.ready with region := r.id + 1} st
  Machine.run (n + 6) (.args r.env [.var r.arg], []) s = .ok (.vals [.obj c.fn]) s ∧ Observed c w n s

/-- Match the public live cells and the reachable registration at the late
read, on each side of the accepted operation log. -/
theorem Registration.linked {c : Checked state valueName callback (.tdz late) (some k) param}
    {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (r : Registration c) (family : MachineFamily.CheckedFor worlds state.installed state.layout.installed)
    (w : World) (admitted : worlds w) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    beforeJobs w [] (n + 5) initial.installed = r.remaining w [] n ∧
    beforeJobs w d (n + 5) state.layout.installed = r.remaining w d n := by
  intro d
  rw [← (GraphState.applyAll_context accepted).1]
  obtain ⟨source, output, _, dest, perm⟩ := c.publishedNames w d
  exact ⟨c.rendered.1, ⟨_, output, source, dest, perm, c.exported, c.callable⟩, r.start w [] n,
    (family.before w admitted d _).symm.trans (r.start w d n)⟩

/-- Match the public live cells and the actual host delivery at the late
read, on each side of the accepted operation log. -/
theorem Registration.fromLog {initial : GraphState} {move : MoveOperation} {rename : RenameOperation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) initial [.move move, .rename rename] = .ok state)
    (r : Registration c) (family : MachineFamily.CheckedFor worlds state.installed state.layout.installed)
    (w : World) (admitted : worlds w) (n : Nat) :
    let d : Display := [(c.scalar, c.printed)]
    d.render c.scalar ≠ Display.render [] c.scalar ∧
    (∃ input output, Published initial.installed w [] input ∧ Published state.layout.installed w d output ∧
      input.Perm output ∧ (valueName, c.cell) ∈ input ∧ (callback, c.fnCell) ∈ input) ∧
    beforeJobs w [] (n + 5) initial.installed = r.remaining w [] n ∧
    beforeJobs w d (n + 5) state.layout.installed = r.remaining w d n ∧
    Machine.runProgram w [] (n + 5) initial.installed =
      (r.remaining w [] n).bindM (fun _ => Machine.drainJobs (n + 5) (n + 5)) ∧
    Machine.runProgram w d (n + 5) state.layout.installed =
      (r.remaining w d n).bindM (fun _ => Machine.drainJobs (n + 5) (n + 5)) ∧
    ∀ st : w.σ, r.delivery w [] n st ∧ r.delivery w d n st := by
  intro d
  obtain ⟨changed, published, src, dst⟩ := r.linked accepted family w admitted n
  exact ⟨changed, published, src, dst, by rw [MachineCheckpoint.finish, src],
    by rw [MachineCheckpoint.finish, dst], fun st => ⟨⟨r.argument w [] n st, c.observeAt w n [] rfl _ st⟩,
      ⟨r.argument w d n st, c.observeAt w n d c.rendered.2 _ st⟩⟩⟩

end EsmSplit.Approaches.Operations.DisplayMove

end

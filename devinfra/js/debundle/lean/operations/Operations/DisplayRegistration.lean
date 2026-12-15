module

public import Operations.DisplayMove
public import EsmSplit.CoreJS.Schedule

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayMove

open CoreJS CoreJS.LinkedBehavior DisplayWriter

variable {state : GraphState} {valueName callback late : Name} {k : Nat} {param : Option Name}

/-- The cut is immediately before an ambient registration whose sole
argument is the exported closure. The late binding must still be in TDZ. -/
structure Registration (c : Checked state valueName callback (.tdz late) (some k) param) where
  id : Nat
  env : Env
  host : Name
  arg : Name
  rest : List LinkedUnit
  suffix : (unitsOf c.link.linked).drop k =
    (id, .expr (.call (.prim (.globalRef host) []) [.var arg]), env) :: rest
  target : env.vars.lookup arg = some c.fnCell

def registration (c : Checked state valueName callback (.tdz late) (some k) param) :
    Except String (Registration c) := do
  let ⟨(id, .expr (.call (.prim (.globalRef host) []) [.var arg]), env) :: rest, suffix⟩ :=
    inspectValue ((unitsOf c.link.linked).drop k) | throw "expected a registration call"
  let ⟨target⟩ ← verify (env.vars.lookup arg = some c.fnCell) "different callback argument"
  return ⟨id, env, host, arg, rest, suffix, target⟩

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

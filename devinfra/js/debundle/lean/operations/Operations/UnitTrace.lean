module

public import EsmSplit.CoreJS.LinkedBehavior

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

inductive GraphTraceStop where
  | unknown (reason : UnknownReason)
  | threw (value : Val)
  | fuel
  | violated (promise : String)

inductive GraphTrace (w : World) where
  | normal (completed : Nat) (state : State w)
  | stopped (completed : Nat) (state : State w) (unit : LinkedUnit) (ending : GraphTraceStop)

/-- Count only units which actually return. On failure, retain the unit and
the diagnostic state, including host calls made by the failing unit. -/
def traceUnits (fuel : Nat) (count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  match units with
  | [] => .normal count s
  | unit :: rest =>
    match runUnit fuel unit.env unit.id unit.stmt s with
    | .ok _ t => traceUnits fuel (count + 1) rest t
    | .unknown reason t => .stopped count t unit (.unknown reason)
    | .throw value t => .stopped count t unit (.threw value)
    | .fuel => .stopped count s unit .fuel
    | .violated promise => .stopped count s unit (.violated promise)

/-- A normal trace counts the complete schedule and has the exact final state
of the evaluator used in the placement theorem. -/
theorem traceUnits_normal {fuel start units s count final}
    (h : traceUnits (w := w) fuel start units s = .normal count final) :
    count = start + units.length ∧ runUnits fuel units s = .ok () final := by
  induction units generalizing start s with
  | nil =>
    simp only [traceUnits, GraphTrace.normal.injEq] at h
    obtain ⟨rfl, rfl⟩ := h
    exact ⟨rfl, rfl⟩
  | cons unit rest ih =>
    rcases unit with ⟨id, stmt, env⟩
    cases step : runUnit fuel env id stmt s with
    | ok flow t =>
      simp only [traceUnits, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step] at h
      obtain ⟨hc, hr⟩ := ih h
      exact ⟨by simpa [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using hc,
        by simpa [runUnits, M.bind_apply, step] using hr⟩
    | throw _ _ | unknown _ _ | fuel | violated _ =>
      simp [traceUnits, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step] at h

theorem traceProgram_normal {p w display fuel count final} (link : CheckedLink p w display)
    (h : traceUnits fuel 0 (unitsOf link.linked) link.ready = .normal count final) :
    runProgram w display fuel p = .ok () final := by
  rw [run_after_link fuel link]
  exact (traceUnits_normal h).2

private theorem traceUnits_of_run {w fuel units s final}
    (run : runUnits (W := w) fuel units s = .ok () final) (start : Nat) :
    traceUnits fuel start units s = .normal (start + units.length) final := by
  induction units generalizing start s with
  | nil =>
    change Res.ok () s = Res.ok () final at run
    cases run
    rfl
  | cons unit rest ih =>
    obtain ⟨id, stmt, env⟩ := unit
    cases step : runUnit (W := w) fuel env id stmt s with
    | ok flow t =>
      simp only [runUnits, M.bind_apply, step] at run
      simpa [traceUnits, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step,
        Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using ih run (start + 1)
    | throw _ _ | unknown _ _ | fuel | violated _ =>
      simp [runUnits, M.bind_apply, step] at run

/-- The candidate completes its own linked schedule at the source bound.
The final state includes output and any interaction history kept by the world.
The two schedules need not have the same unit count. -/
structure StartupMatch (before after : Program) (w : World) (display : Display)
    (fuel : Nat) (final : State w) : Prop where
  source : runProgram w display fuel before = .ok () final
  candidate : runProgram w display fuel after = .ok () final
  trace : ∃ link : CheckedLink after w display,
    traceUnits fuel 0 (unitsOf link.linked) link.ready = .normal (unitsOf link.linked).length final

theorem certifiedStartup {worlds : World → Prop} {before after w display fuel final}
    (runs : ScheduleEquivalent .allOutcomes worlds before after) (admitted : worlds w)
    (normal : runProgram w display fuel before = .ok () final) :
    StartupMatch before after w display fuel final := by
  have candidate := (runs w admitted display fuel).symm.trans normal
  refine ⟨normal, candidate, ?_⟩
  cases linked : link after (initialState w after.regions display) with
  | ok modules ready =>
    let checked : CheckedLink after w display := ⟨modules, ready, linked⟩
    rw [run_after_link fuel checked] at candidate
    exact ⟨checked, by simpa using traceUnits_of_run candidate 0⟩
  | throw _ _ | unknown _ _ | fuel | violated _ =>
    simp [runProgram, M.bind_apply, linked] at candidate

end EsmSplit.Approaches.Operations

end

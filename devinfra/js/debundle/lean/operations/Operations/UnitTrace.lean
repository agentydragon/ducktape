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

end EsmSplit.Approaches.Operations

end

import EsmSplit.CoreJS.ThrowEquivalent

open CoreJS CoreJS.LinkedBehavior

namespace EditorInit

inductive Stop where
  | unknown (reason : String)
  | threw (value : Val)
  | fuel
  | violated (promise : String)

inductive Trace (w : World) where
  | normal (completed : Nat) (state : State w)
  | stopped (completed : Nat) (state : State w) (unit : LinkedUnit) (ending : Stop)

/-- Count only units which actually return. On failure, retain the unit and
the diagnostic state, including host calls made by the failing unit. -/
def traceUnits (fuel : Nat) (count : Nat) (units : List LinkedUnit) (s : State w) : Trace w :=
  match units with
  | [] => .normal count s
  | unit :: rest =>
    match runUnit fuel unit.env unit.id unit.stmt s with
    | .ok _ t => traceUnits fuel (count + 1) rest t
    | .unknown reason t => .stopped count t unit (.unknown reason.message)
    | .throw value t => .stopped count t unit (.threw value)
    | .fuel => .stopped count s unit .fuel
    | .violated promise => .stopped count s unit (.violated promise)

/-- A normal trace counts the complete schedule and has the exact final state
of the evaluator used in the placement theorem. -/
theorem traceUnits_normal {fuel start units s count final} (h : traceUnits (w := w) fuel start units s = .normal count final) :
    count = start + units.length ∧ runUnits fuel units s = .ok () final := by
  induction units generalizing start s with
  | nil =>
    simp only [traceUnits, Trace.normal.injEq] at h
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

/-- A completed baseline trace supplies the termination premise for the Operations
certificate, including at up-to-stop strength. Its certified candidate reaches the
same full normal state and cannot stop unknown at any evaluator bound. -/
theorem certified_normal_of_trace {worlds : World → Prop} {strength : Strength}
    {baseline candidate w display fuel count final}
    (accepted : strength.Holds worlds baseline candidate) (hw : worlds w)
    (link : CheckedLink baseline w display)
    (trace : traceUnits fuel 0 (unitsOf link.linked) link.ready = .normal count final) :
    Ends w display candidate (.ok () final) ∧
      ∀ n why s, runProgram w display n candidate ≠ .unknown why s := by
  have hn : Ends w display baseline (.ok () final) :=
    ⟨fuel, traceProgram_normal link trace, by intro h; cases h⟩
  have hc := (accepted.preserves.1 w hw display final).mp hn
  refine ⟨hc, ?_⟩
  intro n why s stopped
  have hu : Ends w display candidate (.unknown why s) := ⟨n, stopped, by intro h; cases h⟩
  cases hc.unique hu

end EditorInit

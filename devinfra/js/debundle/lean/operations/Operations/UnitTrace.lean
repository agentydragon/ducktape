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
def traceWith (step : LinkedUnit → M w Flow) (count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  match units with
  | [] => .normal count s
  | unit :: rest =>
    match step unit s with
    | .ok _ t => traceWith step (count + 1) rest t
    | .unknown reason t => .stopped count t unit (.unknown reason)
    | .throw value t => .stopped count t unit (.threw value)
    | .fuel => .stopped count s unit .fuel
    | .violated promise => .stopped count s unit (.violated promise)

/-- The legacy placement proofs still use the depth-bounded unit step. -/
def traceUnits (fuel : Nat) (count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  traceWith (fun u => runUnit fuel u.env u.id u.stmt) count units s

/-- A normal trace counts the complete schedule and has the exact final state
of the evaluator used in the placement theorem. -/
theorem traceUnits_normal {fuel start units s count final}
    (h : traceUnits (w := w) fuel start units s = .normal count final) :
    count = start + units.length ∧ runUnits fuel units s = .ok () final := by
  induction units generalizing start s with
  | nil =>
    simp only [traceUnits, traceWith, GraphTrace.normal.injEq] at h
    obtain ⟨rfl, rfl⟩ := h
    exact ⟨rfl, rfl⟩
  | cons unit rest ih =>
    rcases unit with ⟨id, stmt, env⟩
    cases step : runUnit fuel env id stmt s with
    | ok flow t =>
      simp only [traceUnits, traceWith, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step] at h
      obtain ⟨hc, hr⟩ := ih h
      exact ⟨by simpa [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using hc,
        by simpa [runUnits, M.bind_apply, step] using hr⟩
    | throw _ _ | unknown _ _ | fuel | violated _ =>
      simp [traceUnits, traceWith, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step] at h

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
      simpa [traceUnits, traceWith, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step,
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

private theorem runUnits_throw_iff {w fuel units s value final} (start : Nat) :
    runUnits (W := w) fuel units s = .throw value final ↔
      ∃ count unit, traceUnits fuel start units s = .stopped count final unit (.threw value) := by
  induction units generalizing start s with
  | nil =>
    change Res.ok () s = Res.throw value final ↔ _
    simp [traceUnits, traceWith]
  | cons unit rest ih =>
    obtain ⟨id, stmt, env⟩ := unit
    cases step : runUnit (W := w) fuel env id stmt s with
    | ok flow t =>
      simpa only [runUnits, M.bind_apply, traceUnits, traceWith, LinkedUnit.env, LinkedUnit.id,
        LinkedUnit.stmt, step] using ih (s := t) (start + 1)
    | throw _ _ | unknown _ _ | fuel | violated _ =>
      simp [runUnits, M.bind_apply, traceUnits, traceWith, LinkedUnit.env, LinkedUnit.id,
        LinkedUnit.stmt, step, and_comm]

/-- Transfer a linked initializer's throw at the same bound, preserving
the thrown value and state. The candidate cannot have thrown while linking:
that would also throw at zero fuel, before either schedule can execute. -/
theorem certifiedThrow {worlds : World → Prop} {before after w display fuel value final count unit}
    (runs : ScheduleEquivalent .allOutcomes worlds before after) (admitted : worlds w)
    (source : CheckedLink before w display)
    (trace : traceUnits fuel 0 (unitsOf source.linked) source.ready = .stopped count final unit (.threw value)) :
    runProgram w display fuel after = .throw value final ∧
      ∃ candidate : CheckedLink after w display, ∃ position failed,
        traceUnits fuel 0 (unitsOf candidate.linked) candidate.ready =
          .stopped position final failed (.threw value) := by
  have thrown : runProgram w display fuel after = .throw value final := by
    rw [← runs w admitted display fuel, run_after_link fuel source]
    exact (runUnits_throw_iff 0).mpr ⟨count, unit, trace⟩
  refine ⟨thrown, ?_⟩
  cases linked : link after (initialState w after.regions display) with
  | ok modules ready =>
    let candidate : CheckedLink after w display := ⟨modules, ready, linked⟩
    refine ⟨candidate, (runUnits_throw_iff 0).mp ?_⟩
    rwa [← run_after_link fuel candidate]
  | throw v s =>
    have zero := runs w admitted display 0
    rw [run_after_link 0 source] at zero
    simp only [runProgram, M.bind_apply, linked] at zero
    cases units : unitsOf source.linked with
    | nil => rw [units] at zero; cases zero
    | cons u us =>
      obtain ⟨id, stmt, env⟩ := u
      rw [units] at zero
      have exhausted : runUnits 0 ((id, stmt, env) :: us) source.ready = .fuel := by
        simp [runUnits, runUnit, inRegion, execStmt, M.bind_apply, modifyState, outOfFuel]
      rw [exhausted] at zero
      cases zero
  | unknown _ _ | fuel | violated _ =>
    simp [runProgram, M.bind_apply, linked] at thrown

end EsmSplit.Approaches.Operations

end

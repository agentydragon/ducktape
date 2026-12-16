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

/-- Continue only after the last unit returns. Preserve the exact state on
a synchronous throw or model stop, including any jobs still queued. -/
def GraphTrace.thenRun (trace : GraphTrace w) (next : M w Unit) : Res w Unit :=
  match trace with
  | .normal _ s => next s
  | .stopped _ s _ (.threw v) => .throw v s
  | .stopped _ s _ (.unknown why) => .unknown why s
  | .stopped _ _ _ .fuel => .fuel
  | .stopped _ _ _ (.violated promise) => .violated promise

/-- A trace counts completed units independently of the evaluator. -/
theorem traceWith_count {w step start units s count final}
    (h : traceWith (w := w) step start units s = .normal count final) :
    count = start + units.length := by
  induction units generalizing start s with
  | nil => simp_all [traceWith]
  | cons unit rest ih =>
    cases result : step unit s <;> simp [traceWith, result] at h
    simpa [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using ih h

/-- Forgetting source locations recovers execution, including abrupt exits.
Both evaluators sequence the same unit step as their respective trace. -/
theorem traceWith_bind {w : World} (step : LinkedUnit → M w Flow) (run : List LinkedUnit → M w Unit)
    (nil : run [] = pure ())
    (cons : ∀ u us, run (u :: us) = (step u >>= fun _ => run us))
    (start : Nat) (units : List LinkedUnit) (s : State w) (next : M w Unit) :
    (traceWith step start units s).thenRun next = (run units >>= fun _ => next) s := by
  induction units generalizing start s with
  | nil => rw [nil]; rfl
  | cons u us ih =>
    simp only [traceWith, cons, M.bind_apply]
    cases step u s <;> first | rfl | exact ih _ _

theorem GraphTrace.normal_iff {w} (trace : GraphTrace w) (final : State w) :
    trace.thenRun (pure ()) = .ok () final ↔ ∃ count, trace = .normal count final := by
  cases trace with
  | normal n s => change Res.ok () s = _ ↔ _; simp
  | stopped _ _ _ stop => cases stop <;> simp [thenRun]

theorem GraphTrace.throw_iff {w} (trace : GraphTrace w) (value : Val) (final : State w) :
    trace.thenRun (pure ()) = .throw value final ↔
      ∃ count unit, trace = .stopped count final unit (.threw value) := by
  cases trace with
  | normal n s => change Res.ok () s = _ ↔ _; simp
  | stopped _ _ _ stop => cases stop <;> simp [thenRun, and_comm]

/-- The placement guarantee still quantifies over the depth evaluator.
The same trace laws recover the complete count or the throwing unit at
that bound, without a second executable trace or any machine premise. -/
theorem placement_result {w} (fuel start : Nat) (units : List LinkedUnit) (s : State w) :
    (traceWith (fun u => runUnit fuel u.env u.id u.stmt) start units s).thenRun (pure ()) =
      runUnits fuel units s := by
  rw [traceWith_bind _ (runUnits fuel) rfl (by rintro ⟨id, stmt, env⟩ rest; rfl)]
  change (runUnits fuel units >>= pure) s = _
  rw [bind_pure]

/-- The placement engine uses the same trace observations, even though
its unit step is depth-bounded. -/
theorem placement_normal {p w display fuel final} (link : CheckedLink p w display) :
    runProgram w display fuel p = .ok () final ↔
      traceWith (fun u => runUnit fuel u.env u.id u.stmt) 0 (unitsOf link.linked) link.ready =
        .normal (unitsOf link.linked).length final := by
  rw [run_after_link fuel link, ← placement_result fuel 0, GraphTrace.normal_iff]
  constructor
  · rintro ⟨n, trace⟩
    simpa [traceWith_count trace] using trace
  · exact fun trace => ⟨_, trace⟩

theorem placement_throw {p w display fuel value final} (link : CheckedLink p w display) :
    runProgram w display fuel p = .throw value final ↔
      ∃ n unit, traceWith (fun u => runUnit fuel u.env u.id u.stmt) 0 (unitsOf link.linked) link.ready =
        .stopped n final unit (.threw value) := by
  rw [run_after_link fuel link, ← placement_result fuel 0, GraphTrace.throw_iff]

/-- Synchronous placement outcomes that expose the final state for reads. -/
def placementEnding (ending : Except Val Unit) (final : State w) : Res w Unit :=
  match ending with
  | .ok () => .ok () final
  | .error value => .throw value final

/-- Normal return alone is enough to recover a checked link. -/
theorem normal_link {p w display fuel final}
    (normal : runProgram w display fuel p = .ok () final) : Nonempty (CheckedLink p w display) := by
  cases linked : link p (initialState w p.regions display) with
  | ok modules ready => exact ⟨modules, ready, linked⟩
  | throw _ _ | unknown _ _ | fuel | violated _ =>
    simp [runProgram, M.bind_apply, linked] at normal

/-- Same-bound equality transfers the full final state and a successful
link. A throw cannot move to linking: it would also happen at zero fuel,
before either schedule can execute. -/
theorem certifiedLinked {worlds : World → Prop} {before after w display fuel final}
    (runs : ScheduleEquivalent .allOutcomes worlds before after) (admitted : worlds w)
    (source : CheckedLink before w display) (ending : Except Val Unit)
    (hit : runProgram w display fuel before = placementEnding ending final) :
    Nonempty (CheckedLink after w display) ∧ runProgram w display fuel after = placementEnding ending final := by
  have candidate := (runs w admitted display fuel).symm.trans hit
  refine ⟨?_, candidate⟩
  cases linked : link after (initialState w after.regions display) with
  | ok modules ready => exact ⟨modules, ready, linked⟩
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
    cases ending <;> simp [runProgram, M.bind_apply, linked, placementEnding] at candidate

end EsmSplit.Approaches.Operations

end

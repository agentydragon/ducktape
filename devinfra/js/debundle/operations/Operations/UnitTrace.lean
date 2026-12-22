module

public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS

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
The runner must sequence the same step as the trace. -/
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

end EsmSplit.Approaches.Operations

end

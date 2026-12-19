module

public import Operations.GuardedPlan

public section

namespace EsmSplit.Approaches.Operations.CommonValidator

open CoreJS CoreJS.LinkedBehavior ScalarSchedule ScheduleFrontier

variable {p q : Program} {pair : CheckedProbePair p q} {f : Nat → Effect}

/-- The two interpreters share slots, ranks and classified effects, but have
their own reached-cut invariants and fuel metrics. -/
structure Cuts (h : GuardedPlan.Witness pair f) : Prop where
  eval : ∀ w d n, Nonempty (ProjectedSchedule.Cuts h.plan (unitAt pair)
    (runUnits n) (linkState w d pair.before.ready))
  machine : ∀ w d n, Nonempty (ProjectedSchedule.Cuts h.plan (unitAt pair)
    (Machine.runUnits n) (linkState w d pair.before.ready))

/-- Build the footprint table from the aligned source. The continuation can
retain reached evidence: it receives the witness for this exact table. -/
structure Summary (pair : CheckedProbePair p q) where
  effect : Nat → Effect
  finish : (h : GuardedPlan.Witness pair effect) → Except String (PLift (Cuts h))

structure Result (p q : Program) where
  exactLayout : ∀ ps : List HostPromise, FixedLayout.Exact ps p q
  checkpoint : ∀ w d n, beforeJobs w d n p = beforeJobs w d n q

/-- Select a proof before scanning. Only mixed literal schedules may
project away inert slots; guarded cuts refer to the full plan. -/
inductive View (pair : CheckedProbePair p q) where
  | literal (mode : Mode)
  | guarded (summary : Summary pair)

def checkView (pair : CheckedProbePair p q)
    (choose : PreparedSlots pair → Except String (View pair)) : Except String (Result p q) := do
  let prepared ← ScalarSchedule.prepare pair
  match ← choose prepared with
  | .literal mode =>
    let ⟨h⟩ ← ScalarSchedule.checkPrepared prepared mode
    return ⟨h.exactLayout, h.checkpoint⟩
  | .guarded s =>
    let ⟨h⟩ ← GuardedPlan.scan prepared s.effect
    let ⟨cuts⟩ ← s.finish h
    return ⟨fun ps => h.exactLayout ps (fun w _ d n => cuts.eval w d n), fun w d n => by
      obtain ⟨c⟩ := cuts.machine w d n
      exact h.checkpoint w d n c⟩

/-- Any successful view uses the readiness checked during this alignment. -/
theorem readyOfView {choose r} (hit : checkView pair choose = .ok r) :
    pair.before.ready = pair.after.ready := by
  cases h : ScalarSchedule.prepare pair with
  | error why => simp [checkView, h, bind, Except.bind] at hit
  | ok prepared => exact prepared.rows.aligned.ready

end EsmSplit.Approaches.Operations.CommonValidator

end

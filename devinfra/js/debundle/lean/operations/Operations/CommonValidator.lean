module

public import Operations.GuardedPlan
public import Operations.MachineSchedule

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
  graphRows : AlignedScalarRows.GraphRows p q

theorem Result.checkpoint (r : Result p q) (w d n) : beforeJobs w d n p = beforeJobs w d n q :=
  (r.exactLayout []).checkpoint w (by simp [HostPromise.Worlds]) d n

/-- Select a proof before scanning. Only mixed literal schedules may
project away inert slots; guarded cuts refer to the full plan. -/
inductive View (pair : CheckedProbePair p q) where
  | literal (mode : Mode)
  | guarded (summary : Summary pair)

private def finishView (prepared : PreparedSlots pair) (view : View pair) :
    Except ScheduleIndex.Failure (Result p q) := do
  match view with
  | .literal mode =>
    let ⟨h⟩ ← ScalarSchedule.checkPreparedDetailed prepared mode
    return ⟨h.exactLayout, AlignedScalarRows.graphRows h.aligned fun w d n => (h.runs w d n).1⟩
  | .guarded s =>
    let ⟨h⟩ ← GuardedPlan.scanDetailed prepared s.effect
    let ⟨cuts⟩ ← (s.finish h).mapError .other
    return ⟨fun ps => h.exactLayout ps (fun w _ => cuts.machine w),
      AlignedScalarRows.graphRows h.aligned fun w d n => by
        rw [← h.project.1, ← h.project.2]
        obtain ⟨c⟩ := cuts.eval w d n
        exact ScalarSchedule.auditCuts n c⟩

def checkViewDetailed (pair : CheckedProbePair p q)
    (choose : PreparedSlots pair → Except String (View pair)) : Except ScheduleIndex.Failure (Result p q) := do
  let prepared ← (ScalarSchedule.prepare pair).mapError .other
  finishView prepared (← (choose prepared).mapError .other)

/-- The soundness statement uses the effect table actually selected for this
pair, with the projected slot index only in a mixed literal view. -/
def View.Valid (v : View pair) (b : ScheduleIndex.Blocker) : Prop :=
  match v with
  | .literal mode => b.Valid (slots pair mode) (effect ∘ mode.unitAt pair)
  | .guarded summary => b.Valid (slots pair) summary.effect

theorem checkViewDetailed_sound {choose msg b}
    (h : checkViewDetailed pair choose = .error (.conflict msg b)) :
    ∃ prep v, ScalarSchedule.prepare pair = .ok prep ∧ choose prep = .ok v ∧ v.Valid b := by
  unfold checkViewDetailed at h
  obtain ⟨prep, hp, h⟩ := ScheduleIndex.Failure.afterOther h
  obtain ⟨v, hv, h⟩ := ScheduleIndex.Failure.afterOther h
  refine ⟨prep,v,hp,hv,?_⟩
  unfold finishView at h
  cases v with
  | literal mode =>
    rcases ScheduleIndex.Failure.atBind h with err | ⟨_,_,falseHit⟩
    · exact ScalarSchedule.checkPreparedDetailed_sound err
    · cases falseHit
  | guarded s =>
    rcases ScheduleIndex.Failure.atBind h with err | ⟨⟨w⟩,_,rest⟩
    · exact GuardedPlan.scanDetailed_sound err
    · obtain ⟨_,_,falseHit⟩ := ScheduleIndex.Failure.afterOther rest
      cases falseHit

def checkView (pair : CheckedProbePair p q)
    (choose : PreparedSlots pair → Except String (View pair)) : Except String (Result p q) :=
  (checkViewDetailed pair choose).mapError ScheduleIndex.Failure.erase

theorem checkViewDetailed_erase (pair : CheckedProbePair p q)
    (choose : PreparedSlots pair → Except String (View pair)) :
    (checkViewDetailed pair choose).mapError ScheduleIndex.Failure.erase = checkView pair choose := by
  unfold checkView
  rfl

/-- Keep the export and checkpoint guarantees for the selected host contract. -/
abbrev ResultFor (ps : List HostPromise) (p q : Program) :=
  PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)

def Result.restrict (r : Result p q) (ps : List HostPromise) : ResultFor ps p q :=
  ⟨(r.exactLayout ps).exports, fun w _ => r.checkpoint w⟩

abbrev CutsFor (ps : List HostPromise) (h : GuardedPlan.Witness pair f) :=
  ∀ w, HostPromise.Worlds ps w → ∀ d n, Nonempty (ProjectedSchedule.Cuts h.plan (unitAt pair)
    (Machine.runUnits n) (linkState w d pair.before.ready))

inductive ViewFor (ps : List HostPromise) (pair : CheckedProbePair p q) where
  | ordinary (view : View pair)
  | guarded (effect : Nat → Effect)
      (finish : (h : GuardedPlan.Witness pair effect) → Except String (PLift (CutsFor ps h)))

/-- The caller fixes the promises before choosing a view. Never try a second
view after a failed scan or an unsuccessful proof continuation. -/
def checkViewFor (ps : List HostPromise) (pair : CheckedProbePair p q)
    (choose : PreparedSlots pair → Except String (ViewFor ps pair)) : Except String (ResultFor ps p q) := do
  let prepared ← ScalarSchedule.prepare pair
  match ← choose prepared with
  | .ordinary v => return (← (finishView prepared v).mapError ScheduleIndex.Failure.erase).restrict ps
  | .guarded effect finish =>
    let ⟨h⟩ ← GuardedPlan.scan prepared effect
    let ⟨cuts⟩ ← finish h
    return ⟨h.aligned.exports, fun w hw d n => by
      obtain ⟨c⟩ := cuts w hw d n
      exact h.checkpoint w d n c⟩

theorem readyOfViewFor {ps : List HostPromise} {choose r} (hit : checkViewFor ps pair choose = .ok r) :
    pair.before.ready = pair.after.ready := by
  cases h : ScalarSchedule.prepare pair with
  | error why => simp [checkViewFor, h, bind, Except.bind] at hit
  | ok prepared => exact prepared.rows.aligned.ready

/-- Any successful view uses the readiness checked during this alignment. -/
theorem readyOfView {choose r} (hit : checkView pair choose = .ok r) :
    pair.before.ready = pair.after.ready := by
  cases h : ScalarSchedule.prepare pair with
  | error why => simp [checkView, checkViewDetailed, h, bind, Except.bind, Except.mapError] at hit
  | ok prepared => exact prepared.rows.aligned.ready

end EsmSplit.Approaches.Operations.CommonValidator

end

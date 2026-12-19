module

public import Operations.ArithmeticCuts

@[expose] public section

namespace EsmSplit.Approaches.Operations.GuardedPlan

open CoreJS CoreJS.LinkedBehavior AlignedScalarRows ScalarSchedule ScheduleFrontier

variable {p q : Program} {pair : CheckedProbePair p q} {f : Nat → Effect}

/-- Order evidence alone. The caller still owes the two semantic cuts on these slots. -/
structure Witness (pair : CheckedProbePair p q) (f : Nat → Effect) : Prop where
  aligned : Alignment pair
  ok : (slots pair).validate f = true

/-- Let the caller build summaries on the aligned rows before the one scan. -/
def scanDetailed (prepared : PreparedSlots pair) (f : Nat → Effect) :
    Except ScheduleIndex.Failure (PLift (Witness pair f)) := do
  let ⟨ok⟩ ← prepared.index.scanChecked prepared.rows.coverage f "conflicting schedule"
  return ⟨⟨prepared.rows.aligned, by
    rw [← prepared.exactIndex]
    exact ScheduleIndex.validated prepared.rows.coverage ok⟩⟩

theorem scanDetailed_sound {prepared : PreparedSlots pair} {msg b}
    (h : scanDetailed prepared f = .error (.conflict msg b)) : b.Valid (slots pair) f := by
  unfold scanDetailed at h
  rcases ScheduleIndex.Failure.atBind h with err | ⟨_, _, falseHit⟩
  · rw [← prepared.exactIndex]
    exact ScheduleIndex.scanChecked_sound err
  · cases falseHit

def scan (prepared : PreparedSlots pair) (f : Nat → Effect) : Except String (PLift (Witness pair f)) :=
  (scanDetailed prepared f).mapError ScheduleIndex.Failure.erase

def check (pair : CheckedProbePair p q) (f : Nat → Effect) : Except String (PLift (Witness pair f)) := do
  scan (← ScalarSchedule.prepare pair) f

def Witness.plan (h : Witness pair f) : ProjectedSchedule.Plan := ArithmeticCuts.plan h.ok

theorem Witness.project (h : Witness pair f) :
    h.plan.source.map (unitAt pair) = (source pair).map (row pair) ∧
    h.plan.target.map (unitAt pair) = (target pair).map (row pair) :=
  projectSlots h.ok

def Witness.exactLayout (h : Witness pair f) (ps : List HostPromise)
    (cuts : ∀ w, HostPromise.Worlds ps w → ∀ d n, Nonempty (ProjectedSchedule.Cuts h.plan
      (unitAt pair) (runUnits n) (linkState w d pair.before.ready))) : FixedLayout.Exact ps p q :=
  AlignedScalarRows.exactLayout h.aligned fun w hw d n => by
    rw [← h.project.1, ← h.project.2]
    obtain ⟨c⟩ := cuts w hw d n
    exact ScalarSchedule.auditCuts n c

theorem Witness.checkpoint (h : Witness pair f) (w : World) (d : Display) (n : Nat)
    (cuts : ProjectedSchedule.Cuts h.plan (unitAt pair) (Machine.runUnits n)
      (linkState w d pair.before.ready)) : beforeJobs w d n p = beforeJobs w d n q :=
  AlignedScalarRows.checkpoint h.aligned w d n (by
    rw [← h.project.1, ← h.project.2]
    exact ProjectedSchedule.machine n cuts)

end EsmSplit.Approaches.Operations.GuardedPlan

end

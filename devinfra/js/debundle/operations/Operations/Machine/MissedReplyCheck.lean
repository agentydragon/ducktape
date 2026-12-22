module

public import Operations.Machine.MissedReply
public import Operations.Machine.Schedule
public import Operations.Schedule

public section

namespace EsmSplit.Approaches.Operations.MachineMissedReply

open CoreJS CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {d : Display} {n : Nat} {result : Addr} {v v' : Val}

/-- A single admitted truthy reply distinguishes the layouts at this display
and machine budget. No assumption about their linked scopes is needed. -/
theorem not_family {worlds : World → Prop} (admitted : worlds w)
    (left : Observation w d n p result true v) (right : Observation w d n q result true v')
    (different : v ≠ v') : ¬ MachineFamily.CheckedFor worlds p q :=
  fun family => Bool.noConfusion ((same_iff_masked left right different).mp
    (congrArg (observed result) (MachineCheckpoint.transfer (family.before w admitted d (n+8)))))

theorem refuses (left : Observation w d n p result true v)
    (right : Observation w d n q result true v') (different : v ≠ v')
    (ok : OrderedMachine.compatible (OrderedMachine.active left.link) (OrderedMachine.active right.link) = true) :
    ¬ OrderedLinks p q ∧ (checkMoveSchedule [] p q).isOk = false := by
  have impossible := not_ordered left right different ok
  exact ⟨impossible, Bool.eq_false_iff.mpr fun accepted =>
    impossible (checkMoveSchedule_ordered [] p q accepted)⟩

end EsmSplit.Approaches.Operations.MachineMissedReply

end

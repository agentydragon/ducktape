module

public import Operations.MachineMissedReply
public import Operations.Schedule

public section

namespace EsmSplit.Approaches.Operations.MachineMissedReply

open CoreJS CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {d : Display} {n : Nat} {result : Addr} {v v' : Val}

theorem refuses (left : Observation w d n p result true v)
    (right : Observation w d n q result true v') (different : v ≠ v')
    (ok : OrderedMachine.compatible (OrderedMachine.active left.link) (OrderedMachine.active right.link) = true) :
    ¬ OrderedLinks p q ∧ (checkMoveSchedule [] p q).isOk = false := by
  have impossible := not_ordered left right different ok
  exact ⟨impossible, Bool.eq_false_iff.mpr fun accepted =>
    impossible (checkMoveSchedule_ordered [] p q accepted)⟩

end EsmSplit.Approaches.Operations.MachineMissedReply

end

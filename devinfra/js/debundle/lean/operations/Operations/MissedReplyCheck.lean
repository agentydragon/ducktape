module

public import Operations.MissedReply
public import Operations.Schedule

public section

namespace EsmSplit.Approaches.Operations.MissedReply

open CoreJS CoreJS.HoistedFunctionLink

variable {w : World} {p q : Program} {display : Display} {n : Nat} {result : Addr} {v v' : Val}

theorem refuses (left : Reached w display n p result true v)
    (right : Reached w display n q result true v') (different : v ≠ v') :
    ¬ OrderedLinks p q ∧ (checkMoveSchedule [] p q).isOk = false := by
  have impossible := not_ordered left right different
  exact ⟨impossible, Bool.eq_false_iff.mpr fun accepted =>
    impossible (checkMoveSchedule_ordered [] p q accepted)⟩

end EsmSplit.Approaches.Operations.MissedReply

end

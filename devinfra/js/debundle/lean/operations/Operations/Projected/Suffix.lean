module

public import Operations.AlignedScalarRows

public section

namespace EsmSplit.Approaches.Operations.ProjectedSuffix

open CoreJS CoreJS.LinkedBehavior

/-- Matching keys identify a common tail only under one row lookup.
Check both complete linked schedules before using this split. -/
structure Split (src dst : List Nat) where
  left : List Nat
  right : List Nat
  tail : List Nat
  source : src = left ++ tail
  target : dst = right ++ tail

private def peel (xs ys tail : List Nat) : Split (xs.reverse ++ tail) (ys.reverse ++ tail) :=
  match xs, ys with
  | x :: xs, y :: ys =>
    if h : x = y then by
      subst y
      simpa only [List.reverse_cons, List.append_assoc, List.singleton_append] using peel xs ys (x :: tail)
    else ⟨_, _, tail, rfl, rfl⟩
  | _, _ => ⟨_, _, tail, rfl, rfl⟩

def split (src dst : List Nat) : Split src dst := by
  simpa only [List.reverse_reverse, List.append_nil] using peel src.reverse dst.reverse []

/-- Equality of complete results at the original linked start, including
abrupt outcomes and the state carrying any pending jobs. -/
abbrev Runs (row : Nat → LinkedUnit) (start : State World.probe) (src dst : List Nat) : Prop :=
  ∀ w d n, Machine.runUnits n (src.map row) (linkState w d start) =
    Machine.runUnits n (dst.map row) (linkState w d start)

theorem Split.extend {src dst row start} (cut : Split src dst)
    (pre : Runs row start cut.left cut.right) : Runs row start src dst := by
  obtain ⟨left,right,tail,rfl,rfl⟩ := cut
  intro w d n
  have append := OrderedRows.append (Machine.runUnits n (W := w)) (Machine.execStmt n) (fun _ _ => rfl) rfl
  rw [List.map_append, List.map_append, append, append, M.bind_apply, M.bind_apply, pre w d n]

end EsmSplit.Approaches.Operations.ProjectedSuffix
end

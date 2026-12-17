module

public import Operations.RecordRotationAudit
public import Operations.RecordScalar

public section

namespace EsmSplit.Approaches.Operations.RecordScalar

open CoreJS CoreJS.LinkedBehavior

private theorem Marker.eval {m dest v} (f : Marker m dest v) (s : State World.probe)
    (w : World) (d : Display) (fuel : Nat) :
    runUnit fuel m.env m.id m.stmt (linkState w d s) =
      if fuel < 2 then .fuel else .ok .normal (linkState w d (written s dest v)) := by
  cases f with
  | @mk i env x e dest v bound literal =>
    match fuel with
    | 0 | 1 => rfl
    | n+2 =>
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, runUnit, CoreJS.inRegion,
        execStmt, evalExpr_literalValue literal, pure_bind, modifyState, M.bind_apply,
        initVar, bound, show ¬n+2 < 2 by omega, ↓reduceIte]
      rfl

private theorem pair {s mid next : State w} {a b : LinkedUnit} {n i j : Nat}
    (first : runUnit n a.env a.id a.stmt s = if n < i then .fuel else .ok .normal mid)
    (second : runUnit n b.env b.id b.stmt mid = if n < j then .fuel else .ok .normal next) :
    runUnits n [a,b] s = if n < max i j then .fuel else .ok () next := by
  obtain ⟨_,_,_⟩ := a
  obtain ⟨_,_,_⟩ := b
  simp only [runUnits, M.bind_apply, first]
  by_cases low : n < i
  · simp only [low, show n < max i j by omega, ↓reduceIte]
  · simp only [low, ↓reduceIte, second]
    by_cases short : n < j <;> simp only [short, show n < max i j ↔ n < j by omega, ↓reduceIte] <;> rfl

private theorem First.eval {s r m} (h : First s r m) (w : World) (d : Display) (n : Nat) :
    runUnits n [r,m] (linkState w d s) = runUnits n [m,r] (linkState w d s) := by
  cases h with
  | mk marker first second =>
    rw [pair (first.eval w d n) (marker.eval _ w d n), pair (marker.eval _ w d n) (second.eval w d n), Nat.max_comm]

theorem Witness.runs {s us vs} (h : Witness s us vs) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  induction h with
  | swap seen ordered =>
    rw [← runUnits_same n ordered.same]
    exact seen.elim (fun f => f.eval w d n) (fun f => (f.eval w d n).symm)
  | @afterLiteral s u us rest vs dest v head _ ordered ih =>
    rw [← runUnits_same n ordered.same]
    obtain ⟨id,stmt,env⟩ := u
    change ((runUnit n env id stmt >>= fun _ => runUnits n us) _) =
      ((runUnit n env id stmt >>= fun _ => runUnits n rest) _)
    simp only [M.bind_apply, head.eval s w d n]
    by_cases low : n < 2 <;> simp only [low, ↓reduceIte]
    exact ih

end EsmSplit.Approaches.Operations.RecordScalar
end

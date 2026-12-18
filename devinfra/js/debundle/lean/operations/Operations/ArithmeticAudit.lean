module

public import Operations.ArithmeticPlacement
public import EsmSplit.CoreJS.LinkedStep
public import EsmSplit.CoreJS.EvalLiteralValue

public section

namespace EsmSplit.Approaches.Operations.ArithmeticPlacement

open CoreJS CoreJS.LinkedBehavior

private theorem valueAt {s : State World.probe} {env e v cells cost}
    (src : MachineProjection.Derivation [] s env e v cells cost) {depth : Nat}
    (shape : depth? e = some depth) (w : World) (d : Display) (r fuel : Nat) :
    let a := {linkState w d s with region := r}
    evalExpr fuel env e a = if fuel < depth then .fuel else .ok v a := by
  induction src generalizing fuel depth with
  | @literal e v lit =>
    cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit
    all_goals simp [depth?] at shape
    subst depth
    subst v
    cases fuel <;> rfl
  | @named x c v mutable bound live =>
    simp only [depth?, Option.some.injEq] at shape
    subst depth
    cases fuel with
    | zero => rfl
    | succ n =>
      dsimp only
      simp only [evalExpr, readVar, bound, M.bind_apply, getState, ite_eq_right (show ¬ n+1 < 1 by omega),
        show ({linkState w d s with region := r} : State w).cellAt c = _ from live]
      rfl
  | direct mem _ => simp at mem
  | @binary a b x y op v l rs i j left right ok ihLeft ihRight =>
    cases ha : depth? a with
    | none => simp [depth?, ha] at shape
    | some da =>
      cases hb : depth? b with
      | none => simp [depth?, ha, hb] at shape
      | some db =>
        simp [depth?, ha, hb] at shape
        subst depth
        cases fuel with
        | zero => rfl
        | succ n =>
          dsimp only
          simp only [evalExpr, M.bind_apply, ihLeft ha n, Nat.succ_lt_succ_iff]
          by_cases short : n < da
          · rw [ite_eq_left short, ite_eq_left (by omega)]
          simp only [ite_eq_right short, ihRight hb n]
          by_cases low : n < db
          · rw [ite_eq_left low, ite_eq_left (by omega)]
          simp only [ite_eq_right low, ite_eq_right (show ¬ n < max da db by omega), ok w (by simp [StableIntrinsic.Worlds])]
          rfl
  | conditional => simp [depth?] at shape

private theorem Init.eval {s env e v t cost depth} (h : Init s env e v t cost depth)
    (w : World) (d : Display) (r n : Nat) :
    evalExpr n env e {linkState w d s with region := r} =
      if n < depth then .fuel else .ok v {linkState w d t with region := r} := by
  cases h with
  | read src shape => exact valueAt src shape w d r n
  | @write x c old rhs v cells cost depth bound live src shape =>
    let a := {linkState w d s with region := r}
    match n with
    | 0 => rfl
    | 1 => rw [ite_eq_left (by omega)]; rfl
    | n+2 =>
      have read := valueAt src shape w d r (n+1)
      change evalExpr (n+1) env rhs a = _ at read
      change ((evalExpr (n+1) env rhs >>= fun v => writeVar env x v >>= fun _ => pure v) a) = _
      rw [M.bind_apply, read]
      by_cases low : n+1 < depth
      · rw [ite_eq_left low, ite_eq_left (by omega)]
      · rw [ite_eq_right low, ite_eq_right (by omega)]
        change (writeVar env x v >>= fun _ => pure v) a = _
        rw [M.bind_apply, SharedPrefix.writeLive (s := a) bound live v]
        rfl

private theorem Row.eval {s u t depth} (h : Row s u t depth) (w : World) (d : Display) (n : Nat) :
    unitStep n u (linkState w d s) = if n < depth then .fuel else .ok .normal (linkState w d t) := by
  cases h with
  | @decl env e v t cost depth id dest kind x init bound lex =>
    cases n with
    | zero => rfl
    | succ n =>
      have read := init.eval w d (id+1) n
      cases kind <;> first | contradiction | (
        simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt,
          modifyState, M.bind_apply, read, initVar, bound, Nat.succ_lt_succ_iff]
        by_cases low : n < depth <;> simp only [low, ↓reduceIte] <;> rfl)

theorem Rows.eval {s us t depth} (h : Rows s us t depth) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = if n < depth then .fuel else .ok () (linkState w d t) := by
  induction h with
  | nil => rw [ite_eq_right (Nat.not_lt_zero _)]; rfl
  | cons row _ ih => exact runUnits_atCost_cons (row.eval w d n) ih

theorem Comparison.runs {s us vs} (h : Comparison s us vs) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  obtain ⟨_, _, left, right⟩ := h.trace
  rw [left.eval, right.eval]

end EsmSplit.Approaches.Operations.ArithmeticPlacement

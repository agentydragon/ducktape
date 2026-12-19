module

public import Operations.ForwardedClosure
public import Operations.LexicalExchange

public section

namespace EsmSplit.Approaches.Operations.ForwardedClosure

open CoreJS CoreJS.LinkedBehavior

private theorem dispatch {s id env f x cb} (c : Call s id env f x cb)
    (w : World) (d : Display) (n : Nat) :
    callFn (n+1) (.obj c.fn) .undef [c.arg] (linkState w d c.made) =
      if n < 3 then .fuel else .ok c.arg (linkState w d c.post) := by
  have found : (linkState w d c.made).objAt c.fn = some c.obj := c.found
  rw [callFn_local found c.plain c.code rfl rfl]
  change (enterFunction (.mk c.label .normal c.self [c.param] [.ret (.var c.param)] c.site)
      c.closed .undef [c.arg] >>= fun inner =>
        execStmts n inner [.ret (.var c.param)] >>= Flow.functionResult) _ = _
  rw [M.bind_apply, c.enter]
  match n with
  | 0 | 1 | 2 => rfl
  | k+3 =>
    simp only [execStmts, continueBody, CoreJS.execStmt, evalExpr, map_eq_pure_bind, M.bind_apply,
      c.reply w d, show ¬k+3 < 3 by omega, ↓reduceIte]
    rfl

private def cost : Stmt → Nat
  | .decl _ _ (.call ..) => 6
  | _ => 2

private theorem cost_lexical {env x e} (r : SharedPrefix.ResolvedWrite env x e) :
    cost (.decl .const x e) = 2 := by
  cases r.source with
  | alias => rfl
  | literal _ hit => cases e <;> first | rfl | cases hit

private theorem Row.run {s u t} (row : Row s u t) (w : World) (d : Display) (n : Nat) :
    unitStep n u (linkState w d s) =
      if n < cost u.stmt then .fuel else .ok .normal (linkState w d t) := by
  cases row with
  | lexical r value =>
    rw [show cost _ = 2 from cost_lexical r]
    exact LexicalExchange.postWrite r (by decide) value w d n
  | @forward id env f x cb c =>
    have made : makeFunc env cb cb.display {linkState w d s with region := id+1} =
        .ok c.arg (linkState w d c.made) := makeFunc_from_probe c.alloc w d
    have args : (pure [c.arg] : M w (List Val)) (linkState w d c.made) =
        .ok [c.arg] (linkState w d c.made) := rfl
    match n with
    | 0 | 1 | 2 => rfl
    | k+3 =>
      match k with
      | 0 | 1 | 2 | _+3 =>
        simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, modifyState,
          execStmt, evalExpr, directExprCall, evalArgs, Expr.argument, M.bind_apply, c.read w d,
          made, Bool.false_eq_true, ↓reduceIte, List.append_nil, pure_bind, args,
          dispatch c w d, initVar, c.target] <;> rfl

def pairCost (us : List LinkedUnit) : Nat :=
  match us.map LinkedUnit.stmt with
  | [a,b] => max (cost a) (cost b)
  | _ => 0

theorem Pair.run {s us t} (pair : Pair s us t) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) =
      if n < pairCost us then .fuel else .ok () (linkState w d t) := by
  cases pair with
  | @mk a b mid last first second =>
    change _ = if n < max (cost a.stmt) (cost b.stmt) then _ else _
    rw [runUnits_cons_apply, first.run]
    by_cases low : n < cost a.stmt
    · rw [ite_eq_left low, ite_eq_left (show n < max (cost a.stmt) (cost b.stmt) by omega)]
    · rw [ite_eq_right low]
      change runUnits n [b] (linkState w d mid) = _
      rw [runUnits_cons_apply, second.run]
      by_cases short : n < cost b.stmt
      · rw [ite_eq_left short, ite_eq_left (show n < max (cost a.stmt) (cost b.stmt) by omega)]
      · rw [ite_eq_right short, ite_eq_right (show ¬n < max (cost a.stmt) (cost b.stmt) by omega)]
        rfl

/-- The legacy bound follows from the already verified swap of statements;
the machine checker never computes it. -/
theorem Pair.exchange {s us vs t} (left : Pair s us t) (right : Pair s vs t)
    (swapped : SameUnits us.reverse vs) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  have stmts {xs ys : List LinkedUnit} (h : SameUnits xs ys) : xs.map LinkedUnit.stmt = ys.map LinkedUnit.stmt := by
    induction h with
    | nil => rfl
    | cons same _ ih => simp only [List.map_cons, same.2.1, ih]
  rw [left.run, right.run]
  have shape := stmts swapped
  cases left
  simp only [pairCost, ← shape, List.map_reverse, List.map_cons, List.map_nil,
    List.reverse_cons, List.reverse_nil, List.nil_append, List.cons_append, Nat.max_comm]

end EsmSplit.Approaches.Operations.ForwardedClosure

end

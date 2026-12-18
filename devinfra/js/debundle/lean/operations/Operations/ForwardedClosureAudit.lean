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

private theorem Row.run {s u t cost} (row : Row s u t cost) (w : World) (d : Display) (n : Nat) :
    unitStep n u (linkState w d s) =
      if n < cost then .fuel else .ok .normal (linkState w d t) := by
  cases row with
  | lexical r value => exact LexicalExchange.postWrite r (by decide) value w d n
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

theorem Pair.run {s us t depth} (pair : Pair s us t depth) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) =
      if n < depth then .fuel else .ok () (linkState w d t) := by
  cases pair with
  | @mk a b mid last k l first second =>
    rw [runUnits_cons_apply, first.run]
    by_cases low : n < k
    · rw [ite_eq_left low, ite_eq_left (show n < max k l by omega)]
    · rw [ite_eq_right low]
      change runUnits n [b] (linkState w d mid) = _
      rw [runUnits_cons_apply, second.run]
      by_cases short : n < l
      · rw [ite_eq_left short, ite_eq_left (show n < max k l by omega)]
      · rw [ite_eq_right short, ite_eq_right (show ¬n < max k l by omega)]
        rfl

end EsmSplit.Approaches.Operations.ForwardedClosure

end

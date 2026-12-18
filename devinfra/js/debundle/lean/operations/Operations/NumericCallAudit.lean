module

public import Operations.NumericCall
import Operations.NullaryWriterAudit
public import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.EvalLiteralValue

public section

namespace EsmSplit.Approaches.Operations.NumericCall

open CoreJS CoreJS.LinkedBehavior

private theorem result {ready : State World.probe} {env e v cells cost depth}
    (read : MachineProjection.Derivation [] ready env e v cells cost)
    (height : depth? e = some depth) (w : World) (d : Display) (k : Nat) :
    evalExpr k env e (linkState w d ready) =
      if k < depth then .fuel else .ok v (linkState w d ready) := by
  induction read generalizing k depth with
  | @literal e v hit =>
    have hd : depth = 1 := by
      cases e <;> first | (simpa [depth?] using height.symm) | cases hit
    subst depth
    cases k with
    | zero => rfl
    | succ n => exact congrFun (evalExpr_literalValue hit n env) _
  | @named name src v writable linked live =>
    have hd : depth = 1 := by simpa [depth?] using height.symm
    subst depth
    cases k with
    | zero => rfl
    | succ n =>
      have cell : (linkState w d ready).cellAt src = some ⟨some v, writable⟩ := live
      simp only [evalExpr, readVar, linked, M.bind_apply, getState, cell]
      rfl
  | direct mem => cases mem
  | conditional => cases height
  | @binary a b x y op v _ _ _ _ _ _ ok left right =>
    rw [depth?] at height
    cases ha : depth? a with
    | none => simp [ha] at height
    | some i =>
      cases hb : depth? b with
      | none => simp [ha, hb] at height
      | some j =>
        simp [ha, hb] at height
        subst depth
        cases k with
        | zero => rfl
        | succ n =>
          by_cases l : n < i
          · simp only [evalExpr, M.bind_apply, left ha n, ite_eq_left l,
              ite_eq_left (show n+1 < max i j + 1 by omega)]
          by_cases r : n < j
          · simp only [evalExpr, M.bind_apply, left ha n, ite_eq_right l, right hb n, ite_eq_left r,
              ite_eq_left (show n+1 < max i j + 1 by omega)]
          simp only [evalExpr, M.bind_apply, left ha n, ite_eq_right l, right hb n, ite_eq_right r,
            ite_eq_right (show ¬n+1 < max i j + 1 by omega), ok w (fun _ mem => by cases mem)]
          rfl

theorem Checked.eval {s : State World.probe} {callee : Val} {arg : Float}
    (h : Checked s callee arg) (w : World) (d : Display) (k : Nat) :
    callFn k callee .undef [.num arg] (linkState w d s) =
      if k < h.evalCost then .fuel else .ok h.value (linkState w d h.post) := by
  obtain ⟨v, post, mc, ec, _, saved⟩ := h
  cases saved with
  | @ret a o label self params stmts body site closed inner initial post steps levels cells cost depth value
      target found plain code arity ha hn entered update read height =>
    subst callee
    have entry := FunctionEntry.enter_from_probe w d arity ha hn
      (by cases update <;> rfl) (by cases update <;> rfl) (by cases update <;> rfl) entered
    have obj : (linkState w d s).objAt a = some o := found
    dsimp only
    cases k with
    | zero => rfl
    | succ n =>
      rw [callFn_local obj plain code rfl rfl]
      change (enterFunction (.mk label .normal self params stmts site) closed .undef [.num arg] >>= fun e =>
        execStmts n e stmts >>= Flow.functionResult) _ = _
      rw [M.bind_apply, entry]
      cases update with
      | none =>
        match n with
        | 0 | 1 => rfl
        | k+2 =>
          simp only [execStmts, continueBody, CoreJS.execStmt, map_eq_pure_bind, M.bind_apply,
            result read height w d k, Nat.zero_add, Nat.add_lt_add_iff_right]
          by_cases h : k < depth <;> simp only [h, ↓reduceIte] <;> rfl
      | @add x cell old delta bound live =>
        match n with
        | 0 | 1 => rfl
        | 2 => rw [ite_eq_left (by omega)]; rfl
        | 3 =>
          have pos : 0 < depth := by
            by_cases low : 0 < depth
            · exact low
            have zero := result read height w d 0
            rw [ite_eq_right low, evalExpr] at zero
            contradiction
          rw [ite_eq_left (by omega)]
          rfl
        | k+4 =>
          let t := linkState w d initial
          let newVal := Val.num (old + delta)
          have written : execStmt (k+3) inner (.expr (.assignOp (.var x) .add (.num delta))) t =
              .ok .normal (t.assign cell newVal) := by
            simp only [execStmt, M.bind_apply, NullaryWriter.incrementEval (s := t) bound live delta (k+2),
              ite_eq_right (show ¬ k+2 < 2 by omega)]
            rfl
          change (continueBody (execStmt (k+3) inner _) (execStmts (k+3) inner [.ret body])
            >>= Flow.functionResult) t = _
          have returned : evalExpr (k+1) inner body (t.assign cell newVal) =
              if k+1 < depth then .fuel else .ok v (t.assign cell newVal) := result read height w d (k+1)
          simp only [continueBody, M.bind_apply, written]
          simp only [execStmts, continueBody, execStmt, map_eq_pure_bind, M.bind_apply, returned]
          by_cases low : k+1 < depth
          · simp only [ite_eq_left low, ite_eq_left (show k+4+1 < 1+depth+3 by omega)]
          · simp only [ite_eq_right low, ite_eq_right (show ¬k+4+1 < 1+depth+3 by omega)]
            rfl

end EsmSplit.Approaches.Operations.NumericCall

end

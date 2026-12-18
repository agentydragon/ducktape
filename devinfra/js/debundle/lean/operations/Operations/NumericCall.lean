module

public import Operations.MachineProjection
public import EsmSplit.CoreJS.FunctionEntryTransport
import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.MachineCall

public section

namespace EsmSplit.Approaches.Operations.NumericCall

open CoreJS CoreJS.LinkedBehavior

/-- Count evaluator depth separately from transitions. A conditional would
need the reached branch, so leave it to a different rule. -/
@[expose] def depth? : Expr → Option Nat
  | .binary _ a b => do return max (← depth? a) (← depth? b) + 1
  | .cond .. => none
  | _ => some 1

/-- A return checked against the actual parameter bindings, including any
shadowing of outer names. No intrinsic or host assumptions are available. -/
inductive Saved (s : State World.probe) (callee : Val) (arg : Float) :
    Val → State World.probe → Nat → Nat → Prop where
  | ret {a o label self params body site closed inner post cells cost depth value}
      (target : callee = .obj a)
      (found : s.objAt a = some o) (plain : o.proxy = none)
      (code : o.code = some (.closure (.mk label .normal self params [.ret body] site) closed []))
      (arity : params = [] ∨ ∃ p, params = [p])
      (ha : (freeStmts [.ret body]).contains "arguments" = false)
      (hn : (freeStmts [.ret body]).contains newTargetName = false)
      (entered : enterFunction (.mk label .normal self params [.ret body] site)
        closed .undef [.num arg] .undef s = .ok inner post)
      (read : MachineProjection.Derivation [] post inner body value cells cost)
      (height : depth? body = some depth) :
      Saved s callee arg value post (cost + 6) (depth + 3)

structure Checked (s : State World.probe) (callee : Val) (arg : Float) where
  value : Val
  post : State World.probe
  machineCost : Nat
  evalCost : Nat
  minimum : 3 ≤ machineCost
  saved : Saved s callee arg value post machineCost evalCost

def check? (s : State World.probe) (callee : Val) (arg : Float) :
    Option (Checked s callee arg) := match callee with
  | .obj a => do
    let ⟨o, found⟩ ← (s.objAt a).attach
    match plain : o.proxy, code : o.code with
    | none, some (.closure (.mk label .normal self params [.ret body] site) closed []) =>
      let arity : Decidable (params = [] ∨ ∃ p, params = [p]) := by
        cases params with
        | nil => exact .isTrue (.inl rfl)
        | cons p tail =>
          cases tail with
          | nil => exact .isTrue (.inr ⟨p, rfl⟩)
          | cons => exact .isFalse (by simp)
      let .isTrue shape := arity | none
      let .isTrue ha := decEq ((freeStmts [.ret body]).contains "arguments") false | none
      let .isTrue hn := decEq ((freeStmts [.ret body]).contains newTargetName) false | none
      match entered : enterFunction (.mk label .normal self params [.ret body] site)
          closed .undef [.num arg] .undef s with
      | .ok inner post =>
        let result ← MachineProjection.intrinsic? [] post inner body
        let ⟨depth, height⟩ ← (depth? body).attach
        return ⟨result.value, post, result.cost + 6, depth + 3, by omega,
          .ret rfl found plain code shape ha hn entered result.derivation height⟩
      | _ => none
    | _, _ => none
  | _ => none

variable {s : State World.probe} {callee : Val} {arg : Float}

theorem Checked.machine (h : Checked s callee arg) (w : World) (d : Display) (k : Nat) :
    Machine.call k callee .undef [.num arg] (linkState w d s) =
      if k < h.machineCost then .fuel else .ok h.value (linkState w d h.post) := by
  obtain ⟨v, post, mc, ec, _, saved⟩ := h
  cases saved with
  | @ret a o label self params body site closed inner post cells cost depth value
      target found plain code arity ha hn entered read height =>
    subst callee
    have entry := FunctionEntry.enter_from_probe w d arity ha hn rfl rfl rfl entered
    have expr : Machine.Evaluates (linkState w d post) inner body cost v (linkState w d post) :=
      read.read (fun _ mem => by cases mem) (fun _ _ => rfl)
    have obj : (linkState w d s).objAt a = some o := found
    have step (n : Nat) : Machine.call (n+cost+3) (.obj a) .undef [.num arg] (linkState w d s) =
        (Machine.run n (.ret (.val v), [.retStmt, .stmtsRest inner []]) >>=
          Machine.Ret.flow? >>= Flow.functionResult) (linkState w d post) := by
      rw [Machine.call_local obj plain code rfl rfl (n+cost+2) .undef [.num arg]]
      change (enterFunction (.mk label .normal self params [.ret body] site) closed .undef [.num arg] >>= fun e =>
        Machine.run (n+cost+2) (.stmts e [.ret body], []) >>= Machine.Ret.flow? >>= Flow.functionResult) _ = _
      rw [M.bind_apply, entry]
      change (Machine.run (n+cost) (.expr inner body, [.retStmt, .stmtsRest inner []]) >>=
        Machine.Ret.flow? >>= Flow.functionResult) (linkState w d post) = _
      simp only [M.bind_apply]
      rw [expr [.retStmt, .stmtsRest inner []] n]
    dsimp only
    by_cases low : k < cost+6
    · rw [ite_eq_left low]
      have short : Machine.call (2+cost+3) (.obj a) .undef [.num arg] (linkState w d s) = .fuel := by
        rw [step]; rfl
      exact ((Machine.Suspending.mono k (2+cost+3) (by omega)).call (.obj a) .undef [.num arg]
        (linkState w d s)).elim id (·.trans short)
    · rw [ite_eq_right low, show k = (k-(cost+6)+3)+cost+3 by omega, step]
      rfl

end EsmSplit.Approaches.Operations.NumericCall

end

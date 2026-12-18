module

public import Operations.MachineProjection
public import Operations.NullaryWriter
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

/-- Only an initialized, mutable number supports this direct increment.
Resolve the target after entry, where a parameter may shadow an outer name. -/
inductive Update (s : State World.probe) (inner : Env) (body : Expr) :
    List Stmt → State World.probe → Nat → Nat → Prop where
  | none : Update s inner body [.ret body] s 0 0
  | add {x cell old} (delta : Float) (bound : inner.vars.lookup x = some cell)
      (live : s.cellAt cell = some ⟨some (.num old), true⟩) :
      Update s inner body [.expr (.assignOp (.var x) .add (.num delta)), .ret body]
        (s.assign cell (.num (old + delta))) 9 1

private structure Updated (s : State World.probe) (inner : Env) (stmts : List Stmt) where
  body : Expr
  post : State World.probe
  steps : Nat
  levels : Nat
  update : Update s inner body stmts post steps levels

private def update? (s : State World.probe) (inner : Env) :
    (stmts : List Stmt) → Option (Updated s inner stmts)
  | [.ret body] => some ⟨body, s, 0, 0, .none⟩
  | [.expr (.assignOp (.var x) .add (.num delta)), .ret body] => do
    let ⟨cell, bound⟩ ← (inner.vars.lookup x).attach
    match live : s.cellAt cell with
    | some ⟨some (.num old), true⟩ =>
      return ⟨body, s.assign cell (.num (old + delta)), 9, 1, .add delta bound live⟩
    | _ => none
  | _ => none

/-- A return checked against the actual parameter bindings, including any
shadowing of outer names. No intrinsic or host assumptions are available. -/
inductive Saved (s : State World.probe) (callee : Val) (arg : Float) :
    Val → State World.probe → Nat → Nat → Prop where
  | ret {a o label self params stmts body site closed inner initial post steps levels cells cost depth value}
      (target : callee = .obj a)
      (found : s.objAt a = some o) (plain : o.proxy = none)
      (code : o.code = some (.closure (.mk label .normal self params stmts site) closed []))
      (arity : params = [] ∨ ∃ p, params = [p])
      (ha : (freeStmts stmts).contains "arguments" = false)
      (hn : (freeStmts stmts).contains newTargetName = false)
      (entered : enterFunction (.mk label .normal self params stmts site)
        closed .undef [.num arg] .undef s = .ok inner initial)
      (update : Update initial inner body stmts post steps levels)
      (read : MachineProjection.Derivation [] post inner body value cells cost)
      (height : depth? body = some depth) :
      Saved s callee arg value post (steps + cost + 6) (levels + depth + 3)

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
    | none, some (.closure (.mk label .normal self params stmts site) closed []) =>
      let arity : Decidable (params = [] ∨ ∃ p, params = [p]) := by
        cases params with
        | nil => exact .isTrue (.inl rfl)
        | cons p tail =>
          cases tail with
          | nil => exact .isTrue (.inr ⟨p, rfl⟩)
          | cons => exact .isFalse (by simp)
      let .isTrue shape := arity | none
      let .isTrue ha := decEq ((freeStmts stmts).contains "arguments") false | none
      let .isTrue hn := decEq ((freeStmts stmts).contains newTargetName) false | none
      match entered : enterFunction (.mk label .normal self params stmts site)
          closed .undef [.num arg] .undef s with
      | .ok inner initial =>
        let u ← update? initial inner stmts
        let result ← MachineProjection.intrinsic? [] u.post inner u.body
        let ⟨depth, height⟩ ← (depth? u.body).attach
        return ⟨result.value, u.post, u.steps + result.cost + 6, u.levels + depth + 3, by omega,
          .ret rfl found plain code shape ha hn entered u.update result.derivation height⟩
      | _ => none
    | _, _ => none
  | _ => none

variable {s : State World.probe} {callee : Val} {arg : Float}

private theorem Update.machine {initial inner body stmts post steps levels}
    (u : Update initial inner body stmts post steps levels) (w : World) (d : Display) (n : Nat) :
    Machine.run (n + steps + 2) (.stmts inner stmts, []) (linkState w d initial) =
      Machine.run n (.expr inner body, [.retStmt, .stmtsRest inner []]) (linkState w d post) := by
  cases u with
  | none => rfl
  | @add x cell old delta bound live =>
    let stack : List Machine.Frame := [.exprStmt, .stmtsRest inner [.ret body]]
    change Machine.run (n+4+5) (.expr inner (.assignOp (.var x) .add (.num delta)), stack)
      (linkState w d initial) = _
    rw [NullaryWriter.incrementMachine (s := linkState w d initial) bound live delta stack (n+4)]
    rfl

theorem Checked.machine (h : Checked s callee arg) (w : World) (d : Display) (k : Nat) :
    Machine.call k callee .undef [.num arg] (linkState w d s) =
      if k < h.machineCost then .fuel else .ok h.value (linkState w d h.post) := by
  obtain ⟨v, post, mc, ec, _, saved⟩ := h
  cases saved with
  | @ret a o label self params stmts body site closed inner initial post steps levels cells cost depth value
      target found plain code arity ha hn entered update read height =>
    subst callee
    have entry := FunctionEntry.enter_from_probe w d arity ha hn
      (by cases update <;> rfl) (by cases update <;> rfl) (by cases update <;> rfl) entered
    have expr : Machine.Evaluates (linkState w d post) inner body cost v (linkState w d post) :=
      read.read (fun _ mem => by cases mem) (fun _ _ => rfl)
    have obj : (linkState w d s).objAt a = some o := found
    have step (n : Nat) : Machine.call (n+cost+steps+3) (.obj a) .undef [.num arg] (linkState w d s) =
        (Machine.run n (.ret (.val v), [.retStmt, .stmtsRest inner []]) >>=
          Machine.Ret.flow? >>= Flow.functionResult) (linkState w d post) := by
      rw [Machine.call_local obj plain code rfl rfl (n+cost+steps+2) .undef [.num arg]]
      change (enterFunction (.mk label .normal self params stmts site) closed .undef [.num arg] >>= fun e =>
        Machine.run (n+cost+steps+2) (.stmts e stmts, []) >>= Machine.Ret.flow? >>= Flow.functionResult) _ = _
      rw [M.bind_apply, entry]
      change (Machine.run (n+cost+steps+2) (.stmts inner stmts, []) >>=
        Machine.Ret.flow? >>= Flow.functionResult) (linkState w d initial) = _
      simp only [M.bind_apply]
      rw [update.machine w d, expr [.retStmt, .stmtsRest inner []] n]
    dsimp only
    by_cases low : k < steps+cost+6
    · rw [ite_eq_left low]
      have short : Machine.call (2+cost+steps+3) (.obj a) .undef [.num arg] (linkState w d s) = .fuel := by
        rw [step]; rfl
      exact ((Machine.Suspending.mono k (2+cost+steps+3) (by omega)).call (.obj a) .undef [.num arg]
        (linkState w d s)).elim id (·.trans short)
    · rw [ite_eq_right low, show k = (k-(steps+cost+6)+3)+cost+steps+3 by omega, step]
      rfl

end EsmSplit.Approaches.Operations.NumericCall

end

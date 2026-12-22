module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.PrimitiveLiteral
public import EsmSplit.CoreJS.Machine.MachineExpression
import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.Machine.MachineCall

public section

namespace Debundle.Checker.SharedPrefix

open CoreJS CoreJS.Machine

variable {w : World}

/-- Writing a live mutable binding preserves every other part of the state. -/
theorem writeLive {env : Env} {x : Name} {dest : Addr} {s : State w} {old : Val}
    (lookup : env.vars.lookup x = some dest)
    (active : s.cellAt dest = some ⟨some old, true⟩) (v : Val) :
    writeVar env x v s = .ok () (s.assign dest v) := by
  simp only [writeVar, lookup, M.bind_apply, getState, active]
  rfl

/-- A lexical callee resolved in the reached store. Declare its cell and object once,
so prefix execution and exchange use the very same dispatch check. -/
structure ReturnCallee (s : State w) (env : Env) (f : Name) where
  src : Addr
  fn : Addr
  obj : Obj
  writable : Bool
  name : DisplayName
  self : Bool
  site : Option (Nat × Nat)
  body : Expr
  argsFree : (freeStmts [.ret body]).contains "arguments" = false
  targetFree : (freeStmts [.ret body]).contains newTargetName = false
  closed : Env
  linked : env.vars.lookup f = some src
  cell : s.cellAt src = some ⟨some (.obj fn), writable⟩
  found : s.objAt fn = some obj
  plain : obj.proxy = none
  code : obj.code = some (.closure (.mk name .normal self [] [.ret body] site) closed [])

def returnCallee? (s : State w) (env : Env) (f : Name) : Option (ReturnCallee s env f) := do
  let ⟨src, linked⟩ ← (env.vars.lookup f).attach
  match cell : s.cellAt src with
  | some ⟨some (.obj fn), writable⟩ =>
    let ⟨obj, found⟩ ← (s.objAt fn).attach
    match plain : obj.proxy, code : obj.code with
    | none, some (.closure (.mk name .normal self [] [.ret body] site) closed []) =>
      if h : (freeStmts [.ret body]).contains "arguments" = false ∧
          (freeStmts [.ret body]).contains newTargetName = false then
        return ⟨src, fn, obj, writable, name, self, site, body, h.1, h.2, closed, linked, cell, found, plain, code⟩
      else none
    | _, _ => none
  | _ => none

theorem pureEntry {body : Expr} {name : DisplayName} {self : Bool} {site : Option (Nat × Nat)}
    (closed : Env) (ha : (freeStmts [.ret body]).contains "arguments" = false)
    (hn : (freeStmts [.ret body]).contains newTargetName = false) :
    (enterFunction (.mk name .normal self [] [.ret body] site) closed .undef [] : M w Env) =
      pure {closed with this := .undef} := by
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, Func.kind, Func.body, ha, hn,
    Bool.and_false, Bool.false_eq_true, ↓reduceIte]
  rfl

theorem returnCall {s : State w} {a : Addr} {o : Obj} {body : Expr} {name : DisplayName}
    {self : Bool} {site : Option (Nat × Nat)} {closed : Env} {v : Val} {cost : Nat}
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret body] site) closed []))
    (ha : (freeStmts [.ret body]).contains "arguments" = false)
    (hn : (freeStmts [.ret body]).contains newTargetName = false)
    (read : Machine.Evaluates s {closed with this := .undef} body cost v s) (fuel : Nat) :
    Machine.call fuel (.obj a) .undef [] s = if fuel < cost+6 then .fuel else .ok v s := by
  let env : Env := {closed with this := .undef}
  have step (n : Nat) : Machine.call (n+cost+3) (.obj a) .undef [] s =
      (Machine.run n (.ret (.val v), [.retStmt, .stmtsRest env []]) >>= Ret.flow? >>= Flow.functionResult) s := by
    rw [Machine.call_local found plain code rfl rfl (n+cost+2) .undef []]
    change (enterFunction (.mk name .normal self [] [.ret body] site) closed .undef [] >>= fun inner =>
      Machine.run (n+cost+2) (.stmts inner [.ret body], []) >>= Ret.flow? >>= Flow.functionResult) s = _
    rw [pureEntry closed ha hn, pure_bind]
    change (Machine.run (n+cost) (.expr env body, [.retStmt, .stmtsRest env []]) >>= Ret.flow? >>= Flow.functionResult) s = _
    simp only [M.bind_apply]
    rw [read [.retStmt, .stmtsRest env []] n]
  by_cases low : fuel < cost+6
  · rw [ite_eq_left low]
    have short : Machine.call (2+cost+3) (.obj a) .undef [] s = .fuel := by rw [step]; rfl
    exact ((Machine.Suspending.mono fuel (2+cost+3) (by omega)).call (.obj a) .undef [] s).elim id (·.trans short)
  · rw [ite_eq_right low, show fuel = (fuel-(cost+6)+3)+cost+3 by omega, step]
    rfl

/-- Once the initializer returns, the declaration frame performs the binding
operation and propagates its outcome, including a failed assignment. -/
theorem finish (env : Env) (kind : DeclKind) (x : Name) (v : Val) (n : Nat) :
    (Machine.run (n+3) (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow? : M w Flow) =
      ((if kind == .var then writeVar env x v else initVar env x v) >>= fun _ => pure .normal) := by
  let complete (m : M w Unit) :=
    (Next.over [] <$> guarded (do m; give (.flow .normal))) >>=
      Machine.run (n+2) >>= Ret.flow?
  have done (m : M w Unit) : complete m = (m >>= fun _ => pure .normal) := by
    funext s
    simp only [complete, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases m s <;> rfl
  cases kind with
  | var => exact done (writeVar env x v)
  | let_ | «const» => exact done (initVar env x v)

theorem value_ok {s t : State w} {m : M w Val} {v : Val} (ok : m s = .ok v t)
    (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) t := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

/-- ArgumentListEvaluation with a checked value list and transition count.
An ordinary operand is evaluated even when the function ignores it. -/
@[expose] def Arguments (s : State w) (env : Env) (es : List Expr) (vs : List Val) (ticks : Nat) : Prop :=
  ∀ k n, Machine.run (n+ticks) (.args env es, k) s = Machine.run n (.ret (.vals vs), k) s

theorem Arguments.empty {s : State w} {env} : Arguments s env [] [] 1 := fun _ _ => rfl

theorem Arguments.single {s : State w} {env e v ticks}
    (plain : e.argument.1 = false) (read : Evaluates s env e ticks v s) :
    Arguments s env [e] [v] (ticks+4) := by
  intro k n
  rw [show n+(ticks+4) = n+3+ticks+1 by omega]
  change Machine.run (n+3+ticks) (.expr env e.argument.2, .argHead env e.argument.1 [] :: k) s = _
  rw [plain, show e.argument.2 = e by cases e <;> first | rfl | simp [Expr.argument] at plain, read]
  rfl

/-- Eliminate saved argument-list evidence at one continuation and budget.
Keep this projection public so clients can compose it without unfolding the
argument proof's module-private representation. -/
@[expose] def Arguments.at {s : State w} {env : Env} {es : List Expr} {vs : List Val}
    {ticks : Nat} (args : Arguments s env es vs ticks) (k : List Frame) (n : Nat) :
    Machine.run (n+ticks) (.args env es, k) s = Machine.run n (.ret (.vals vs), k) s :=
  (show ∀ k n, Machine.run (n+ticks) (.args env es, k) s =
    Machine.run n (.ret (.vals vs), k) s from args) k n

/-- Save the callee before evaluating the arguments. After dispatch,
initialize the destination in the returned store. -/
theorem callBudget {s t : State w} {src : Addr} {env : Env} {f : Name} {callee v : Val} {mutable : Bool}
    {cost ticks : Nat} {es : List Expr} {vs : List Val} (enough : 3 ≤ cost) (linked : env.vars.lookup f = some src)
    (cell : s.cellAt src = some ⟨some callee, mutable⟩) (args : Arguments s env es vs ticks)
    (dispatch : ∀ k, Machine.call k callee .undef vs s = if k < cost then .fuel else .ok v t)
    (x : Name) (fuel : Nat) :
    Machine.execStmt fuel env (.decl .const x (.call (.var f) es)) s =
      if fuel < cost + ticks + 5 then .fuel else (initVar env x v >>= fun _ => pure .normal) t := by
  have read : readVar env f s = .ok callee s := by
    simp only [readVar, linked, M.bind_apply, getState, cell]
    rfl
  let stack := [Frame.declStmt env .const x]
  have step (k : Nat) :
      Machine.execStmt (k+ticks+5) env (.decl .const x (.call (.var f) es)) s =
        if k < cost then .fuel else (initVar env x v >>= fun _ => pure .normal) t := by
    rw [show k+ticks+5 = k+1+ticks+1+1+1+1 by omega]
    change (Machine.run (k+1+ticks+1+1+1) (.expr env (.call (.var f) es), stack) >>= Ret.flow?) s = _
    rw [M.bind_apply, ((Evaluates.named read).beforeArguments es stack (k+1+ticks)).1, args, ← M.bind_apply]
    have resume : (Machine.run (k+1) (.ret (.vals vs), .callArgs callee .undef :: stack) : M w Ret) =
        ((Next.over stack <$> guarded (do give (.val (← Machine.call k callee .undef vs)))) >>=
          Machine.run k) := by
      -- The suspension check distinguishes a singleton list for await.
      match vs with
      | [] | [_] | _ :: _ :: _ => rfl
    rw [resume]
    have called := dispatch k
    by_cases low : k < cost
    · rw [ite_eq_left low] at called ⊢
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, called]
    · rw [ite_eq_right low] at called ⊢
      simp only [M.bind_apply, value_ok called]
      have done := congrFun (finish (w := w) env .const x v (k-3)) t
      rw [show k-3+3 = k by omega] at done
      simpa only [stack, show (DeclKind.const == DeclKind.var) = false by decide,
        Bool.false_eq_true, ↓reduceIte, M.bind_apply] using done
  by_cases low : fuel < cost+ticks+5
  · rw [ite_eq_left low]
    have short := step (cost-1)
    rw [ite_eq_left (by omega)] at short
    have le : (Machine.execStmt fuel env (.decl .const x (.call (.var f) es)) : M w Flow) ⊑
        Machine.execStmt (cost-1+ticks+5) env (.decl .const x (.call (.var f) es)) :=
      M.le_bind ((Machine.Suspending.mono _ _ (by omega)).run _) (fun _ => M.le_refl _)
    exact (le s).elim id (·.trans short)
  · rw [ite_eq_right low, show fuel = fuel-(ticks+5)+ticks+5 by omega, step, ite_eq_right (by omega)]

/-- PutValue on a live writable binding, followed by the expression
statement and final return. A terminal fuel result carries no partial store. -/
theorem finishPut {env : Env} {x : Name} {c : Addr} {s : State w} {old : Val}
    (linked : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some old, true⟩)
    (v : Val) (fuel : Nat) :
    (Machine.run fuel (.ret (.val v), [.assignPut env (.name x), .exprStmt]) >>= Ret.flow?) s =
      if fuel < 3 then .fuel else .ok .normal (s.assign c v) := by
  match fuel with
  | 0 => rfl
  | k+1 =>
    change ((Next.over [.exprStmt] <$> guarded (do writeVar env x v; give (.val v))) >>=
      Machine.run k >>= Ret.flow?) s = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, writeLive linked live v]
    match k with
    | 0 | 1 | k+2 => rfl

/-- Resolve the name reference before the one-tick read. The pending
PutValue and discard frames consume the last three ticks. -/
theorem assignReadBudget {env : Env} {x : Name} {c : Addr} {s : State w} {old : Val} {rhs : Expr} {v : Val}
    (linked : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some old, true⟩)
    (read : ∀ k n, Machine.run (n+1) (.expr env rhs, k) s = Machine.run n (.ret (.val v), k) s)
    (fuel : Nat) :
    Machine.execStmt fuel env (.expr (.assign (.var x) rhs)) s =
      if fuel < 8 then .fuel else .ok .normal (s.assign c v) := by
  match fuel with
  | 0 | 1 | 2 | 3 | 4 => rfl
  | k+5 =>
    calc
      _ = (if k < 3 then .fuel else .ok .normal (s.assign c v)) := by
        change (Machine.run (k+1) (.expr env rhs, [.assignPut env (.name x), .exprStmt]) >>= Ret.flow?) s = _
        rw [M.bind_apply, read, ← M.bind_apply]
        exact finishPut linked live v k
      _ = _ := by
        by_cases low : k < 3
        · rw [ite_eq_left low, ite_eq_left (show k+5 < 8 by omega)]
        · rw [ite_eq_right low, ite_eq_right (show ¬k+5 < 8 by omega)]

/-- A literal assignment has no additional read obligation. -/
theorem assignBudget {env : Env} {x : Name} {c : Addr} {s : State w} {old : Val} {rhs : Expr} {v : Val}
    (linked : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some old, true⟩)
    (lit : rhs.literalValue? = some v) (fuel : Nat) :
    Machine.execStmt fuel env (.expr (.assign (.var x) rhs)) s =
      if fuel < 8 then .fuel else .ok .normal (s.assign c v) := by
  refine assignReadBudget linked live ?_ fuel
  intro k n
  cases rhs <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;>
    subst lit <;> rfl

/-- Reading a live alias leaves the state intact for the declaration frame. -/
theorem aliasInitializer {s : State w} {env : Env} {f : Name} {v : Val}
    (read : readVar env f s = .ok v s) (kind : DeclKind) (x : Name) (n : Nat) :
    Machine.execStmt (n+8) env (.decl kind x (.var f)) s =
      ((if kind == .var then writeVar env x v else initVar env x v) >>= fun _ => pure .normal) s := by
  let stack := [Frame.declStmt env kind x]
  change ((Next.over stack <$> guarded (do give (.val (← readVar env f)))) >>=
    Machine.run (n+6) >>= Ret.flow?) s = _
  simp only [M.bind_apply, value_ok read]
  have done := congrFun (finish (w := w) env kind x v (n+3)) s
  simp only [M.bind_apply] at done
  exact done

end Debundle.Checker.SharedPrefix

end

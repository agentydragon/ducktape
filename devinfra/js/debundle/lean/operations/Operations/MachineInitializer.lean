module

public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.PrimitiveLiteral
import EsmSplit.CoreJS.MachineCall

public section

namespace EsmSplit.Approaches.Operations.SharedPrefix

open CoreJS CoreJS.Machine

variable {w : World}

/-- Writing a live mutable binding preserves every other part of the state. -/
theorem writeLive {env : Env} {x : Name} {dest : Addr} {s : State w} {old : Val}
    (lookup : env.vars.lookup x = some dest)
    (active : s.cellAt dest = some ⟨some old, true⟩) (v : Val) :
    writeVar env x v s = .ok () (s.assign dest v) := by
  simp only [writeVar, lookup, M.bind_apply, getState, active]
  rfl

private theorem constant {s : State w} {a : Addr} {o : Obj} {name : DisplayName}
    {site : Option (Nat × Nat)} {self : Bool} {value : Float} {closed : Env}
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (fuel : Nat) :
    Machine.call fuel (.obj a) .undef [] s =
      if fuel < 7 then .fuel else .ok (.num value) s := by
  cases fuel with
  | zero => rfl
  | succ n =>
    rw [Machine.call_local found plain code rfl rfl n .undef []]
    match n with
    | 0 | 1 | 2 | 3 | 4 | 5 | _ + 6 => rfl

/-- A lexical callee resolved in the reached store. Declare its cell and object once,
so prefix execution and exchange use the very same dispatch check. -/
structure ConstantCallee (s : State w) (env : Env) (f : Name) where
  src : Addr
  fn : Addr
  obj : Obj
  writable : Bool
  name : DisplayName
  self : Bool
  site : Option (Nat × Nat)
  value : Float
  closed : Env
  linked : env.vars.lookup f = some src
  cell : s.cellAt src = some ⟨some (.obj fn), writable⟩
  found : s.objAt fn = some obj
  plain : obj.proxy = none
  code : obj.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed [])

def constantCallee? (s : State w) (env : Env) (f : Name) : Option (ConstantCallee s env f) := do
  let ⟨src, linked⟩ ← (env.vars.lookup f).attach
  match cell : s.cellAt src with
  | some ⟨some (.obj fn), writable⟩ =>
    let ⟨obj, found⟩ ← (s.objAt fn).attach
    match plain : obj.proxy, code : obj.code with
    | none, some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []) =>
      return ⟨src, fn, obj, writable, name, self, site, value, closed, linked, cell, found, plain, code⟩
    | _, _ => none
  | _ => none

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

theorem value_ok {s : State w} {m : M w Val} {v : Val} (ok : m s = .ok v s)
    (k : List Frame) :
    (Next.over k <$> guarded (do give (.val (← m)))) s = .ok (.ret (.val v), k) s := by
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, ok]
  rfl

/-- The suspending machine itself performs just this initialization, even
with jobs pending. The proof inspects the live callee at the call site. -/
theorem constantBudget {s : State w} {a src : Addr} {o : Obj} {env : Env} {f : Name}
    {name : DisplayName} {site : Option (Nat × Nat)} {self mutable : Bool} {value : Float} {closed : Env}
    (linked : env.vars.lookup f = some src)
    (cell : s.cellAt src = some ⟨some (.obj a), mutable⟩)
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (x : Name) (fuel : Nat) :
    Machine.execStmt fuel env (.decl .const x (.call (.var f) [])) s =
      if fuel < 13 then .fuel else (initVar env x (.num value) >>= fun _ => pure .normal) s := by
  have read : readVar env f s = .ok (.obj a) s := by
    simp only [readVar, linked, M.bind_apply, getState, cell]
    rfl
  let stack := [Frame.declStmt env .const x]
  match fuel with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    change ((Next.over (.callCallee env [] :: stack) <$> guarded (do give (.val (← readVar env f)))) >>=
      Machine.run n >>= Ret.flow?) s = _
    simp only [M.bind_apply, value_ok read]
    match n with
    | 0 | 1 | 2 => rfl
    | k + 3 =>
      change ((Next.over stack <$> guarded (do give (.val (← Machine.call k (.obj a) .undef [])))) >>=
        Machine.run k >>= Ret.flow?) s = _
      have called := constant found plain code k
      by_cases low : k < 7
      · rw [ite_eq_left low] at called
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, called,
          ite_eq_left (show k+3+3 < 13 by omega)]
      · rw [ite_eq_right low] at called
        simp only [M.bind_apply, value_ok called, ite_eq_right (show ¬k+3+3 < 13 by omega)]
        have done := congrFun (finish (w := w) env .const x (.num value) (k-3)) s
        rw [show k-3+3 = k by omega] at done
        simpa only [stack, show (DeclKind.const == DeclKind.var) = false by decide,
          Bool.false_eq_true, ↓reduceIte, M.bind_apply] using done

theorem constantInitializer {s : State w} {a src : Addr} {o : Obj} {env : Env} {f : Name}
    {name : DisplayName} {site : Option (Nat × Nat)} {self mutable : Bool} {value : Float} {closed : Env}
    (linked : env.vars.lookup f = some src)
    (cell : s.cellAt src = some ⟨some (.obj a), mutable⟩)
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (x : Name) (n : Nat) :
    Machine.execStmt (n+16) env (.decl .const x (.call (.var f) [])) s =
      (initVar env x (.num value) >>= fun _ => pure .normal) s := by
  simpa only [ite_eq_right (show ¬n+16 < 13 by omega)] using
    constantBudget linked cell found plain code x (n+16)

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

end EsmSplit.Approaches.Operations.SharedPrefix

end

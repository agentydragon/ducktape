module

public import Operations.Machine.Declaration
public import Operations.Machine.Region
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.Machine.MachineExpression
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.MachineLiteralBudget

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World} {s t : State w} {a : Addr} {data : RegExpData}

theorem regexp (made : alloc (regexpObject data) s = .ok a t)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run (n+2) (.expr env (.regexp data), k) s =
      Machine.run (n+1) (.ret (.val (.obj a)), k) t := by
  change ((Next.over k <$> guarded (do give (.val (.obj (← alloc (regexpObject data)))))) >>=
    Machine.run (n+1)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- Resolve the write in the state *after* allocation. A lexical
initializer must target a fresh cell of its own declaration kind. -/
inductive Destination (t : State w) (dest : Addr) : DeclKind → Prop where
  | mutable {old : Val} (live : t.cellAt dest = some ⟨some old, true⟩) : Destination t dest .var
  | constant (fresh : t.cellAt dest = some ⟨none, false⟩) : Destination t dest .const
  | localLet (fresh : t.cellAt dest = some ⟨none, true⟩) : Destination t dest .let_

theorem Destination.transport {r : State World.probe} {dest kind} (h : Destination r dest kind)
    (w : World) (d : Display) : Destination (linkState w d r) dest kind := by
  cases h with
  | mutable live => exact .mutable live
  | constant fresh => exact .constant fresh
  | localLet fresh => exact .localLet fresh

private theorem boundary {env : Env} {x : Name} {e : Expr} {dest : Addr} {kind : DeclKind}
    (bound : env.vars.lookup x = some dest) (target : Destination t dest kind)
    (v : Val) (cost n : Nat)
    (step : ∀ k, Machine.run (n+cost) (.expr env e, k) s =
      Machine.run (n+1) (.ret (.val v), k) t) :
    Machine.execStmt (n+cost+1) env (.decl kind x e) s =
      if n = 0 then .fuel else .ok .normal (t.assign dest v) := by
  have write : (if kind == .var then writeVar env x v else initVar env x v) t =
      .ok () (t.assign dest v) := by
    cases target with
    | mutable live =>
      change writeVar env x v t = _
      simp only [writeVar, bound, M.bind_apply, getState, live]
      rfl
    | constant _ | localLet _ =>
      change initVar env x v t = _
      rw [initVar, bound]
      rfl
  change (Machine.run (n+cost) (.expr env e, [.declStmt env kind x]) >>= Ret.flow?) s = _
  rw [M.bind_apply, step, ← M.bind_apply]
  cases kind with
  | var =>
    change writeVar env x v t = _ at write
    change ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>=
      Machine.run n >>= Ret.flow?) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
    cases n <;> rfl
  | let_ | const =>
    change initVar env x v t = _ at write
    change ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>=
      Machine.run n >>= Ret.flow?) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
    cases n <;> rfl

/-- An initializer publishes the object only after allocation. Check
the binding in that state and use exhaustion one tick below completion. -/
@[expose] def allocated {worlds : World → Prop} {s t : State World.probe} {id : Nat}
    {env : Env} {x : Name} {e : Expr} {o : Obj} {dest a : Addr} {kind : DeclKind}
    (bound : env.vars.lookup x = some dest)
    (made : alloc o {s with region := id+1} = .ok a t)
    (target : Destination t dest kind) (cost : Nat)
    (step : ∀ {w : World}, worlds w → ∀ {r t : State w} {a : Addr},
      alloc o r = .ok a t → ∀ k n,
        Machine.run (n+cost) (.expr env e, k) r = Machine.run (n+1) (.ret (.val (.obj a)), k) t) :
    MachineDeclaration.BudgetFor worlds s (id, .decl kind x e, env) :=
  ⟨cost+2, {t.assign dest (.obj a) with region := 0}, by
    intro fuel w hw d
    have linked := wi_alloc (display := d) w o {s with region := id+1}
    rw [made, transportResult] at linked
    have run (n : Nat) : CoreJS.inRegion id (Machine.execStmt (n+cost+1) env (.decl kind x e))
        (linkState w d s) = if n = 0 then .fuel
          else .ok .normal (linkState w d {t.assign dest (.obj a) with region := 0}) := by
      have one := boundary (s := {linkState w d s with region := id+1})
        (t := linkState w d t) (e := e)
        bound (target.transport w d) (.obj a) cost n (fun k => step hw linked k n)
      simp only [CoreJS.inRegion, modifyState, M.bind_apply, one]
      cases n <;> rfl
    simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
    by_cases low : fuel < cost+2
    · rw [ite_eq_left low]
      have small := run 0
      rw [ite_eq_left rfl] at small
      exact Machine.Suspending.unitStep_fuel_of_le (by omega) small
    · rw [ite_eq_right low, show fuel = fuel - (cost+1) + cost + 1 by omega, run,
        ite_eq_right (by omega)]⟩

structure Plain (e : Expr) where
  value : Val
  cost : Nat
  notFunc : ∀ f, e ≠ .func f
  arg : e.argument = (false, e)
  operand : ∀ w r env, MachineRegion.Operand w r (fun _ => False) env e
  run : ∀ {w} (s : State w) env, Evaluates s env e cost value s

/-- Literal unary operators take two additional transitions: enter the
operand, then apply the operator on return. -/
def plain? (s : State World.probe) : (e : Expr) → Option (Plain e)
  | .unary op a => do
    let .isTrue safe := (inferInstance : Decidable (localUnaryOperand op a = true)) | none
    let x ← plain? s a
    let ⟨.num num, hv⟩ := (⟨x.value, rfl⟩ : {v // x.value = v}) | none
    match ok : unop s op (.num num) with
    | .ok v =>
      return ⟨v, x.cost + 2, (by intro f h; cases h), rfl, fun w r env => MachineRegion.Operand.unary
        (by rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> decide) (x.operand w r env), by
        intro w t env k n
        have enter : Machine.run (n + (x.cost + 2)) (.expr env (.unary op a), k) t =
            Machine.run (n+1+x.cost) (.expr env a, .unaryOperand op :: k) t := by
          rw [show n + (x.cost + 2) = n+1+x.cost+1 by omega]
          rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> rfl
        rw [enter, x.run]
        have result : unop t op x.value = .ok v := by
          rw [hv]
          rcases localUnaryOperand_ops safe with rfl | rfl | rfl <;> exact ok
        change ((Next.over k <$> guarded (do give (.val (← lift (unop (← getState) op x.value))))) >>=
          Machine.run n) t = _
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, getState, result]
        rfl⟩
    | _ => none
  | e => do
    let ⟨v,lit⟩ ← e.literalValue?.attach
    return ⟨v, 1, by intro f h; subst e; contradiction, by cases e <;> first | rfl | contradiction,
      fun _ _ _ => MachineRegion.Operand.literal lit, fun s env k n => congrFun (literalStep lit env k n) s⟩

/-- Closed numeric initializers read no cell. They can be replayed
after an arbitrary successful prefix, even across suspension. -/
structure Numeric (env : Env) (e : Expr) where
  value : Float
  cost : Nat
  read : ∀ {w} (s : State w), MachineProjection.Reads s env e cost (.num value)

def numeric? (env : Env) (e : Expr) : Option (Numeric env e) := do
  let s := initialState World.probe 0 []
  if e matches .unary .. then
    let u ← plain? s e
    let ⟨.num v, eq⟩ := (⟨u.value, rfl⟩ : {v // u.value = v}) | none
    return ⟨v, u.cost, fun t => eq ▸ u.run t env⟩
  let u ← MachineProjection.intrinsic? [] s env e
  let .isTrue closed := (inferInstance : Decidable (u.cells = [])) | none
  let ⟨.num v, eq⟩ := (⟨u.value, rfl⟩ : {v // u.value = v}) | none
  return ⟨v, u.cost, by
    intro w t
    rw [← eq]
    exact u.derivation.read (by simp [StableIntrinsic.Worlds])
      (by simp [MachineProjection.Preserves, closed])⟩

private structure Items (es : List Expr) where
  values : List Val
  cost : Nat
  run : ∀ {w} (s : State w) env k n, Machine.run (n+cost) (.args env es, k) s =
    Machine.run n (.ret (.vals values), k) s

private def items? (s : State World.probe) : (es : List Expr) → Option (Items es)
  | [] => some ⟨[], 1, fun _ _ _ _ => rfl⟩
  | e :: es => do
    let x ← plain? s e
    let xs ← items? s es
    return ⟨x.value :: xs.values, xs.cost+x.cost+3, by
      intro w t env k n
      rw [show n + (xs.cost+x.cost+3) = n+1+xs.cost+1+x.cost+1 by omega]
      change Machine.run (n+1+xs.cost+1+x.cost)
        (.expr env e.argument.2, .argHead env e.argument.1 es :: k) t = _
      rw [x.arg]
      change Machine.run (n+1+xs.cost+1+x.cost)
        (.expr env e, .argHead env false es :: k) t = _
      rw [x.run]
      change Machine.run (n+1+xs.cost) (.args env es, .argTail [x.value] :: k) t = _
      rw [xs.run]
      match xs.values with
      | [] | [_] | _ :: _ :: _ => rfl⟩

private def varObject? (s : State World.probe) (id : Nat) (env : Env) (x : Name)
    (e : Expr) (o : Obj) (cost : Nat)
    (step : ∀ {w : World} {r t : State w} {a : Addr}, alloc o r = .ok a t → ∀ k n,
        Machine.run (n+cost) (.expr env e, k) r = Machine.run (n+1) (.ret (.val (.obj a)), k) t) :
    Option (MachineDeclaration.Budget s (id, .decl .var x e, env)) := do
  let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
  match made : alloc o {s with region := id+1} with
  | .ok _ t =>
    match live : t.cellAt dest with
    | some ⟨some _, true⟩ => return allocated bound made (.mutable live) cost (fun _ => step)
    | _ => none
  | _ => none

def check? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl .var x (.regexp data), env) =>
    varObject? s id env x (.regexp data) (regexpObject data) 2 (fun h => regexp h env)
  | (id, .decl .var x (.arr es), env) => do
    let xs ← items? s es
    varObject? s id env x (.arr es) (arrayObject xs.values) (xs.cost+3) (by
      intro w r t a made k n
      rw [show n+(xs.cost+3) = n+2+xs.cost+1 by omega]
      change Machine.run (n+2+xs.cost) (.args env es, .arrayDone :: k) r = _
      rw [xs.run]
      have resumeStep (vs : List Val) : Machine.run (n+2) (.ret (.vals vs), .arrayDone :: k) r =
          ((Next.over k <$> guarded (do give (.val (.obj (← alloc (arrayObject vs)))))) >>=
            Machine.run (n+1)) r := by
        match vs with | [] | [_] | _ :: _ :: _ => rfl
      rw [resumeStep]
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
      rfl)
  | _ => none

end EsmSplit.Approaches.Operations.MachineLiteralBudget
end

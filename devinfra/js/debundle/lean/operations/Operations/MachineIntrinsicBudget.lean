module

public import Operations.MachineDeclaration
public import Operations.MachineProjection
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.MachineIntrinsicBudget

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineProjection

/-- At nine ticks the declaration enters, reads the property in seven
transitions and performs the live write. The stop still needs one tick. -/
private theorem boundary {w : World} {s : State w} {env : Env} {x : Name} {e : Expr}
    {dest : Addr} {old v : Val} (bound : env.vars.lookup x = some dest)
    (live : s.cellAt dest = some ⟨some old, true⟩) (read : Reads s env e 7 v) (n : Nat) :
    Machine.execStmt (n+9) env (.decl .var x e) s =
      if n = 0 then .fuel else .ok .normal (s.assign dest v) := by
  have write : writeVar env x v s = .ok () (s.assign dest v) := by
    simp only [writeVar, bound, M.bind_apply, getState, live]
    rfl
  change (Machine.run (n+1+7) (.expr env e, [.declStmt env .var x]) >>= Ret.flow?) s = _
  rw [M.bind_apply, read, ← M.bind_apply]
  change ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>=
    Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  cases n <;> rfl

/-- A lexical initializer needs its linked cell; var assignment must also
find an initialized writable binding in the reached store. -/
inductive Access (s : State w) (dest : Addr) : DeclKind → Prop where
  | var {old} (live : s.cellAt dest = some ⟨some old, true⟩) : Access s dest .var
  | lexical {kind} (lex : kind ≠ .var) (existsCell : (s.cellAt dest).isSome) : Access s dest kind

private def access? (s : State World.probe) (dest : Addr) (kind : DeclKind) :
    Option (PLift (Access s dest kind)) := do
  if h : kind = .var then
    match live : s.cellAt dest with
    | some ⟨some _, true⟩ => return ⟨h ▸ .var live⟩
    | _ => none
  else
    let .isTrue present := (inferInstance : Decidable ((s.cellAt dest).isSome = true)) | none
    return ⟨.lexical h present⟩

private theorem declBoundary {env : Env} {s : State w} {x : Name} {e : Expr} {k : DeclKind}
    {id dest v} (bound : env.vars.lookup x = some dest) (access : Access s dest k)
    (read : Reads {s with region := id+1} env e 7 v) (n : Nat) :
    CoreJS.inRegion id (Machine.execStmt (n+9) env (.decl k x e)) s =
      if n = 0 then .fuel else .ok .normal {s.assign dest v with region := 0} := by
  cases access with
  | var live =>
    have step := boundary bound (by exact live) read n
    simp only [CoreJS.inRegion, modifyState, M.bind_apply, step]
    cases n <;> rfl
  | lexical lex _ =>
    have step : Machine.execStmt (n+9) env (.decl k x e) {s with region := id+1} =
        (Machine.run (n+1) (.ret (.val v), [.declStmt env k x]) >>= Ret.flow?) {s with region := id+1} := by
      change (Machine.run (n+1+7) (.expr env e, [.declStmt env k x]) >>= Ret.flow?) _ = _
      rw [M.bind_apply, read, ← M.bind_apply]
    have finish : (Machine.run (n+1) (.ret (.val v), [.declStmt env k x]) : M w Ret) =
        ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>= Machine.run n) := by
      cases k <;> first | contradiction | rfl
    simp only [CoreJS.inRegion, modifyState, M.bind_apply, step, finish, initVar, bound]
    cases n <;> rfl

structure Capture (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x : Name) (e : Expr) (kind : DeclKind := .var) where
  dest : Addr
  value : Val
  bound : env.vars.lookup x = some dest
  access : Access s dest kind
  descriptor : ∃ entry ∈ HostPromise.intrinsics ps, e = entry.readExpr ∧ entry.DirectRead
  budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl kind x e, env)
  cost : budget.threshold = 10
  written : budget.next = {s.assign dest value with region := 0}

/-- Only direct descriptor reads in the effective promise list qualify.
No claim is made about invoking the resulting value. -/
def capture? (ps : List HostPromise) (s : State World.probe) (id : Nat) (env : Env)
    (x : Name) (e : Expr) (kind : DeclKind := .var) : Option (Capture ps s id env x e kind) := do
  let some dest := (env.vars.lookup x).attach | none
  let ⟨access⟩ ← access? s dest.val kind
  (HostPromise.intrinsics ps).attach.findSome? fun ⟨entry, mem⟩ => do
    let ⟨same⟩ ← entry.readMatch e
    let ⟨direct⟩ ← entry.directRead?
    let v := entry.property.value.val
    return ⟨dest.val, v, dest.property, access,
      ⟨entry, mem, same, direct⟩, ⟨10, {s.assign dest.val v with region := 0}, by
      intro fuel w hw d
      have read : Reads {linkState w d s with region := id+1} env e 7 v := by
        rw [same]
        exact Reads.intrinsic (HostPromise.intrinsics_worlds hw entry mem) direct
      have run (n : Nat) : CoreJS.inRegion id (Machine.execStmt (n+9) env (.decl kind x e)) (linkState w d s) =
          if n = 0 then .fuel else .ok .normal (linkState w d {s.assign dest.val v with region := 0}) := by
        apply declBoundary dest.property _ read
        cases access with
        | var live => exact .var live
        | lexical lex present => exact .lexical lex present
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
      by_cases low : fuel < 10
      · rw [ite_eq_left low]
        have small := run 0
        rw [ite_eq_left rfl] at small
        exact Machine.Suspending.unitStep_fuel_of_le (by omega) small
      · rw [ite_eq_right low, show fuel = fuel - 9 + 9 by omega, run, ite_eq_right (by omega)]⟩, rfl, rfl⟩

end EsmSplit.Approaches.Operations.MachineIntrinsicBudget

end

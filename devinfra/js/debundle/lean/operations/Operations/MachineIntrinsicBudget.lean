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

structure Capture (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x : Name) (e : Expr) where
  dest : Addr
  value : Val
  bound : env.vars.lookup x = some dest
  live : ∃ old, s.cellAt dest = some ⟨some old, true⟩
  descriptor : ∃ entry ∈ HostPromise.intrinsics ps, e = entry.readExpr ∧ entry.DirectRead
  budget : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl .var x e, env)
  cost : budget.threshold = 10
  written : budget.next = {s.assign dest value with region := 0}

/-- Only direct descriptor reads in the effective promise list qualify.
No claim is made about invoking the resulting value. -/
def capture? (ps : List HostPromise) (s : State World.probe) (id : Nat) (env : Env)
    (x : Name) (e : Expr) : Option (Capture ps s id env x e) := do
  let some dest := (env.vars.lookup x).attach | none
  match active : s.cellAt dest.val with
  | some ⟨some old, true⟩ =>
    (HostPromise.intrinsics ps).attach.findSome? fun ⟨entry, mem⟩ => do
      let ⟨same⟩ ← entry.readMatch e
      let ⟨direct⟩ ← entry.directRead?
      let v := entry.property.value.val
      return ⟨dest.val, v, dest.property, ⟨old, active⟩,
        ⟨entry, mem, same, direct⟩, ⟨10, {s.assign dest.val v with region := 0}, by
        intro fuel w hw d
        have read : Reads {linkState w d s with region := id+1} env e 7 v := by
          rw [same]
          exact Reads.intrinsic (HostPromise.intrinsics_worlds hw entry mem) direct
        have run (n : Nat) : CoreJS.inRegion id (Machine.execStmt (n+9) env (.decl .var x e)) (linkState w d s) =
            if n = 0 then .fuel else .ok .normal (linkState w d {s.assign dest.val v with region := 0}) := by
          have step := boundary dest.property (old := old) (by exact active) read n
          simp only [CoreJS.inRegion, modifyState, M.bind_apply, step]
          cases n <;> rfl
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
        by_cases low : fuel < 10
        · rw [ite_eq_left low]
          have small := run 0
          rw [ite_eq_left rfl] at small
          have region : (CoreJS.inRegion id (Machine.execStmt fuel env (.decl .var x e)) : M w Flow) ⊑
              CoreJS.inRegion id (Machine.execStmt (0+9) env (.decl .var x e)) := by
            have mono := Machine.Suspending.mono (W := w) fuel (0+9) (by omega)
            unfold CoreJS.inRegion Machine.execStmt
            repeat' first | exact mono.run _ | mono_step
          exact (region (linkState w d s)).elim (fun h => h) (·.trans small)
        · rw [ite_eq_right low, show fuel = fuel - 9 + 9 by omega, run, ite_eq_right (by omega)]⟩, rfl, rfl⟩
  | _ => none

end EsmSplit.Approaches.Operations.MachineIntrinsicBudget

end

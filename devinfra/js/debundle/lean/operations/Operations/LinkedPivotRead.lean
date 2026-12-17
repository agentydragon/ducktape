module

public import Operations.MachineDeclaration
public import Operations.MachineSegments
public import Operations.MachineRegion
public import EsmSplit.CoreJS.LinkedPivotStructure

public section

namespace EsmSplit.Approaches.Operations.LinkedPivotRead

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

private theorem discard {w : World} {s : State w} {env : Env} {x : Name} {c : Addr}
    {v : Val} {mutable : Bool} (bound : env.vars.lookup x = some c)
    (live : s.cellAt c = some ⟨some v, mutable⟩) (id n : Nat) :
    CoreJS.inRegion id (Machine.execStmt n env (.expr (.var x))) s =
      if n < 4 then .fuel else .ok .normal {s with region := 0} := by
  let t := {s with region := id+1}
  have read : readVar env x t = .ok v t := by
    have cell : t.cellAt c = some ⟨some v, mutable⟩ := live
    simp only [readVar, bound, M.bind_apply, getState, cell]
    rfl
  match n with
  | 0 | 1 => rfl
  | n+2 =>
    have step := MachineProjection.Reads.named read [Frame.exprStmt] n
    have enter : Machine.execStmt (n+2) env (.expr (.var x)) t =
        (Machine.run n (.ret (.val v), [.exprStmt]) >>= Ret.flow?) t := by
      change (Machine.run (n+1) (.expr env (.var x), [.exprStmt]) >>= Ret.flow?) t = _
      simp only [M.bind_apply, step]
    dsimp only [t] at enter
    rw [inRegion_result, enter]
    match n with
    | 0 | 1 | n+2 => rfl

/-- Move an owned initializer ahead of a discarded live lexical read. Use the
declaration budget at the reached state, not the starting state of the program.
Both orders use the same fuel, including when the read itself cannot finish.
The suffix receives the same full state (including jobs and saved frames). -/
theorem crossApart {worlds : World → Prop} {w : World} (hw : worlds w) (d : Display)
    {initial reached : State World.probe} {pre : List LinkedUnit}
    {id peer : Nat} {kind : DeclKind} {name x : Name} {e : Expr} {env reader : Env}
    {c : Addr} {v : Val} {mutable : Bool}
    (owned : localPivotOk (id, .decl kind name e, env) = true)
    (away : c.region ≠ id+1)
    (budget : MachineDeclaration.BudgetFor worlds reached (id, .decl kind name e, env))
    (operand : MachineRegion.Operand w (id+1) (fun _ => False) env e)
    (bound : reader.vars.lookup x = some c) (live : reached.cellAt c = some ⟨some v, mutable⟩)
    (n : Nat) (reaches : ∀ mid, Machine.runUnits n pre (linkState w d initial) = .ok () mid →
      mid = linkState w d reached) (suffix : List LinkedUnit) :
    Machine.runUnits n (pre ++ (peer, .expr (.var x), reader) :: (id, .decl kind name e, env) :: suffix)
        (linkState w d initial) =
      Machine.runUnits n (pre ++ (id, .decl kind name e, env) :: (peer, .expr (.var x), reader) :: suffix)
        (linkState w d initial) := by
  apply MachineExchange.afterPrefix
  intro mid prefixRun
  rw [reaches mid prefixRun]
  let s := linkState w d reached
  let t := linkState w d budget.next
  let pivot := CoreJS.inRegion id (Machine.execStmt n env (.decl kind name e) : M w Flow)
  have first : pivot s = if n < budget.threshold then .fuel else .ok .normal t :=
    budget.run n w hw d
  have again : pivot {s with region := 0} = pivot s := rfl
  have read := discard (s := s) bound (show s.cellAt c = _ from live) peer n
  change ((CoreJS.inRegion peer _ >>= fun _ => pivot >>= fun _ => Machine.runUnits n suffix) s) =
    ((pivot >>= fun _ => CoreJS.inRegion peer _ >>= fun _ => Machine.runUnits n suffix) s)
  by_cases short : n < budget.threshold
  · rw [ite_eq_left short] at first
    by_cases low : n < 4 <;> simp only [M.bind_apply, read, low, ↓reduceIte, again, first]
  · rw [ite_eq_right short] at first
    obtain ⟨u, done_, eq⟩ := inRegion_ok_state first
    have loc := MachineRegion.declaration operand (localPivotOk_decl owned).2.1 kind n
    obtain ⟨H, C, hu, _⟩ := loc _ _ _ u (Sees.refl rfl) done_
    have preserved : t.cellAt c = s.cellAt c := by
      rw [eq, hu]
      change (({s with region := id+1} : State w).put (id+1) H C).cellAt c = s.cellAt c
      rw [State.cellAt_put, ite_eq_right away]
      rfl
    have root : ({t with region := 0} : State w) = t := by rw [eq]
    have read' := discard (s := t) bound (preserved.trans live) peer n
    by_cases low : n < 4 <;> simp only [M.bind_apply, read, read', low, ↓reduceIte, again, first, root]

/-- The full linked frame establishes separation for the captured read. -/
theorem cross {worlds : World → Prop} {w : World} (hw : worlds w) (d : Display)
    {initial reached : State World.probe} {pre : List LinkedUnit}
    {id peer : Nat} {kind : DeclKind} {name x : Name} {e : Expr} {env reader : Env}
    {c : Addr} {v : Val} {mutable : Bool}
    (owned : localPivotOk (id, .decl kind name e, env) = true)
    (frame : CheckedPivot initial pre [(peer, .expr (.var x), reader)] (id, .decl kind name e, env))
    (budget : MachineDeclaration.BudgetFor worlds reached (id, .decl kind name e, env))
    (operand : MachineRegion.Operand w (id+1) (fun _ => False) env e)
    (bound : reader.vars.lookup x = some c) (live : reached.cellAt c = some ⟨some v, mutable⟩)
    (n : Nat) (reaches : ∀ mid, Machine.runUnits n pre (linkState w d initial) = .ok () mid →
      mid = linkState w d reached) (suffix : List LinkedUnit) :
    Machine.runUnits n (pre ++ (peer, .expr (.var x), reader) :: (id, .decl kind name e, env) :: suffix)
        (linkState w d initial) =
      Machine.runUnits n (pre ++ (id, .decl kind name e, env) :: (peer, .expr (.var x), reader) :: suffix)
        (linkState w d initial) := by
  have away : c.region ≠ id+1 := by
    have isolated := frame.scope (peer, .expr (.var x), reader) (by simp)
    apply (isolated.2 (.cell c) ?_).1
    simp [Stmt.free, Expr.free, Env.capture, Env.nodes, bound]
  exact crossApart hw d owned away budget operand bound live n reaches suffix

end EsmSplit.Approaches.Operations.LinkedPivotRead
end

module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.EvalLiteralValue
public import EsmSplit.CoreJS.LinkedStep

public section

namespace EsmSplit.Approaches.Operations.LexicalExchange

open CoreJS CoreJS.LinkedBehavior

theorem write {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {e : Expr}
    (r : SharedPrefix.ResolvedWrite env x e) (lex : kind ≠ .var)
    {s : State w} {v : Val} (value : SharedPrefix.Source.Value s r.source v) (n : Nat) :
    unitStep (n+2) (id, .decl kind x e, env) s =
      .ok .normal {s.assign r.dest v with region := 0} := by
  obtain ⟨dest, target, rhs⟩ := r
  cases rhs with
  | literal a lit =>
    change a = v at value
    subst a
    cases kind with
    | var => contradiction
    | let_ | «const» =>
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
        execStmt, evalExpr_literalValue lit, pure_bind, initVar, target]
      rfl
  | alias input src source =>
    change ∃ mutable, s.cellAt src = some ⟨some v, mutable⟩ at value
    obtain ⟨mutable, cell⟩ := value
    have read : readVar env input {s with region := id+1} =
        .ok v {s with region := id+1} := by
      simp [readVar, source, getState, M.bind_apply, State.cellAt] at cell ⊢
      rw [cell]
      rfl
    cases kind with
    | var => contradiction
    | let_ | «const» =>
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
        CoreJS.inRegion, execStmt, evalExpr, M.bind_apply, modifyState, read, initVar, target]
      rfl

theorem short {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {e : Expr}
    (n : Nat) (s : State w) (hn : n < 2) :
    unitStep n (id, .decl kind x e, env) s = .fuel := by
  match n with
  | 0 => rfl
  | 1 => cases kind <;> rfl
  | n+2 => omega

/-- A lexical row checked against its live store by the machine also
supplies the evaluator's successful post-state. At lower recursive fuel
the declaration has not finished evaluating its right-hand side. -/
theorem postWrite {s : State World.probe} {id : Nat} {kind : DeclKind} {env : Env} {x : Name} {e : Expr}
    (r : SharedPrefix.ResolvedWrite env x e) (lex : kind ≠ .var)
    {v : Val} (value : SharedPrefix.Source.Value s r.source v) (w : World) (d : Display) (n : Nat) :
    unitStep n (id, .decl kind x e, env) (linkState w d s) =
      if n < 2 then .fuel else .ok .normal (linkState w d {s.assign r.dest v with region := 0}) := by
  match n with
  | 0 | 1 => exact short _ _ (by decide)
  | k + 2 =>
    rw [ite_eq_right (show ¬k+2 < 2 by omega)]
    have live : SharedPrefix.Source.Value (linkState w d s) r.source v := by
      cases r with
      | mk dest bound rhs => cases rhs <;> exact value
    exact write r lex live k

end EsmSplit.Approaches.Operations.LexicalExchange

end

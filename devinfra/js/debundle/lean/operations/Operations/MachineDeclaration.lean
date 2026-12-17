module

public import Operations.SharedPrefix

public section

namespace EsmSplit.Approaches.Operations.MachineDeclaration

open CoreJS CoreJS.LinkedBehavior

/-- Fuel is the absolute machine bound, including the final return. -/
structure BudgetFor (worlds : World → Prop) (s : State World.probe) (u : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, worlds w → ∀ d, CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
    if fuel < threshold then .fuel else .ok .normal (linkState w d next)

abbrev Budget := BudgetFor (fun _ => True)

/-- Both a discarded scalar and a lexical declaration enter the expression,
produce the value, resume the statement frame and return. -/
def scalar? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl kind x e, env) => do
    let .isTrue lexical := (inferInstance : Decidable (kind ≠ .var)) | none
    let some v := e.literalValue?.attach | none
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    return ⟨4, {s.assign dest.val v.val with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 => rfl
      | n + 2 =>
        have run := SharedPrefix.lexical (s := linkState w d s) (id := id) (kind := kind)
          (e := e) (v := v.val) lexical dest.property n
          (congrFun (OrderedMachine.literalTwo v.property env kind x n) _)
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, show n+2 < 4 ↔ n < 2 by omega]
        exact run⟩
  | (id, .expr (.str _), env) | (id, .expr (.num _), env) =>
    some ⟨4, {s with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 | 2 | 3 | _ + 4 => rfl⟩
  | _ => none

end EsmSplit.Approaches.Operations.MachineDeclaration

end

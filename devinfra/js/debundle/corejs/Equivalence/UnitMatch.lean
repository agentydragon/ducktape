module

public import CoreJS.Equivalence.SyntaxMatch
public import CoreJS.Modules.ProgramLink

public section

namespace CoreJS.LinkedBehavior

/-- Whether two schedules run the same statements with the same bindings, in the same order. -/
def sameUnits? : (us vs : List LinkedUnit) → Option (PLift (us = vs))
  | [], [] => some ⟨rfl⟩
  | (id, stmt, env) :: us, (id', stmt', env') :: vs =>
    if same : id = id' ∧ env = env' then do
      let ⟨code⟩ ← SyntaxMatch.stmtEq stmt stmt'
      let ⟨rest⟩ ← sameUnits? us vs
      return ⟨by rw [same.1, same.2, code, rest]⟩
    else none
  | _, _ => none

end CoreJS.LinkedBehavior

end

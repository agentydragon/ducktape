module

public import EsmSplit.CoreJS.FuelRead
public import EsmSplit.CoreJS.Runtime.Object.Access

@[expose] public section

/-! Monotonicity of primitive prototype property reads. -/

namespace CoreJS

variable {W : World}

theorem protoProp_le {call call' : Call W} (h : Call.le call call') (owner : String)
    (names : List String) (base : Val) (k : PropertyKey) :
    protoProp call owner names base k ⊑ protoProp call' owner names base k := by
  cases k <;> simp only [protoProp, protoPropWith] <;> try split
  all_goals
    first
    | exact M.le_refl _
    | exact getFrom_le h _ _ _

end CoreJS

end

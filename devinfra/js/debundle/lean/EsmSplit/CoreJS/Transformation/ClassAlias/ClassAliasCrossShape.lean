module

public import EsmSplit.CoreJS.Transformation.ClassAlias.ClassAliasCallShape
public import EsmSplit.CoreJS.PreparedUnit

@[expose] public section

namespace CoreJS.LinkedBehavior

/-- A crossing either keeps the whole captured scope outside the protected cells, or passes
the source as the first argument to a direct call. Both allocate outside the two regions. -/
inductive ClassAliasCross (r : Nat) (src : Addr) (u : PreparedUnit) where
  | ordinary (runs : u.unit.id + 1 ≠ r ∧ u.unit.id + 1 ≠ src.region)
      (safe : u.nodes.get.all (readArgumentAllowed r src) = true)
  | direct (runs : u.unit.id + 1 ≠ r ∧ u.unit.id + 1 ≠ src.region) (call : ClassAliasCall r src u.unit)

def classAliasCross? (r : Nat) (src : Addr) (u : PreparedUnit) : Option (ClassAliasCross r src u) := do
  if runs : u.unit.id + 1 ≠ r ∧ u.unit.id + 1 ≠ src.region then
    if safe : u.nodes.get.all (readArgumentAllowed r src) = true then
      return .ordinary runs safe
    let ⟨call⟩ ← classAliasCall? r src u.unit
    return .direct runs call
  else none

end CoreJS.LinkedBehavior

end

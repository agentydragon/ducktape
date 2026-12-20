module

import EsmSplit.CoreJS.Transformation.ClassAlias.ClassAliasCrossShape

open CoreJS CoreJS.LinkedBehavior

/-- Model the local names in f(alias, ...). Two spellings denote the same cell;
the argument position determines whether that cell stays reachable. -/
public def main : IO Unit := do
  let source : Addr := ⟨1, 0⟩
  let env : Env := { vars := [("f", ⟨4, 0⟩), ("first", source), ("alias", source)], this := .undef }
  let call := fun (id : Nat) (args : List Expr) =>
    PreparedUnit.ofUnit (id, .expr (.call (.var "f") args), env)
  let some (.ordinary ..) := classAliasCross? 3 source (call 1 [.str "plain"]) |
    throw (IO.userError "a call with no access to the source should cross normally")
  let some (.direct ..) := classAliasCross? 3 source (call 1 [.var "first", .str "plain"]) |
    throw (IO.userError "a call may read the source as its first argument")
  if (classAliasCross? 3 source (call 1 [.var "first", .var "alias"])).isSome then
    throw (IO.userError "the remaining arguments still capture the source through its alias")
  for id in [0, 2] do
    if (classAliasCross? 3 source (call id [.var "first"])).isSome then
      throw (IO.userError "a call may not allocate in the source or pivot region")

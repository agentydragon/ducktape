module

import Operations.Machine.ClassStatic

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let ctor := Func.mk (.fixed "C") .normal false [] []
  let name := DisplayName.fixed "C"
  let field := fun e => ClassMember.field true (.str "x") e
  let fields := [field (.num 1), field (.num 2)]
  let keys : List (Bool × PropertyKey) := [(true, .str "x"), (true, .str "x")]
  let start := {initialState World.probe 1 [] with region := 1}
  let .ok (_, c, closed) s := Machine.baseClassStart env name ctor fields start
    | throw (IO.userError "class allocation failed")
  let .isTrue own := (inferInstance : Decidable (c.region ≠ 0))
    | throw (IO.userError "class allocated in the shared region")
  let check := fun ms ks => MachineClassStatic.check? s env name false ctor ms c closed ks own
  let some ⟨t, _⟩ := check fields keys | throw (IO.userError "rejected literal static fields")
  let some obj := t.objAt c | throw (IO.userError "lost constructor")
  unless obj.props.lookup (.str "x") == some (.data (.num 2) true true true) do
    throw (IO.userError "static writes ran out of order")
  for n in [0, 1, 2] do
    match Machine.baseClassFinish (Machine.hooks World.probe n).expr env name false ctor
        fields c closed keys s with
    | .fuel => unless n < 2 do throw (IO.userError "static initializer exhausted at two ticks")
    | .ok (.obj a) _ => unless n == 2 && a == c do throw (IO.userError "wrong static completion")
    | _ => throw (IO.userError "unexpected static outcome")
  if (check [field (.var "x")] [(true, .str "x")]).isSome ||
      (check [.staticBlock ctor] []).isSome || (check fields []).isSome then
    throw (IO.userError "accepted a read, block or incomplete field list")
  unless (check [.field false (.str "x") (.var "x")] [(false, .str "x")]).isSome do
    throw (IO.userError "evaluated an instance initializer during class creation")

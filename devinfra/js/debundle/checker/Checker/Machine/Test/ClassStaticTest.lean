module

import Checker.Machine.ClassStatic

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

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
  let some ⟨_, t, _⟩ := check fields keys | throw (IO.userError "rejected literal static fields")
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
  -- Both field orders require four nested ticks. At four, the final
  -- write must win even when the slower expression runs first.
  for (first, last, expected) in [
      (Expr.num 0, Expr.unary .not (.num 1), Val.bool false),
      (Expr.unary .not (.num 1), Expr.num 2, Val.num 2),
      (Expr.unary .not (.num 1), Expr.unary .not (.num 0), Val.bool true)] do
    let mixed := [field first, field last]
    let some ⟨ticks, _, _⟩ := check mixed keys | throw (IO.userError "rejected numeric negation")
    unless ticks == 4 do throw (IO.userError "wrong mixed field budget")
    for n in [0, 1, 2, 3, 4, 5] do
      match Machine.baseClassFinish (Machine.hooks World.probe n).expr env name false ctor
          mixed c closed keys s with
      | .fuel => unless n < ticks do throw (IO.userError "unexpected exhaustion")
      | .ok (.obj a) state =>
        let some o := state.objAt a | throw (IO.userError "missing constructor")
        unless n >= ticks && o.props.lookup (.str "x") == some (.data expected true true true) do
          throw (IO.userError "wrong mixed field result")
      | _ => throw (IO.userError "unexpected mixed field outcome")
  if (check [field (.unary .not (.var "later"))] [(true, .str "x")]).isSome then
    throw (IO.userError "accepted an unresolved binding")
  -- A field observes the live binding at class realization. An otherwise
  -- identical uninitialized cell cannot justify the same field write.
  let scope : Env := ⟨[("flag", ⟨1, 0⟩)], .undef, none⟩
  let fromFlag := fun value =>
    MachineClassStatic.check? {s with cells := #[#[], #[⟨value, false⟩]]} scope name false ctor
      [field (.unary .not (.var "flag"))] c closed [(true, .str "x")] own
  if (fromFlag none).isSome then throw (IO.userError "accepted an uninitialized flag")
  for b in [false, true] do
    let some ⟨_, result, _⟩ := fromFlag (some (.bool b)) | throw (IO.userError "rejected a live flag")
    let some o := result.objAt c | throw (IO.userError "missing class after flag read")
    unless o.props.lookup (.str "x") == some (.data (.bool (!b)) true true true) do
      throw (IO.userError "ignored the current value of the flag")
  -- Neither path reads the missing name. A true flag enters the conditional,
  -- while a false flag returns directly from the logical frame.
  let init := Expr.logical .and (.var "flag") (.cond (.var "flag") (.str "yes") (.var "missing"))
  let ms := [field init]
  let ks : List (Bool × PropertyKey) := [(true, .str "x")]
  for b in [false, true] do
    let ready := {s with cells := #[#[], #[⟨some (.bool b), false⟩]]}
    let some ⟨ticks, _, _⟩ := MachineClassStatic.check? ready scope name false ctor ms c closed ks own
      | throw (IO.userError "rejected a short-circuit field")
    unless ticks == (if b then 8 else 4) do throw (IO.userError "wrong selected field budget")
    let run := fun n => Machine.baseClassFinish (Machine.hooks World.probe n).expr scope name false ctor
      ms c closed ks ready
    let .fuel := run (ticks - 1) | throw (IO.userError "short-circuit field completed early")
    let .ok (.obj a) done := run ticks | throw (IO.userError "short-circuit field exhausted at cutoff")
    let some o := done.objAt a | throw (IO.userError "missing constructor after branch")
    let expected := if b then Val.str "yes" else .bool false
    unless o.props.lookup (.str "x") == some (.data expected true true true) do
      throw (IO.userError "wrong short-circuit field value")

module

import Operations.ArithmeticFrame
import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations ArithmeticPlacement ArithmeticFrame AlignedScalarRows

private def replace (s : State World.probe) (addr : Addr) (b : Binding) :=
  {s with cells := s.cells.modify addr.region (·.modify addr.index fun _ => b)}

public def main : IO Unit := do
  let text := "export let fee=4; export let balance=10; export let spare=0; export const posted=(balance=fee+5);"
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs",[0,1,2,3],text)])
  let pair ← IO.ofExcept (checkProbePair p p)
  let u := row pair 3
  let addr := fun (name : String) => IO.ofExcept (match u.env.vars.lookup name with
    | some cell => .ok cell | none => .error name)
  let fee ← addr "fee"
  let balance ← addr "balance"
  let spare ← addr "spare"
  let dest ← addr "posted"
  unless reads u == [fee] && writes u == [balance,dest] do throw (IO.userError "wrong cell footprints")
  let .ok () s := runUnits 16 ([0,1,2].map (row pair)) pair.before.ready | throw (IO.userError "prefix")
  let some ref := ArithmeticPlacement.singleton? s u | throw (IO.userError "source budget")
  let t := s.assign spare (.num 77)
  let keys := reads u ++ writes u
  let some ⟨agree⟩ := agree? t s keys | throw (IO.userError "unrelated cell blocked transport")
  have _ := replay ref t agree
  unless ref.depth == 4 && ref.threshold == 12 do throw (IO.userError "wrong cutoffs")
  let .fuel := runUnits 3 [u] t | throw (IO.userError "early evaluator completion")
  let .fuel := Machine.runUnits 11 [u] t | throw (IO.userError "early machine completion")
  let .ok () a := runUnits 4 [u] t | throw (IO.userError "evaluator")
  let .ok () b := Machine.runUnits 12 [u] t | throw (IO.userError "machine")
  for last in [a,b] do
    unless last.cellAt balance == some ⟨some (.num 9),true⟩ &&
        last.cellAt dest == some ⟨some (.num 9),false⟩ &&
        last.cellAt spare == some ⟨some (.num 77),true⟩ do throw (IO.userError "incorrect poststate")
  let locked := replace t balance ⟨some (.num 10),false⟩
  let tdz := replace t fee ⟨none,true⟩
  let changed := t.assign dest (.num 8)
  for other in [locked,changed] do
    unless (agree? other s (reads u)).isSome do throw (IO.userError "operands changed")
  for other in [locked,tdz,t.assign fee (.num 7),changed] do
    if (agree? other s keys).isSome then throw (IO.userError "accepted changed guard")
  for bad in [locked,tdz] do
    if (ArithmeticPlacement.singleton? bad u).isSome then throw (IO.userError "unexpected reference trace")
    let .throw _ _ := runUnits 16 [u] bad | throw (IO.userError "expected evaluator throw")
    let .throw _ _ := Machine.runUnits 16 [u] bad | throw (IO.userError "expected machine throw")
  -- Reassociation changes the evaluator threshold even when the complete
  -- machine budgets agree. A machine budget alone cannot identify the
  -- original statements in a proposed reorder.
  let add := Expr.binary .add
  let one := Expr.num 1
  let post (e : Expr) : LinkedUnit := (u.id, .decl .const "posted" (.assign (.var "balance") e), u.env)
  let balanced := post (add (add one one) (add one one))
  let nested := post (add (add (add one one) one) one)
  let some l := ArithmeticPlacement.singleton? s balanced | throw (IO.userError "balanced budget")
  let some r := ArithmeticPlacement.singleton? s nested | throw (IO.userError "nested budget")
  unless (MachinePrefix.compareBudgets? l.toPrefixBudget r.toPrefixBudget).isSome do
    throw (IO.userError "reassociation changed the machine cost or store")
  let .ok () _ := runUnits 5 [balanced] s | throw (IO.userError "balanced declaration did not finish")
  let .fuel := runUnits 5 [nested] s | throw (IO.userError "nested declaration finished early")
  let unknown : LinkedUnit := (4,.expr .undef,u.env)
  if (ArithmeticPlacement.check? s [u,unknown] [u,unknown]).isSome then throw (IO.userError "unchecked tail")

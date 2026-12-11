module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Set.forEach for worlds that delegate the call back to the CoreJS evaluator.
Each callback can append entries before the next slot is read. -/

namespace CoreJS.SetMethods

structure Iteration where
  receiver : WVal
  callback : WVal
  thisArg : WVal
  index : Nat := 0

inductive Pending where
  | firstEntry (iteration : Iteration)
  | callable (iteration : Iteration) (first : Option Primitive)
  | nextEntry (iteration : Iteration)
  | returned (iteration : Iteration)

abbrev Next := Request × Option Pending

def start (receiver : WVal) (args : List WVal) : Next :=
  let iteration : Iteration := ⟨receiver, args.headD (.prim .undef), args[1]?.getD (.prim .undef), 0⟩
  (.setEntry receiver 0, some (.firstEntry iteration))

def visit (iteration : Iteration) : Option Primitive → Next
  | none => (.done (.prim .undef), none)
  | some key =>
    let value := WVal.prim key
    (.call iteration.callback iteration.thisArg [value, value, iteration.receiver],
      some (.returned iteration))

def resume (pending : Pending) (result : Told) : Next :=
  match pending, result with
  | .firstEntry t, .setEntry value =>
    match t.callback with
    | .handle _ => (.prim .valueTypeof [t.callback], some (.callable t value))
    | .host _ => (.unknown "Set.forEach requires a modeled callback", none)
    | _ => (.throw (.error .type "Set.forEach callback is not callable"), none)
  | .callable t first, .value (.prim (.str kind)) =>
    if kind == "function" then visit t first
    else (.throw (.error .type "Set.forEach callback is not callable"), none)
  | .nextEntry t, .setEntry value => visit t value
  | .returned t, .value _ =>
    let next := {t with index := t.index + 1}
    (.setEntry next.receiver next.index, some (.nextEntry next))
  | _, .threw value => (.throw value, none)
  | _, _ => (.unknown "unexpected Set.forEach observation", none)

end CoreJS.SetMethods

end

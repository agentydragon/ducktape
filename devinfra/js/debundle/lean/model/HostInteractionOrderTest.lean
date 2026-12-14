module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private inductive HostEvent where
  | read (ref : HostRef)
  | call (name : String) (this : Primitive) (args : List Primitive)
  deriving DecidableEq

private def hostEventWorld : World where
  σ := List HostEvent
  init := []
  step := fun name this args events =>
    if name == IntrinsicName.mathRandom then
      (.ret (.num 0.5), events ++ [.call name this args])
    else
      (.unknown s!"unexpected host function {name}", events)
  talk := fun _ events => (.unknown "unexpected opaque code", events)
  hostRef := fun
    | .property "window" "innerWidth", events =>
      let ref := HostRef.property "window" "innerWidth"
      some (.number 0x3ff0000000000000, events ++ [.read ref])
    | .property IntrinsicName.math "random", events =>
      let ref := HostRef.property IntrinsicName.math "random"
      some (.identity IntrinsicName.mathRandom, events ++ [.read ref])
    | _, _ => none

private def mathRandom : Expr :=
  .callMethod (.host IntrinsicName.math) (.str "random") []

private def interactionStmts : List Stmt :=
  [.expr (.get (.host "window") (.str "innerWidth")), .expr mathRandom, .throw (.str "after host call")]

private def expectedEvents : List HostEvent :=
  [.read (.property "window" "innerWidth"),
    .read (.property IntrinsicName.math "random"),
    .call IntrinsicName.mathRandom .undef []]

private def preservesInteractionOrder : Bool :=
  match execStmts 20 ⟨[], .undef, none⟩ interactionStmts (initialState hostEventWorld 0 []) with
  | .throw value s =>
    decide (value = .str "after host call") &&
      decide ((show List HostEvent from s.world.state) = expectedEvents)
  | _ => false

def main : IO Unit := do
  unless preservesInteractionOrder do
    throw (IO.userError "the evaluator did not preserve property, host-call, and throw order")

end

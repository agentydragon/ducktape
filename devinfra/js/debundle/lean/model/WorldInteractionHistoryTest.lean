module

public import EsmSplit.CoreJS.Eval

public section

open CoreJS

inductive Interaction where
  | reply (ref : HostRef) (value : HostValue)
  deriving DecidableEq

@[expose] def historyWorld : World where
  σ := List Interaction
  init := []
  step := fun _ _ _ history => (.ret .undef, history)
  hostRef := fun ref history =>
    match ref with
    | .property "window" "innerWidth" =>
      let value := HostValue.number 0x3ff0000000000000
      some (value, history ++ [.reply ref value])
    | .property "window" "innerHeight" =>
      let value := HostValue.number 0x4000000000000000
      some (value, history ++ [.reply ref value])
    | _ => none
  talk := fun _ history => (.unknown "unexpected opaque call", history)

@[expose] def interactionStmts : List Stmt :=
  [.expr (.get (.host "window") (.str "innerWidth")),
    .expr (.get (.host "window") (.str "innerHeight")),
    .throw (.str "after window reads")]

@[expose] def expectedHistory : List Interaction :=
  [.reply (.property "window" "innerWidth") (.number 0x3ff0000000000000),
    .reply (.property "window" "innerHeight") (.number 0x4000000000000000)]

/-- The real evaluator retains both ordered stateful property replies when the
following statement throws, constraining more than the final thrown value. -/
@[expose] def preservesInteractionOrder : Bool :=
  match execStmts 20 ⟨[], .undef, none⟩ interactionStmts (initialState historyWorld 0 []) with
  | .throw value s =>
    decide (value = .str "after window reads") &&
      decide ((show List Interaction from s.world.state) = expectedHistory)
  | _ => false

theorem property_replies_then_throw_records_order : preservesInteractionOrder = true := by
  decide

def main : IO Unit := do
  unless preservesInteractionOrder do
    throw (IO.userError "the evaluator did not preserve the ordered window reply history")

end

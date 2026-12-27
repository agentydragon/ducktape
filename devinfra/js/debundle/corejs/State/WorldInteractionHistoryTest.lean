module

public import CoreJS.Machine.Basic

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
    | .property (.embedder "window") "innerWidth" =>
      let value := HostValue.number 0x3ff0000000000000
      some (value, history ++ [.reply ref value])
    | .property (.embedder "window") "innerHeight" =>
      let value := HostValue.number 0x4000000000000000
      some (value, history ++ [.reply ref value])
    | _ => none
  talk := fun _ history => (.unknown "unexpected opaque call", history)

@[expose] def interactionStmts : List Stmt :=
  [.expr (.get (.host (.embedder "window")) (.str "innerWidth")),
    .expr (.get (.host (.embedder "window")) (.str "innerHeight")),
    .throw (.str "after window reads")]

@[expose] def expectedHistory : List Interaction :=
  [.reply (.property (.embedder "window") "innerWidth") (.number 0x3ff0000000000000),
    .reply (.property (.embedder "window") "innerHeight") (.number 0x4000000000000000)]

/-- The machine retains both ordered stateful property replies when the
following statement throws, constraining more than the final thrown value. -/
@[expose] def preservesInteractionOrder : Bool :=
  match Machine.runProgram historyWorld [] 20 (.single interactionStmts) with
  | .throw value s =>
    decide (value = .str "after window reads") &&
      decide ((show List Interaction from s.world.state) = expectedHistory)
  | _ => false

/- The linker gives all three statements the same empty module scope. Keep the
kernel-checked machine regression over those linked units; the executable
assertion below separately exercises the full runProgram/link path. -/
@[expose] def preservesLinkedUnitInteractionOrder : Bool :=
  let env : Env := ⟨[], .undef, none⟩
  let units : List LinkedUnit := interactionStmts.zipIdx.map fun (stmt, id) => (id, stmt, env)
  match Machine.runUnits 20 units (initialState historyWorld 3 []) with
  | .throw value s =>
    decide (value = Val.str "after window reads") &&
      decide ((show List Interaction from s.world.state) = expectedHistory)
  | _ => false

theorem property_replies_then_throw_records_order : preservesLinkedUnitInteractionOrder = true := by
  decide +kernel

def main : IO Unit := do
  unless preservesInteractionOrder do
    throw (IO.userError "the machine did not preserve the ordered window reply history")
  unless preservesLinkedUnitInteractionOrder do
    throw (IO.userError "the linked machine units did not preserve the ordered window reply history")

end

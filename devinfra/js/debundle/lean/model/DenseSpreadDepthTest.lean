module

import EsmSplit.CoreJS.Machine.Machine

public section

open CoreJS

private def atThreshold (units : List LinkedUnit) (state : State World.probe) (fuel : Nat) :
    IO (State World.probe) := do
  let .fuel := Machine.runUnits (fuel - 1) units state |
    throw (IO.userError s!"expected fuel exhaustion below {fuel}")
  let .ok () final := Machine.runUnits fuel units state |
    throw (IO.userError s!"did not finish at {fuel}")
  return final

-- Enter the statement and array, finish the empty tail, array and statement,
-- then observe the return. Each string or variable adds four transitions.
private def literalFuel (length : Nat) := 6 + 4 * length

private def check (inputs : List (List Expr)) (spread flat : List Expr)
    (spreadFuel : Nat) : IO Unit := do
  let names := ["a", "b", "copy"]
  let cells := names.zipIdx.map fun (x, i) => (x, Addr.mk 0 i)
  let env : Env := ⟨cells, .undef, none⟩
  let initial := initialState World.probe 4 []
  let state := {initial with cells := initial.cells.set! 0 (Array.replicate 3 ⟨none, false⟩)}
  let producers : List LinkedUnit := (names.zip inputs).zipIdx.map fun ((x, es), i) =>
    (i, .decl .const x (.arr es), env)
  let retained : LinkedUnit := (2, .expr (.arr [.str "retained"]), env)
  let producerFuel := literalFuel ((inputs.map List.length).max?.getD 0)
  let ready ← atThreshold producers state producerFuel
  for (es, copyFuel) in [(spread, spreadFuel), (flat, literalFuel flat.length)] do
    let copy : LinkedUnit := (3, .decl .const "copy" (.arr es), env)
    -- Units get independent budgets. Check the copy alone so a more
    -- expensive producer or retained statement cannot mask its threshold.
    discard (atThreshold [copy] ready copyFuel)
    let fuel := max producerFuel (max (literalFuel 1) copyFuel)
    for order in [[retained, copy], [copy, retained]] do
      let final ← atThreshold (producers ++ order) state fuel
      let some ⟨some (.obj address), _⟩ := final.cellAt ⟨0, 2⟩ |
        throw (IO.userError "missing copy")
      unless address == ⟨4, 0⟩ && (final.objAt ⟨3, 0⟩).isSome do
        throw (IO.userError "allocation followed position rather than unit identity")

def main : IO Unit := do
  -- The second spread reaches argHead after eight transitions. Its
  -- iterator needs ten values and the final done step from the remaining fuel.
  let a := List.replicate 5 (Expr.str "a")
  let b := List.replicate 10 (Expr.str "b")
  check [a, b] [.spreadArg (.var "a"), .spreadArg (.var "b")] (a ++ b) (8 + b.length + 1)
  -- The retained statement masks the empty literal's lower cost.
  check [[], []] [.spreadArg (.var "a")] [] (literalFuel 1)

end

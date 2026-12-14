module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

-- Compare the original and moved schedules directly, including the allocation
-- addresses. A literal with the same elements need not finish at the same fuel.
private def check (inputs : List (List Expr)) (spread flat : List Expr)
    (actualDepth flatDepth : Nat) : IO Unit := do
  let names := ["a", "b", "copy"]
  let cells := names.zipIdx.map fun (x, i) => (x, Addr.mk 0 i)
  let env : Env := ⟨cells, .undef, none⟩
  let initial := initialState World.probe 4 []
  let state := {initial with cells := initial.cells.set! 0 (Array.replicate 3 ⟨none, false⟩)}
  let producers : List LinkedUnit := (names.zip inputs).zipIdx.map fun ((x, es), i) =>
    (i, .decl .const x (.arr es), env)
  let retained : LinkedUnit := (2, .expr (.arr [.str "retained"]), env)
  for (es, depth) in [(spread, actualDepth), (flat, flatDepth)] do
    let copy : LinkedUnit := (3, .decl .const "copy" (.arr es), env)
    for order in [[retained, copy], [copy, retained]] do
      let units := producers ++ order
      let .fuel := runUnits (depth - 1) units state |
        throw (IO.userError s!"expected fuel below {depth}")
      let .ok () final := runUnits depth units state |
        throw (IO.userError s!"did not finish at {depth}")
      let some ⟨some (.obj address), _⟩ := final.cellAt ⟨0, 2⟩ |
        throw (IO.userError "missing copy")
      unless address == ⟨4, 0⟩ && (final.objAt ⟨3, 0⟩).isSome do
        throw (IO.userError "allocation followed position rather than unit identity")

def main : IO Unit := do
  -- A retained single-element array masks the empty literal's lower cost.
  -- Two long spreads exhibit the opposite inequality even in the full schedule.
  let a := List.replicate 5 (Expr.str "a")
  let b := List.replicate 10 (Expr.str "b")
  check [a, b] [.spreadArg (.var "a"), .spreadArg (.var "b")] (a ++ b) 15 18
  check [[], []] [.spreadArg (.var "a")] [] 4 4

end

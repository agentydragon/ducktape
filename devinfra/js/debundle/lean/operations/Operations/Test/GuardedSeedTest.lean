module

import Operations.GuardedSeed

open CoreJS EsmSplit.Approaches.Operations.GuardedSeed

private def check : IO Unit := do
  let src : Addr := ⟨1, 0⟩
  let dst : Addr := ⟨2, 0⟩
  let env : Env := { vars := [("seed", src), ("x", dst)], this := .undef }
  let row := unit 2 env "x" "seed"
  let state (v : Option Val) : State World.probe := { initialState World.probe 3 [] with
    region := 1, cells := #[#[], #[⟨v, false⟩], #[⟨some (.num 8), true⟩]] }
  let some r := resolve? env "x" "seed" | throw (IO.userError "unresolved row")
  unless r.src = src ∧ r.dest = dst do throw (IO.userError "wrong region")
  for fuel in [:4] do
    let .fuel := Machine.runUnits fuel [row] (state (some (.num 11))) | throw (IO.userError "finished early")
  let .ok () post := Machine.runUnits 4 [row] (state (some (.num 11))) | throw (IO.userError "budget")
  unless post.region = 0 && (post.cellAt src == some ⟨some (.num 11), false⟩) &&
      (post.cellAt dst == some ⟨some (.num 11), true⟩) do throw (IO.userError "wrong post")
  -- Same addresses and row, different reached state: a TDZ read must not copy a stale seed.
  let .throw (.error .reference _) abrupt := Machine.runUnits 24 [row] (state none)
    | throw (IO.userError "expected ReferenceError reading the uninitialized seed")
  unless abrupt.cellAt dst == some ⟨some (.num 8), true⟩ do throw (IO.userError "TDZ wrote destination")
  -- Redirect the write to the immutable seed. Both names still resolve.
  let alias := { env with vars := [("seed", src), ("x", src)] }
  let some same := resolve? alias "x" "seed" | throw (IO.userError "unresolved alias")
  unless same.src = same.dest do throw (IO.userError "missed the shared cell")
  let .throw (.error .type _) _ := Machine.runUnits 24 [unit 2 alias "x" "seed"] (state (some (.num 11)))
    | throw (IO.userError "expected TypeError writing the immutable seed")

public def main : IO Unit := do
  check

module

import Operations.GuardedSeedPair

open CoreJS EsmSplit.Approaches.Operations.GuardedSeed

private def check (run : Nat → List LinkedUnit → M World.probe Unit) (cost : Nat) : IO Unit := do
  let src : Addr := ⟨1, 0⟩
  let dx : Addr := ⟨2, 0⟩
  let dy : Addr := ⟨3, 0⟩
  let ex : Env := { vars := [("seed", src), ("x", dx)], this := .undef }
  let ey : Env := { vars := [("imported", src), ("y", dy)], this := .undef }
  let a := unit 0 ex "x" "seed"
  let b := unit 1 ey "y" "imported"
  let init : LinkedUnit := (2, .decl .const "seed" (.num 17), ex)
  let before : State World.probe := { initialState World.probe 3 [] with cells :=
    #[#[], #[⟨none, false⟩], #[⟨some (.num 1), true⟩], #[⟨some (.num 2), true⟩]] }
  let .ok () cut := run cost [init] before | throw (IO.userError "seed initializer failed")
  for order in [[a, b], [b, a]] do
    for fuel in [:cost] do
      let .fuel := run fuel order cut | throw (IO.userError "pair completed early")
    let .ok () t := run cost order cut | throw (IO.userError "pair exhausted")
    unless t.region == 0 && t.cellAt src == some ⟨some (.num 17), false⟩ &&
        t.cellAt dx == some ⟨some (.num 17), true⟩ && t.cellAt dy == some ⟨some (.num 17), true⟩ do
      throw (IO.userError "wrong seed or destinations")
  -- A second name for x remains writable after a changes its value. Keep source order.
  let aliasEnv := { ey with vars := [("imported", src), ("y", dx)] }
  let .ok () first := run cost [a] cut | throw (IO.userError "first write failed")
  unless first.cellAt dx == some ⟨some (.num 17), true⟩ && first.cellAt src == cut.cellAt src do
    throw (IO.userError "lost shared seed or writable destination")
  let .ok () second := run cost [unit 1 aliasEnv "y" "imported"] first
    | throw (IO.userError "second copy lost its guard")
  unless second.cellAt dx == first.cellAt dx && second.cellAt dy == cut.cellAt dy do
    throw (IO.userError "aliased copy used the wrong destination")
  -- Moving a reader across the initializer loses its guard. Both destinations keep their old values.
  let .throw (.error .reference _) t := run 24 [b, init, a] before
    | throw (IO.userError "expected ReferenceError before seed initialization")
  unless t.cellAt src == before.cellAt src && t.cellAt dx == before.cellAt dx && t.cellAt dy == before.cellAt dy do
    throw (IO.userError "TDZ changed the store")
  -- Same addresses and initialized seed, but y is now read-only. Order is observable.
  let locked := { cut with cells := cut.cells.set! 3 #[⟨some (.num 2), false⟩] }
  let .throw (.error .type _) afterX := run 24 [a, b] locked
    | throw (IO.userError "expected TypeError after copying x")
  let .throw (.error .type _) beforeX := run 24 [b, a] locked
    | throw (IO.userError "expected TypeError before copying x")
  unless afterX.cellAt dx == some ⟨some (.num 17), true⟩ && beforeX.cellAt dx == locked.cellAt dx &&
      afterX.cellAt dy == locked.cellAt dy && beforeX.cellAt dy == locked.cellAt dy do
    throw (IO.userError "wrong writes around read-only destination")

public def main : IO Unit := do
  check runUnits 2
  check Machine.runUnits 4

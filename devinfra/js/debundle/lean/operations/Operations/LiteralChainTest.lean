module

import Operations.LinkedSeedCopies
import Operations.LiteralChain

open CoreJS EsmSplit.Approaches.Operations.LiteralChain

private def check (run : Nat → List LinkedUnit → M World.probe Unit) (cost : Nat) : IO Unit := do
  let name := "result"
  let env : Env := { vars := [(name, ⟨1,0⟩)], this := .undef }
  let row (id : Nat) (v : Bool) : LinkedUnit := (id, .decl .const name (.bool v), env)
  -- Deliberately aliased runner inputs, so that traversing the writes in reverse is observable.
  let us := [row 0 true, row 1 false]
  let s : State World.probe := { initialState World.probe 2 [] with
    region := 2, cells := #[#[], #[⟨none, false⟩], #[]] }
  let some xs := check? us | throw (IO.userError "unclassified literals")
  let .ok () empty := run 0 [] s | throw (IO.userError "empty chain exhausted")
  unless empty.region == 2 do throw (IO.userError "empty chain reset the region")
  for n in [:cost] do
    let .fuel := run n us s | throw (IO.userError "nonempty chain completed early")
  let .ok () t := run cost us s | throw (IO.userError "cost grew with chain length")
  unless t.region == 0 && t.cellAt ⟨1,0⟩ == some ⟨some (.bool false), false⟩ &&
      t.cellAt ⟨1,0⟩ == (xs.post s).cellAt ⟨1,0⟩ do throw (IO.userError "wrong last writer")

-- The linker allocates the seed cell in TDZ. The producer opens the guard;
-- neither following copy is itself eligible for the literal prefix.
private def linkedPrefix : IO Unit := do
  for rev in [false, true] do
    let prog := EsmSplit.Approaches.Operations.LinkedSeedCopies.program rev false
    let .ok mods ready := link prog (initialState World.probe prog.regions []) | throw (IO.userError "link failed")
    let [seed, a, b] := unitsOf mods | throw (IO.userError "expected three rows")
    let some prefixWrites := check? [seed] | throw (IO.userError "seed is not a literal")
    unless (check? [seed, a]).isNone && (check? [seed, b]).isNone do
      throw (IO.userError "classified a reader as a literal write")
    let some addr := seed.env.vars.lookup "s" | throw (IO.userError "unresolved seed")
    unless ready.cellAt addr == some ⟨none, false⟩ &&
        (prefixWrites.post ready).cellAt addr == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "literal prefix did not initialize its immutable cell")

public def main : IO Unit := do
  linkedPrefix
  check runUnits 2
  check Machine.runUnits 4

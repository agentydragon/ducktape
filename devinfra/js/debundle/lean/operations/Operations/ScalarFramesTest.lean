module

import Operations.ScalarFrames

open CoreJS EsmSplit.Approaches.Operations.ScalarFrames

private abbrev Runner := Nat → List LinkedUnit → M World.probe Unit

private def row (id : Nat) (name : Name) (value : Float) (dest : Addr) : LinkedUnit :=
  (id, .decl .const name (.num value), { vars := [(name, dest)], this := .undef })

private def check (run : Runner) (cost : Nat) : IO Unit := do
  let a : Addr := ⟨1, 0⟩
  let b : Addr := ⟨2, 0⟩
  let s : State World.probe := { initialState World.probe 2 [] with
    cells := #[#[], #[⟨none, false⟩], #[⟨none, false⟩]] }
  let x := row 0 "x" 3 a
  let y := row 1 "y" 9 b
  let some left := Write.check? x | throw (IO.userError "missing x")
  let some right := Write.check? y | throw (IO.userError "missing y")
  unless left.cell = a ∧ right.cell = b ∧ left.cell ≠ right.cell do
    throw (IO.userError "equal indices in separate regions must stay distinct")
  for order in [[x,y], [y,x]] do
    for n in [:cost] do
      let .fuel := run n order s | throw (IO.userError "literal pair finished early")
    let .ok () t := run cost order s | throw (IO.userError "literal pair exhausted")
    unless (t.cellAt a).bind Binding.value == some (.num 3) &&
        (t.cellAt b).bind Binding.value == some (.num 9) do
      throw (IO.userError "literal pair wrote the wrong cell")

  -- This deliberate alias is a runner input, not a linked JavaScript program.
  let alias := row 1 "y" 9 a
  let some redirected := Write.check? alias | throw (IO.userError "missing redirected y")
  unless left.cell = redirected.cell do throw (IO.userError "missed the shared destination")
  let .ok () xy := run cost [x,alias] s | throw (IO.userError "forward alias")
  let .ok () yx := run cost [alias,x] s | throw (IO.userError "reverse alias")
  unless (xy.cellAt a).bind Binding.value == some (.num 9) &&
      (yx.cellAt a).bind Binding.value == some (.num 3) do
    throw (IO.userError "expected the last initializer to determine the value")

public def main : IO Unit := do
  check runUnits 2
  check Machine.runUnits 4

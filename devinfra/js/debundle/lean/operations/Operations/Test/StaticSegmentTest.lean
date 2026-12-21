module

import Operations.SuspendedPrefix

open CoreJS EsmSplit.Approaches.Operations

public def main : IO Unit := do
  -- One rank per occurrence; the proof need not materialize the
  -- 32,640 adjacent exchanges of this permutation.
  let many := Program.single ((List.range 256).map fun i => .decl .const s!"v{i}" (.num 1))
  let .ok scope _ := link many (initialState World.probe many.regions [])
    | throw (IO.userError "large reversal link")
  let rows := unitsOf scope
  unless rows.length == 256 && (MachineExchange.segment? rows rows.reverse).isSome do
    throw (IO.userError "independent reversal refused")
  let p := Program.single [.decl .const "a" (.num 1), .decl .const "b" (.num 2),
    .decl .const "c" (.num 3), .expr (.var "a")]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [a,b,c,read] := unitsOf linked | throw (IO.userError "rows")
  let source := [a,b,c,read]
  let moved := [c,b,a,read]
  -- No fallback script is available. The production checker must transfer
  -- past independent writes while leaving the read on its own side.
  let generated : SuspendExchange.PrefixPlan := .generated (Thunk.mk fun _ => none)
  let ⟨_⟩ ← IO.ofExcept (SuspendExchange.budgetPrefix ready 0 source moved generated)
  for rows in [source, moved] do
    let .ok () final := Machine.runUnits 20 rows ready | throw (IO.userError "machine stopped")
    let .ok (.num 1) _ := readVar a.env "a" final | throw (IO.userError "missing a")
    let .ok (.num 3) _ := readVar c.env "c" final | throw (IO.userError "missing c")
  if (SuspendExchange.budgetPrefix ready 0 source moved (.supplied (some []))).isOk then
    throw (IO.userError "accepted the wrong supplied script")
  let some dest := a.env.vars.lookup "a" | throw (IO.userError "missing cell")
  let alias : LinkedUnit := (b.id, b.stmt, {b.env with vars := ("b", dest) :: b.env.vars})
  for (left, right) in [([a,alias], [alias,a]), (source, [c,b,read,a]),
      (source, [c,alias,a,read]), (source, [c,b,b,read])] do
    if (MachineExchange.checkSegments? left right).isSome then
      throw (IO.userError "accepted a reversed alias, crossed barrier, changed capture or duplicate")

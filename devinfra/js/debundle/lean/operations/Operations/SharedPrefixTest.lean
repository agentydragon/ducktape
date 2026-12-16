module

import Operations.SuspendExchange

public section

open CoreJS EsmSplit EsmSplit.Approaches.Operations

def main : IO Unit := do
  let p := Program.single [.decl .const "seed" (.num 7), .decl .const "alias" (.var "seed"),
    .decl .const "marker" (.num 2)]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "prefix link"
  let [seed, alias, marker] := unitsOf linked | throw <| IO.userError "prefix schedule"
  let us := [seed, alias, marker]
  let vs := [seed, marker, alias]
  if (MachineExchange.checkStatic? us vs).isSome then
    throw <| IO.userError "expected a crossing that requires a live read"
  let check target plan := SuspendExchange.checkPrefix ready 8 us target plan
  let .ok _ := check vs (some [1]) | throw <| IO.userError "alias after initialization"
  if (check vs (some [])).isOk then
    throw <| IO.userError "accepted a script that never exchanged the declarations"
  if (check [alias, seed, marker] (some [0])).isOk then
    throw <| IO.userError "moved a read into the temporal dead zone"

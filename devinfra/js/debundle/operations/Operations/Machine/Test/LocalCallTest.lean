module

import Operations.Machine.Exchange

open CoreJS EsmSplit.Approaches.Operations

private def caught (source result : Name) : Stmt :=
  .expr (.call (.func (.mk (.fixed "") .arrow false [] [
    .decl .let_ "x" (.str "inner"),
    .tryCatch (.block [.throw (.var source)]) (some "x") (.block [.ret (.var result)])])) [])

public def main : IO Unit := do
  let p := Program.single [caught "x" "x", .decl .const "peer" (.obj [.init (.str "x") (.num 1)])]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  let [call, peer] := unitsOf linked | throw (IO.userError "unexpected units")
  let some budget := MachineLocalCall.budget? ready call | throw (IO.userError "missing catch budget")
  unless budget.threshold == 29 do throw (IO.userError "wrong catch boundary")
  let crosses := fun a n => (MachineExchange.checkSchedule? [a, peer] [peer, a] n ready).isSome
  unless crosses call 64 && (MachineExchange.checkSchedule? [peer, call] [call, peer] 64 ready).isSome do
    throw (IO.userError "local catch should cross allocation in either order")
  if crosses call 0 then throw (IO.userError "accepted exhausted call")
  for stmt in [caught "peer" "x", caught "x" "peer"] do
    let captured := (call.id, stmt, call.env)
    if crosses captured 64 || (MachineLocalCall.budget? ready captured).isSome then
      throw (IO.userError "accepted captured peer")
  let .ok () final := Machine.runUnits 72 [call, peer] ready
    | throw (IO.userError "call did not complete")
  let some row := final.cells[call.id+1]? | throw (IO.userError "missing call region")
  let some before := ready.cells[call.id+1]? | throw (IO.userError "missing initial region")
  unless row.toList.map CoreJS.Binding.value ==
      before.toList.map CoreJS.Binding.value ++ [some (.str "inner"), some (.str "inner")] do
    throw (IO.userError "lost the local or the catch binding")

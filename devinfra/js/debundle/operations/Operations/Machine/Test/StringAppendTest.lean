module

import Operations.Machine.Prefix

open CoreJS EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let p := Program.single [
    .decl .let_ "text" (.str "a"),
    .expr (.assignOp (.var "text") .add (.str "😀")),
    .decl .const "read" (.func (.mk (.fixed "") .normal false [] [.ret (.var "text")]))]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link")
  let [seed, append, reader] := unitsOf linked | throw (IO.userError "schedule")
  let some cell := append.env.vars.lookup "text" | throw (IO.userError "missing text binding")
  let source := [seed, append, reader]
  let candidate := [seed, reader, append]
  unless (MachinePrefix.compare? ready source candidate false).isSome do
    throw (IO.userError "expected a common budget and store across the capturing declaration")
  for order in [source, candidate] do
    let .fuel := Machine.runUnits 7 order ready | throw (IO.userError "append finished early")
    let .ok () done_ := Machine.runUnits 8 order ready | throw (IO.userError "append failed at threshold")
    unless (done_.cellAt cell).bind Binding.value == some (.str "a😀") do
      throw (IO.userError "wrong concatenation")
  let overwrite : LinkedUnit := (reader.id, .expr (.assign (.var "text") (.str "b")), reader.env)
  if (MachinePrefix.compare? ready [seed, append, overwrite] [seed, overwrite, append] false).isSome then
    throw (IO.userError "moved append across an interfering write")
  -- At seven ticks the append can hide a failure in a later unit.
  -- The same peer executed first stops with its actual abrupt result.
  let abrupt : LinkedUnit := (reader.id, .throw (.str "stop"), reader.env)
  let .fuel := Machine.runUnits 7 [seed, append, abrupt] ready
    | throw (IO.userError "short append reached the throw")
  let .throw (.str (.text "stop")) _ := Machine.runUnits 7 [seed, abrupt, append] ready
    | throw (IO.userError "expected the earlier throw")
  if (MachinePrefix.compare? ready [seed, append, abrupt] [seed, abrupt, append] false).isSome then
    throw (IO.userError "identified an earlier throw with exhaustion")

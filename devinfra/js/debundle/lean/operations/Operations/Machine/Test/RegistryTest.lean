module

import Operations.Machine.Exchange

open CoreJS EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := fun p hp => by
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let contract := MachineProjection.Contract.admitted admitted
  let sym := StableIntrinsic.unreplacedSymbol
  let code := Program.single [.decl .const "peer" (.bool true), .decl .var "saved" (sym.registryExpr "brand")]
  let .ok linked ready := link code (initialState w code.regions []) | throw (IO.userError "link")
  let [peer, saved] := unitsOf linked | throw (IO.userError "schedule")
  let some x := MachineExchange.framed? contract ready saved | throw (IO.userError "missing registry frame")
  let some y := MachineExchange.framed? contract ready peer | throw (IO.userError "missing peer frame")
  for ref in [HostRef.binding "Symbol", .property sym.binding.identity.handle "for"] do
    let filtered := HostPromise.withoutReads [ref] [.ecmascript]
    if (MachineExchange.framed? (.admitted (filtered.2 w admitted)) ready saved).isSome then
      throw (IO.userError "certified a filtered observation")
  let dynamic := Expr.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "peer"]
  if (MachineExchange.framed? contract ready (saved.id, .decl .var "saved" dynamic, saved.env)).isSome then
    throw (IO.userError "accepted a nonliteral registry key")
  if independent : x.Independent y then
    have _allBudgets := x.commute y independent
    for order in [[peer, saved], [saved, peer]] do
      let .fuel := Machine.runUnits 15 order ready | throw (IO.userError "premature declaration")
      let .ok () done := Machine.runUnits 16 order ready | throw (IO.userError "exhausted at cutoff")
      let .ok (.symbol (.registered "brand")) _ := readVar saved.env "saved" done
        | throw (IO.userError "wrong symbol in live cell")
  else throw (IO.userError "independent declarations conflict")

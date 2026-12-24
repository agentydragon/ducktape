module

import Checker.Machine.Symbol

open CoreJS Debundle.Checker

public def main : IO Unit := do
  let promises := [HostPromise.ecmascript]
  let sym := StableIntrinsic.unreplacedSymbol
  let code := Program.single [.decl .const "peer" (.bool true), .decl .var "saved" (sym.registryExpr "brand")]
  let .ok linked probe := link code (initialState World.probe code.regions []) | throw (IO.userError "probe link")
  let [peer, saved] := unitsOf linked | throw (IO.userError "schedule")
  let check := fun ps rhs => (MachineSymbol.check? ps probe saved.env rhs).map fun x => (x.cost, x.value)
  unless check promises (sym.registryExpr "brand") == some (13, .symbol (.registered "brand")) do
    throw (IO.userError "missing registry initializer")
  let filtered := (HostPromise.withoutReads [.binding "Symbol"] promises).1
  if (check filtered (sym.registryExpr "brand")).isSome then throw (IO.userError "certified a filtered observation")
  let dynamic := Expr.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "peer"]
  if (check promises dynamic).isSome then throw (IO.userError "accepted a nonliteral registry key")
  let w := HostPremises.ecmascript.specialize World.probe
  let .ok _ ready := link code (initialState w code.regions []) | throw (IO.userError "link")
  for order in [[peer, saved], [saved, peer]] do
    let .fuel := Machine.runUnits 15 order ready | throw (IO.userError "premature declaration")
    let .ok () done := Machine.runUnits 16 order ready | throw (IO.userError "exhausted at cutoff")
    let .ok (.symbol (.registered "brand")) _ := readVar saved.env "saved" done
      | throw (IO.userError "wrong symbol in live cell")

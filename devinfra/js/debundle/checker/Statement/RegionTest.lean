module

import Checker.Statement.Region

open CoreJS Debundle.Checker

private def policy (init : Expr) (name := "Policy") (self := true) : Expr :=
  .cls (.fixed name) self (.mk (.fixed name) .normal false [] []) [
    .field true (.str "enabled") init,
    .field true (.str "visible") (.unary .not (.num 0))]

public def main : IO Unit := do
  let enabled := Expr.unary .not (.var "flag")
  let p := Program.single [
    .decl .const "flag" (.bool false),
    .decl .const "peer" (.bool true),
    .decl .const "Policy" (policy enabled)]
  let .ok linked _ := link p (initialState World.probe p.regions [])
    | throw (IO.userError "could not link static field inputs")
  let [flag, peer, cls] := unitsOf linked | throw (IO.userError "missing linked declarations")
  unless (MachineRegion.localFor? peer.id cls).isSome do
    throw (IO.userError "rejected static field reading an earlier binding")
  if (MachineRegion.localFor? flag.id cls).isSome then
    throw (IO.userError "allowed a class to cross its own input")
  let some input := cls.env.vars.lookup "flag" | throw (IO.userError "missing flag")
  let localExpr := fun e => (MachineRegion.checkWith (cls.id+1) (· = input) cls.env e).isSome
  let nested := fun x => policy (.binary .mul (.unary .neg (.var x)) (.binary .sub (.num 3) (.num 1)))
  unless localExpr (nested "flag") && localExpr (policy (.binary .add (.str "a") (.str "b"))) do
    throw (IO.userError "lost nested local arithmetic or closed string addition")
  if localExpr (nested "peer") || localExpr (policy (.binary .add (.var "flag") (.num 1))) then
    throw (IO.userError "accepted an unlisted read or a potentially effectful addition")
  let shadow := fun self => policy (.var "peer") "peer" self
  unless localExpr (shadow true) && !(localExpr (shadow false)) do
    throw (IO.userError "static field did not respect the class self binding")
  let ctor := Func.mk (.fixed "Policy") .normal false [] []
  let member := fun m => Expr.cls (.fixed "Policy") true ctor [m]
  unless localExpr (member (.field false (.str "deferred") (.var "peer"))) do
    throw (IO.userError "treated a deferred instance field as an immediate read")
  if localExpr (member (.staticBlock ctor)) then
    throw (IO.userError "accepted a static block without a call proof")
  if MachineRegion.simpleStatic (.field true (.str "enabled") enabled) then
    throw (IO.userError "the closed field check accepted a free read")

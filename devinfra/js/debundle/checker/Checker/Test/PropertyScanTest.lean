module

import Checker.JointDecision

open CoreJS Debundle.Checker

/-- Force the production interval driver to succeed without any local
exchange evidence. An accidental fall back to adjacent replay must fail. -/
private def noReplay (s : State World.probe) : JointDecision.Laws [] s (fun _ _ => Unit) where
  lift _ := ()
  append _ _ := ()
  trans _ _ := ()
  pair _ _ _ _ _ := none

private def check (s reached : State World.probe) (pre rows : List LinkedUnit) (expected : Bool) :
    IO Unit := do
  let target := rows.reverse
  let some index := Schedule.inventory? rows target | throw (IO.userError "invalid reversal")
  let scan := MachineExchange.propertyInterval? rows target reached index
  unless scan.isOk == expected do throw (IO.userError s!"property scan: {rows.map LinkedUnit.id}")
  let decision := JointDecision.close (noReplay s) pre rows target index
  unless decision.isOk == expected do throw (IO.userError s!"interval driver: {rows.map LinkedUnit.id}")

private def put (name key : String) (v : Expr) :=
  Stmt.expr (.assign (.member (.var name) (.str (.text key))) v)

private def read (base : Expr) (key : String) := Expr.get base (.str (.text key))

private def aliases : IO Unit := do
  let p := Program.single [
    .decl .const "obj" (.obj [.init (.str "x") (.num 1), .init (.str "y") (.num 3)]),
    .decl .var "alias" (.var "obj"),
    .decl .const "other" (.obj [.init (.str "x") (.num 9)]),
    .decl .const "holder" (.obj [.init (.str "child") .undef]),
    put "holder" "child" (.var "obj"),
    put "alias" "x" (.num 2),
    put "obj" "y" (.num 4),
    put "other" "x" (.num 5),
    .decl .const "snap" (read (.var "obj") "x"),
    .decl .const "side" (read (.var "obj") "y"),
    .decl .const "peer" (read (.var "other") "x"),
    put "obj" "y" (read (.var "obj") "x"),
    put "obj" "x" (.num 8),
    .decl .const "nested" (read (read (.var "holder") "child") "x"),
    put "holder" "child" (.var "other"),
    .decl .var "alias" (.var "other")]
  let .ok scope s := link p (initialState World.probe p.regions []) | throw (IO.userError "alias link")
  let [obj,alias,other,holder,attach,x,y,z,snap,side,peer,copy,again,nested,redirect,rebind] := unitsOf scope
    | throw (IO.userError "alias rows")
  let pre := [obj,alias,other,holder,attach]
  let .ok () reached := Machine.runUnits 64 pre s | throw (IO.userError "alias prefix")
  check s reached pre [x,y,z] true
  check s reached pre [x,side,peer] true
  for (a,b,safe) in [(x,y,true),(x,z,true),(x,side,true),(x,peer,true),(x,snap,false),
      (x,copy,false),(x,again,false),(x,rebind,false),(x,nested,false),(y,nested,true),
      (redirect,nested,false)] do
    check s reached pre [a,b] safe
    check s reached pre [b,a] safe

/-- 8,128 inversions, with all receivers aliased. A single different
write target introduces a conflict even at the far end of the block. -/
private def reversal : IO Unit := do
  let keys := (List.range 128).map fun i => s!"p{i}"
  let p := Program.single ([
    .decl .const "obj" (.obj (keys.map fun k => .init (.str (.text k)) (.num 0))),
    .decl .const "alias" (.var "obj")] ++
    keys.map (fun k => put "alias" k (.num 1)) ++ [put "obj" "p0" (.num 2)])
  let .ok scope s := link p (initialState World.probe p.regions []) | throw (IO.userError "reversal link")
  let obj :: alias :: body := unitsOf scope | throw (IO.userError "reversal rows")
  let pre := [obj,alias]
  let .ok () reached := Machine.runUnits 4096 pre s | throw (IO.userError "reversal prefix")
  check s reached pre (body.take 128) true
  check s reached pre body false

public def main : IO Unit := do
  aliases
  reversal

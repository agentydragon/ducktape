module

import Operations.Machine.Outer.Basic

public section

open CoreJS EsmSplit.Approaches.Operations

private def setup : List (Nat × Stmt) :=
  [(0, .decl .let_ "live" (.bool false)),
   (1, .funDecl (.mk (.fixed "read") .normal false []
     [.expr (.assign (.var "live") (.bool true)), .ret (.num 7)])),
   (2, .funDecl (.mk (.fixed "other") .normal false [] [.ret (.num 7)])),
   (3, .funDecl (.mk (.fixed "register") .normal false ["f"] [.ret (.call (.var "f") [])]))]

private def tailUnits : List (Nat × Stmt) :=
  [(4, .expr (.call (.var "register") [.var "read"])), (5, .throw (.var "live"))]

private def splitProgram (callback : Name) : Program :=
  let names := [("live", "live"), ("register", "register")]
  ⟨"entry", [
    ⟨"provider", [], setup, names ++ [("read", "read"), ("other", "other")]⟩,
    ⟨"entry", [⟨"provider", names ++ [(callback, "read")]⟩], tailUnits, [("live", "live")]⟩]⟩

private def check (p : Program) (wrote : Bool) : IO Addr := do
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let rows := unitsOf linked
  let [row, suffix] := rows.drop setup.length | throw (IO.userError "missing registration or suffix")
  let budget := 128
  let .ok () pre := Machine.runUnits budget (rows.take setup.length) ready | throw (IO.userError "setup failed")
  let atRow := { pre with region := row.id + 1 }
  let inspect := fun n => MachineOuter.inspectStmt n row.env row.stmt atRow
  let .over .fuel := inspect 1 | throw (IO.userError "reached registration below budget")
  let .atCall site spare s := inspect budget | throw (IO.userError "missing registration")
  let [.obj callback] := site.args | throw (IO.userError "expected a callback")
  let .ok (.bool false) _ := readVar suffix.env "live" s | throw (IO.userError "unexpected write before registration")
  for abrupt in [false, true] do
    let reenter : Nat → Call World.probe := fun remaining _ receiver args => do
      unless remaining == spare && remaining < budget do unknown "wrong remaining fuel"
      let (.undef, [.obj actual]) := (receiver, args) | unknown "unexpected registration"
      unless actual == callback do unknown "wrong callback"
      let value ← Machine.call remaining (.obj actual) .undef []
      if abrupt then throwVal value else pure value
    let .throw reason afterCall := MachineOuter.run reenter budget [row, suffix] pre | throw (IO.userError "expected throw")
    unless reason == (if abrupt then .num 7 else .bool wrote) do throw (IO.userError "wrong continuation")
    let .ok (.bool live) _ := readVar suffix.env "live" afterCall | throw (IO.userError "missing live binding")
    unless live == wrote do throw (IO.userError "wrong callback effect")
  let .throw (.bool observed) _ := Machine.runUnits budget rows ready | throw (IO.userError "expected suffix throw")
  unless observed == wrote do throw (IO.userError "suffix saw wrong write")
  return callback

def main : IO Unit := do
  let source : Program := ⟨"entry", [⟨"entry", [], setup ++ tailUnits, [("live", "live")]⟩]⟩
  let callback ← check source true
  unless (← check (splitProgram "read") true) == callback do throw (IO.userError "split lost callback identity")
  if (← check (splitProgram "other") false) == callback then throw (IO.userError "missed retargeted import")

end

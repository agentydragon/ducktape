module

import EsmSplit.CoreJS.PrivateRoot
import EsmSplit.CoreJS.PrivateCall
import EsmSplit.CoreJS.PrivatePrefix

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

private def program (flag : Bool) (alias : Name) (reverse : Bool) : Program :=
  let body : List Stmt := [
    .funDecl (.mk (.fixed "read") .normal false [] [.ret (.num 7)]),
    .funDecl (.mk (.fixed "register") .normal false ["fn"] [.ret (.call (.var "fn") [])]),
    .decl .const "hidden" (.bool flag),
    .decl .const "result" (.call (.var "register") [.var "read"]),
    .decl .const "copy" (.var "result")]
  let names := [("result", "result"), ("alias", alias)]
  { entry := "main"
    modules :=
      [{ name := "main"
         imports := []
         body := (List.range body.length).zip body
         exports := if reverse then names.reverse else names }] }

private def exercise (left right : Name) : IO Unit := do
  let p := program false left false
  let q := program true right true
  let pair ← IO.ofExcept (checkProbePair p q)
  let some e := PrivatePrefix.check pair.before pair.after | throw (IO.userError "missing prefix")
  let before := pair.before.ready.assign e.cell (.bool false)
  let state := { before with region := e.cut.site.id + 1 }
  let result := some e.cut.site.result
  unless PrivateCall.isolated state e.cell [result] e.cut.site.pending do
    throw (IO.userError "result-only control should miss the alias")
  match PrivateRoot.check pair e.cell with
  | some publicRoots =>
    unless left == "copy" && right == "copy" do throw (IO.userError "accepted exposed or retargeted alias")
    have _coverage := publicRoots.coverage World.probe
    unless PrivateCall.isolated state e.cell (result :: publicRoots.roots) e.cut.site.pending do
      throw (IO.userError "rejected isolated exports")
  | none =>
    if left == "copy" && right == "copy" then throw (IO.userError "rejected reordered names")
  for (program, flag, localName) in [(p, false, left), (q, true, right)] do
    let some names := exports World.probe program | throw (IO.userError "missing exports")
    let some alias := names.lookup "alias" | throw (IO.userError "missing public alias")
    let .ok () final := runProgram World.probe [] 100 program | throw (IO.userError "program stopped")
    let expected := if localName == "hidden" then Val.bool flag else .num 7
    unless (final.cellAt alias).bind Binding.value == some expected do
      throw (IO.userError "wrong public observation")

def main : IO Unit := do
  exercise "copy" "copy"
  exercise "hidden" "hidden"
  exercise "copy" "result"

end

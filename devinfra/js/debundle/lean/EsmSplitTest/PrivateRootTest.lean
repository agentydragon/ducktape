module

import EsmSplit.CoreJS.CallIsolation
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Private.PrivateRoot
import EsmSplit.CoreJS.Equivalence.StateMatch
import Operations.Machine.Sites

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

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
  let [(_, env)] := pair.before.linked | throw (IO.userError "missing entry")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private binding")
  -- Both hoisted functions and the flag declaration precede register(read).
  let l ← IO.ofExcept (MachineSites.first pair.before 85 3 .lexical)
  let r ← IO.ofExcept (MachineSites.first pair.after 85 3 .lexical)
  let a := l.cut
  let b := r.cut
  let _ ← IO.ofExcept (b.expect a.callee a.argument)
  unless a.result == b.result && a.atCall.cellAt hidden == some ⟨some (.bool false), false⟩ do
    throw (IO.userError "wrong registration result or private flag")
  let some ⟨_⟩ := StateMatch.probe b.atCall (a.atCall.assign hidden (.bool true))
    | throw (IO.userError "registration changed more than the private flag")
  let isolated := fun roots =>
    CallIsolation.isolated a.atCall hidden (some a.result :: roots) a.callee [a.argument]
  unless isolated [] do throw (IO.userError "result-only control should miss the alias")
  match PrivateRoot.check pair hidden with
  | some publicRoots =>
    unless left == "copy" && right == "copy" do throw (IO.userError "accepted exposed or retargeted alias")
    have _coverage := publicRoots.coverage World.probe
    unless isolated publicRoots.roots do throw (IO.userError "rejected isolated exports")
  | none =>
    if left == "copy" && right == "copy" then throw (IO.userError "rejected reordered names")
  for (program, flag, localName) in [(p, false, left), (q, true, right)] do
    let some names := exports World.probe program | throw (IO.userError "missing exports")
    let some alias := names.lookup "alias" | throw (IO.userError "missing public alias")
    let .ok () final := Machine.runProgram World.probe [] 100 program | throw (IO.userError "program stopped")
    let expected := if localName == "hidden" then Val.bool flag else .num 7
    unless (final.cellAt alias).bind Binding.value == some expected do
      throw (IO.userError "wrong public observation")

private def indirect (flag capture : Bool) : Program :=
  let body : List Stmt := [
    .funDecl (.mk (.fixed "read") .normal false []
      [.ret (if capture then .var "hidden" else .num 7)]),
    .funDecl (.mk (.fixed "forward") .normal false [] [.ret (.call (.var "read") [])]),
    .decl .const "hidden" (.bool flag)]
  { entry := "main"
    modules :=
      [{ name := "main"
         imports := []
         body := (List.range body.length).zip body
         exports := [("inspect", "forward")] }] }

private def testStored (capture : Bool) : IO Unit := do
  let p := indirect false capture
  let q := indirect true capture
  let pair ← IO.ofExcept (checkProbePair p q)
  let [(_, env)] := pair.before.linked | throw (IO.userError "missing entry")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private binding")
  let some roots := PrivateRoot.check pair hidden | throw (IO.userError "expected identical export roots")
  let [("inspect", cell)] := roots.bindings | throw (IO.userError "missing public function")
  for (actual, flag) in [(p, false), (q, true)] do
    let .ok () s := Machine.runProgram World.probe [] 100 actual | throw (IO.userError "program stopped")
    if closed : roots.closed s then
      if capture then throw (IO.userError "missed indirect capture")
      have _graph := roots.graph closed (.bool (!flag))
      pure ()
    else unless capture do throw (IO.userError "rejected safe function graph")
    let .ok fn _ := readCell cell s | throw (IO.userError "missing exported function")
    let .ok v _ := Machine.call 100 fn .undef [] s | throw (IO.userError "exported function stopped")
    let expected := if capture then Val.bool flag else .num 7
    unless v == expected do throw (IO.userError "wrong indirect observation")

def main : IO Unit := do
  exercise "copy" "copy"
  exercise "hidden" "hidden"
  exercise "copy" "result"
  testStored false
  testStored true

end

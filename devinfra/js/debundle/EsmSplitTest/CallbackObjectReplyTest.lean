module

import EsmSplit.CoreJS.Callback.CallbackObjectReply
import EsmSplit.CoreJS.Modules.LinkWorld

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.RetainedCallback CoreJS.CallbackObjectReply

private def check (alias raised propagate : Bool) : IO Unit := do
  let value := if alias then Expr.var "send" else .obj []
  let exit := if raised then Stmt.throw value else .ret value
  let program := Program.single [
    .funDecl (.mk (.fixed "send") .normal false [] [exit]),
    .decl .const "result" (.call (.host "register") [.var "send"])]
  let linked := (← IO.ofExcept (checkLink program)).forWorld (host propagate) []
  let [fn, (id, .decl .const x (.call (.host "register") [.var "send"]), env)] := unitsOf linked.linked
    | throw (IO.userError "expected a direct registration")
  let .ok () before := Machine.runUnits 64 [fn] linked.ready
    | throw (IO.userError "registration was not reached")
  let s := { before with region := id + 1 }
  let .ok (.obj a) _ := readVar env "send" s | throw (IO.userError "missing callback")
  let some result := env.vars.lookup x | throw (IO.userError "missing result cell")
  let .ok (.handle k) handed := toW (.obj a) s | throw (IO.userError "callback was not handed over")
  if held : handed.world.handed[k]? = some a then
    let actual := Machine.call 20 (.obj a) .undef [] (withHostState handed (some k))
    let certify (b : Addr) (t : State (host propagate)) (threw : Bool)
        (called : actual = if threw then Res.throw (.obj b) t else .ok (.obj b) t) : IO Addr := do
      unless raised == threw do throw (IO.userError "callback changed completion kind")
      match allocated : t.objAt b, callback : t.objAt a with
      | some _, some _ =>
        if canonical : t.world.handed.findIdx? (· == a) = some k then
          have _reply := forward (s := handed) (n := 19) (raised := threw) (b := b) (t := t)
            held called ⟨canonical, callback⟩ allocated
          pure b
        else throw (IO.userError "the callback handle changed")
      | _, _ => throw (IO.userError "unallocated callback or payload")
    let b ← match called : actual with
      | .ok (.obj b) t => certify b t false called
      | .throw (.obj b) t => certify b t true called
      | _ => throw (IO.userError "expected an object reply")
    let final ← match Machine.runProgram (host propagate) [] 64 program with
      | .ok () u =>
        unless !(raised && propagate) && u.cellAt result == some ⟨some (.obj b), false⟩ do
          throw (IO.userError "changed the returned or caught object")
        pure u
      | .throw (.obj e) u =>
        unless raised && propagate && e == b && u.cellAt result == some ⟨none, false⟩ do
          throw (IO.userError "lost the thrown object or initialized the result")
        pure u
      | _ => throw (IO.userError "unexpected program outcome")
    let some j := final.world.handed.findIdx? (· == b) | throw (IO.userError "missing payload handle")
    unless (a == b) == alias && (k == j) == alias && final.world.handed[k]? == some a &&
        (show Option Nat from final.world.state) == some k && final.world.handed.size == (if alias then 1 else 2) do
      throw (IO.userError "confused a fresh object with the callback")
  else throw (IO.userError "registration handed over the wrong object")

def main : IO Unit := do
  for alias in [true, false] do
    check alias false false
    check alias true false
    check alias true true

end

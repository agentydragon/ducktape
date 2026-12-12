module

import EsmSplit.CoreJS.OpenCall

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

private def registration (abrupt : Bool) (arg : Expr) : List Stmt :=
  let invoke := Expr.call (.var "fn") []
  [.varDecl "live",
   .funDecl (.mk (.fixed "callback") .normal false []
     [.expr (.assign (.var "live") (.bool true)), .ret (.num 7)]),
   .funDecl (.mk (.fixed "register") .normal false ["fn"]
     [if abrupt then .throw invoke else .ret invoke]),
   .decl .const "result" (.call (.var "register") [arg])]

private def checkReply (abrupt : Bool) : IO Unit := do
  let program := Program.single (registration abrupt (.var "callback"))
  let linked ← IO.ofExcept (checkLink program)
  let some site := terminalCall? linked | throw (IO.userError "missed the linked registration")
  let [(_, env)] := linked.linked | throw (IO.userError "expected the entry module")
  let some live := env.vars.lookup "live" | throw (IO.userError "missing live binding")
  let some result := env.vars.lookup "result" | throw (IO.userError "missing result binding")
  let dispatch := site.pending.invoke (callFn 100) { linked.ready with region := site.id + 1 }
  for run in [dispatch, runProgram World.probe [] 102 program] do
    let state ← match abrupt, run with
      | false, .ok () s =>
        let .ok (.num 7) _ := readCell result s | throw (IO.userError "missing normal result")
        pure s
      | true, .throw (.num 7) s =>
        let some ⟨none, false⟩ := s.cellAt result | throw (IO.userError "throw initialized result")
        pure s
      | _, _ => throw (IO.userError "unexpected registration outcome")
    let .ok (.bool true) _ := readCell live state | throw (IO.userError "lost callback write")

def main : IO Unit := do
  checkReply false
  checkReply true
  let tdz := Program.single (registration false (.var "result"))
  let .throw (.error .reference _) _ := runProgram World.probe [] 102 tdz
    | throw (IO.userError "expected an argument read before initialization")
  if (terminalCall? (← IO.ofExcept (checkLink tdz))).isSome then
    throw (IO.userError "accepted a TDZ read before dispatch")
  let unanswered := Program.single (registration false (.prim (.globalRef "externalCallback") []))
  let .unknown (.unansweredHostRef (.binding "externalCallback")) _ :=
      runProgram World.probe [] 102 unanswered
    | throw (IO.userError "expected an unanswered host lookup before dispatch")
  if (terminalCall? (← IO.ofExcept (checkLink unanswered))).isSome then
    throw (IO.userError "accepted an unanswered argument as a reachable call")
  let extra := Program.single (registration false (.var "callback") ++ [.throw .null])
  if (terminalCall? (← IO.ofExcept (checkLink extra))).isSome then
    throw (IO.userError "ignored a trailing executable unit")

end

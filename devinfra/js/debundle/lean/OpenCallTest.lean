module

import EsmSplit.CoreJS.OpenCall
import Operations.MachineOuter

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

private def checkPrefix (abrupt tdz : Bool) : IO Unit := do
  let arg := if tdz then "seen" else "live"
  let program := Program.single (registration abrupt (.var "callback") ++
    [.funDecl (.mk (.fixed "observe") .normal false ["input"]
       [.expr (.assign (.var "live") (.var "result")), .ret (.var "input")]),
     .decl .const "seen" (.call (.var "observe") [.var arg]),
     .throw (.var "seen")])
  let linked ← IO.ofExcept (checkLink program)
  let [first, second, tail] := executableUnits linked | throw (IO.userError "unexpected schedule")
  let some start := directInitializer? linked.ready first | throw (IO.userError "missed first call")
  let step := start.pending.invoke (callFn 100) { linked.ready with region := start.id + 1 }
  let full := runProgram World.probe [] 102 program
  let [(_, env)] := linked.linked | throw (IO.userError "expected the entry module")
  if abrupt then
    for run in [step, full] do
      let .throw (.num 7) s := run | throw (IO.userError "continued past first throw")
      let some (.bool true) := linkedValue s env "live" | throw (IO.userError "lost write on throw")
      if (linkedValue s env "seen").isSome then throw (IO.userError "ran observer after throw")
    return
  let .ok () after := step | throw (IO.userError "first call failed")
  let next := directInitializer? after second
  if tdz then
    if next.isSome then throw (IO.userError "accepted a TDZ read after the prefix")
    let .throw (.error .reference _) s := full | throw (IO.userError "expected TDZ after prefix")
    let some (.bool true) := linkedValue s env "live" | throw (IO.userError "lost prefix write on TDZ")
    return
  let some site := next | throw (IO.userError "missed second call")
  let .bool true := site.argument | throw (IO.userError "read the pre-callback value")
  let resumed := (site.withRest callFn 98 [tail]).invoke (callFn 100) { after with region := site.id + 1 }
  for run in [resumed, full] do
    let .throw (.bool true) s := run | throw (IO.userError "suffix did not throw the observed value")
    let some (.num 7) := linkedValue s env "live" | throw (IO.userError "observer lost first result")

-- A single successful, effectful registration is recognized as a request.
-- Crossing it must record a checkpoint even when its effects are preserved.
private def checkRegistrationTrace : IO Unit := do
  let p := Program.single (registration false (.var "callback"))
  let linked ← IO.ofExcept (checkLink p)
  let [(_, env)] := linked.linked | throw (IO.userError "expected one module")
  let .fuel := runProgram World.probe [] 4 p | throw (IO.userError "expected exhausted callback fuel")
  let units := unitsOf linked.linked
  let .fuel := EsmSplit.Approaches.Operations.MachineOuter.run Machine.call 4 units linked.ready
    | throw (IO.userError "machine did not exhaust callback fuel")
  let .ok () full := runProgram World.probe [] 102 p | throw (IO.userError "registration failed")
  let some (.bool true) := linkedValue full env "live" | throw (IO.userError "callback did not write")
  let .ok () machine := EsmSplit.Approaches.Operations.MachineOuter.run Machine.call 102 units linked.ready
    | throw (IO.userError "machine registration failed")
  let some (.bool true) := linkedValue machine env "live"
    | throw (IO.userError "machine callback did not write")
  let some (.num 7) := linkedValue machine env "result"
    | throw (IO.userError "machine registration result was lost")
  if root : linked.ready.region = 0 then
    match split : executableUnits linked with
    | [u] =>
      have cursor : AfterPrefix p [] callFn 98 [u] linked.ready := by
        rw [← split]
        exact .start linked root
      match checked : directInitializer? linked.ready u with
      | some _ =>
        match ran : DirectCallSchedule.run callFn 102 [u] linked.ready with
        | .ok () next =>
          let some (.bool true) := linkedValue next env "live" | throw (IO.userError "captured call lost write")
          have _required : ¬ SuccessfulReplyPrefix p [] callFn 98 [u] linked.ready [] next [] := by
            intro trace
            cases trace with
            | runUnit _ ordinary => rw [checked] at ordinary; contradiction
          pure ()
        | _ => throw (IO.userError "captured call failed")
      | none => throw (IO.userError "missing direct registration")
    | _ => throw (IO.userError "expected a single executable unit")
  else throw (IO.userError "unexpected allocation region")

def main : IO Unit := do
  checkRegistrationTrace
  checkReply false
  checkReply true
  checkPrefix false false
  checkPrefix true false
  checkPrefix false true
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

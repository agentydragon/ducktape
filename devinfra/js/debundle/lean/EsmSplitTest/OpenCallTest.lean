module

import EsmSplit.CoreJS.TerminalCall
import Operations.Machine.Outer.Requests

open EsmSplit.Approaches.Operations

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
  let ⟨first, _⟩ ← IO.ofExcept (MachineSites.terminal linked 87 3)
  let [(_, env)] := linked.linked | throw (IO.userError "expected the entry module")
  let some live := env.vars.lookup "live" | throw (IO.userError "missing live binding")
  let some result := env.vars.lookup "result" | throw (IO.userError "missing result binding")
  for run in [first.cut.resume first.cut.production, Machine.runProgram World.probe [] 102 program] do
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
  let first ← IO.ofExcept (MachineSites.first linked 87 3 .lexical)
  let some ⟨none, false⟩ := first.cut.atCall.cellAt first.cut.result | throw (IO.userError "result already set")
  let full := Machine.runProgram World.probe [] 102 program
  let [(_, env)] := linked.linked | throw (IO.userError "expected the entry module")
  if abrupt then
    for run in [first.cut.resume first.cut.production, full] do
      let .throw (.num 7) s := run | throw (IO.userError "continued past first throw")
      let some (.bool true) := linkedValue s env "live" | throw (IO.userError "lost write on throw")
      if (linkedValue s env "seen").isSome then throw (IO.userError "ran observer after throw")
    return
  let next := first.next 1 .lexical
  if tdz then
    let .error "argument unavailable" := next | throw (IO.userError "expected a TDZ read after the prefix")
    let .throw (.error .reference _) s := full | throw (IO.userError "expected TDZ after prefix")
    let some (.bool true) := linkedValue s env "live" | throw (IO.userError "lost prefix write on TDZ")
    return
  let second ← IO.ofExcept next
  let some ⟨none, false⟩ := second.cut.atCall.cellAt second.cut.result | throw (IO.userError "observer already set")
  let .bool true := second.cut.argument | throw (IO.userError "read the pre-callback value")
  have _suffix := second.reached.withRest
  let resumed := second.cut.resume second.cut.production
  for run in [resumed, full] do
    let .throw (.bool true) s := run | throw (IO.userError "suffix did not throw the observed value")
    let some (.num 7) := linkedValue s env "live" | throw (IO.userError "observer lost first result")

-- A single successful, effectful registration is recognized as a request.
-- Crossing it must record a checkpoint even when its effects are preserved.
private def checkRegistrationTrace : IO Unit := do
  let p := Program.single (registration false (.var "callback"))
  let linked ← IO.ofExcept (checkLink p)
  let [(_, env)] := linked.linked | throw (IO.userError "expected one module")
  let .fuel := Machine.runProgram World.probe [] 4 p | throw (IO.userError "expected exhausted callback fuel")
  let units := unitsOf linked.linked
  let .fuel := MachineOuter.run Machine.call 4 units linked.ready
    | throw (IO.userError "machine did not exhaust callback fuel")
  for run in [Machine.runProgram World.probe [] 102 p, MachineOuter.run Machine.call 102 units linked.ready] do
    let .ok () s := run | throw (IO.userError "registration failed")
    let some (.bool true) := linkedValue s env "live" | throw (IO.userError "callback did not write")
    let some (.num 7) := linkedValue s env "result" | throw (IO.userError "missing registration result")
  match rows : executableUnits linked with
  | [(id, stmt, scope)] =>
    match found : MachineOuter.inspectStmt 102 scope stmt {linked.ready with region := id + 1} with
    | .atCall site spare state =>
      let pending : MachineOuter.Pending := ⟨id, site, spare, []⟩
      have hit : MachineOuter.Hit Machine.call 102 linked pending state :=
        ⟨by decide, [], stmt, scope, linked.ready, rows, rfl, found⟩
      let [_] := MachineOuter.requests Machine.call 102 linked | throw (IO.userError "expected one request")
      have _required : MachineOuter.requests Machine.call 102 linked ≠ [] :=
        List.ne_nil_of_mem ((MachineOuter.mem_requests Machine.call 102 linked).mpr hit)
      let .ok () next := pending.invoke Machine.call 102 state | throw (IO.userError "captured call failed")
      let some (.bool true) := linkedValue next env "live" | throw (IO.userError "captured call lost write")
      let some (.num 7) := linkedValue next env "result" | throw (IO.userError "missing captured result")
    | _ => throw (IO.userError "missing direct registration")
  | _ => throw (IO.userError "expected a single executable unit")

public def main : IO Unit := do
  checkRegistrationTrace
  checkReply false
  checkReply true
  checkPrefix false false
  checkPrefix true false
  checkPrefix false true
  let tdz := Program.single (registration false (.var "result"))
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 102 tdz
    | throw (IO.userError "expected an argument read before initialization")
  let unanswered := Program.single (registration false (.prim (.globalRef "externalCallback") []))
  let .unknown (.unansweredHostRef (.binding "externalCallback")) _ :=
      Machine.runProgram World.probe [] 102 unanswered
    | throw (IO.userError "expected an unanswered host lookup before dispatch")
  for program in [tdz, unanswered] do
    let linked ← IO.ofExcept (checkLink program)
    if (MachineSites.terminal linked 87 3).isOk || !(MachineOuter.requests Machine.call 102 linked).isEmpty then
      throw (IO.userError "reached dispatch after an unavailable argument")
  let extra := Program.single (registration false (.var "callback") ++ [.throw .null])
  if (MachineSites.terminal (← IO.ofExcept (checkLink extra)) 87 3).isOk then
    throw (IO.userError "ignored a trailing executable unit")

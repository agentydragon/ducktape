module

import Operations.RequestSegment

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations.RequestSegment

private abbrev host : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "fail" _ _ false, s => (.throw (.prim (.str "abrupt")), s ++ ["fail"])
    | _, s => (.unknown "unexpected call", s)

private def checkEnded (p : Program) (skip fuel : Nat) (wanted : Res host Unit → Bool) : IO Unit := do
  let link := (← IO.ofExcept (checkLink p)).forWorld host []
  let rows := unitsOf link.linked
  let .ended result _ ← IO.ofExcept (inspect fuel rows link.ready skip) | throw (IO.userError "expected terminal path")
  unless wanted result do throw (IO.userError "wrong terminal outcome")

/-- Five steps evaluate the operands of these literal-key reads and nullary calls.
The remaining ticks pay for dispatch, the statement frame and the final stop. -/
private def bounds (rhs : Expr) (production : Nat → Res host Unit → Bool) : IO Unit := do
  for binds in [true, false] do
    let stmt := if binds then Stmt.decl .const "x" rhs else .expr rhs
    let link := (← IO.ofExcept (checkLink (Program.single [stmt]))).forWorld host []
    let rows := unitsOf link.linked
    let [(_, _, env)] := rows | throw (IO.userError "expected one statement")
    let .ended .fuel _ ← IO.ofExcept (inspect 5 rows link.ready 0) | throw (IO.userError "zero ticks opened a request")
    for k in [1,2,3] do
      let .ask cut ← IO.ofExcept (inspect (5+k) rows link.ready 0) | throw (IO.userError "missed dispatch")
      unless production k (Machine.runUnits (5+k) rows link.ready) && production k (cut.resume cut.dispatch cut.state) do
        throw (IO.userError s!"wrong production outcome at {k} ticks")
      let returned := cut.resume (pure (.num 7)) cut.state
      let raised := cut.resume (throwVal (.str "x")) cut.state
      if k < 3 then
        unless (returned matches .fuel) && (raised matches .fuel) do throw (IO.userError "skipped frame or final stop")
      else
        let .ok () t := returned | throw (IO.userError "did not finish")
        unless t.region == 0 do throw (IO.userError "failed to leave region")
        if binds then
          let .ok (.num v) _ := readVar env "x" t | throw (IO.userError "failed to bind reply")
          unless v == 7 do throw (IO.userError "bound wrong value")
        let .throw (.str "x") t := raised | throw (IO.userError "did not unwind")
        unless t.region == cut.state.region && t.region != 0 do throw (IO.userError "throw left its region")
      unless (cut.resume (fun t => .unknown (.model "stop") t) cut.state matches .unknown (.model "stop") _)
          && (cut.resume (fun _ => .violated "premise") cut.state matches .violated "premise") do
        throw (IO.userError "masked immediate stop")

public def main : IO Unit := do
  bounds (.get (.str "abc") (.str "length")) fun k r => if k < 3 then r matches .fuel else r matches .ok () _
  bounds (.get .null (.str "x")) fun k r => if k < 3 then r matches .fuel else r matches .throw _ _
  bounds (.call (.num 1) []) fun k r => if k < 3 then r matches .fuel else r matches .throw _ _
  bounds (.get (.host "options") (.str "seed")) fun _ r => r matches .unknown _ _
  let arg := Expr.call (.host "fail") []
  let call := CoreJS.Stmt.decl .const "end" (.call (.host "outer") [arg])
  let failed := fun (r : Res host Unit) =>
    match r with
    | .throw (.str "abrupt") t => t.world.state == ["fail"] && t.region == 1
    | _ => false
  checkEnded (Program.single [call]) 0 100 failed
  checkEnded (Program.single [.decl .const "value" (.get arg (.str "x"))]) 0 100 failed
  checkEnded (Program.single [.expr arg, call]) 1 100 failed
  checkEnded (Program.single [call]) 0 0 (· matches .fuel)
  checkEnded (Program.single [.expr (.call (.host "unknown") []), call]) 1 100 (· matches .unknown _ _)
  let link := (← IO.ofExcept (checkLink (Program.single [.expr arg]))).forWorld host []
  if (inspect 100 (unitsOf link.linked) link.ready 1).isOk then
    throw (IO.userError "accepted a missing request because a different row throws")

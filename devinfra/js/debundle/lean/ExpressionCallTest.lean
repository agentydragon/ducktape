module

import EsmSplit.CoreJS.ExpressionCall
import Operations.MachineOuter

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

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

private def reenter (abrupt : Bool) (fuel : Nat) : Call World.probe := fun _ receiver args => do
  let (.undef, [callback]) := (receiver, args) | unknown "unexpected registration"
  let v ← callFn fuel callback .undef []
  if abrupt then throwVal v else pure v

private def machineReenter (abrupt : Bool) (initialFuel : Nat) : Nat → Call World.probe := fun remaining =>
  fun f receiver args => do
    unless remaining < initialFuel do unknown "machine did not pass remaining callback fuel"
    (reenter abrupt remaining) f receiver args

private def checkCut (p : Program) (abrupt : Bool) : IO Unit := do
  let linked ← IO.ofExcept (checkLink p)
  let dispatch := reenter abrupt
  let some (site, atCall) := expressionCut? linked dispatch 30 1 | throw (IO.userError "missing cut")
  let some [("live", cell)] := exports World.probe p | throw (IO.userError "missing live export")
  let .ok (.bool false) _ := readCell cell atCall | throw (IO.userError "incorrect prefix state")
  let resumed := (site.pending dispatch 30).invoke (dispatch 30) atCall
  let full := DirectCallSchedule.run dispatch 32 (unitsOf linked.linked) linked.ready
  -- MachineOuter invokes the same reentry adapter with the fuel left after
  -- the machine evaluates the callee and callback argument.
  let machine := EsmSplit.Approaches.Operations.MachineOuter.run (machineReenter abrupt 32) 32
    (unitsOf linked.linked) linked.ready
  for run in [resumed, full, machine] do
    let .throw value s := run | throw (IO.userError "expected a throw")
    match abrupt, value with
    | true, .num 7 | false, .bool true => pure ()
    | _, _ => throw (IO.userError "wrong suffix behavior after registration")
    let .ok (.bool true) _ := readCell cell s | throw (IO.userError "lost callback write")
  if (expressionCut? linked dispatch 0 1).isSome then
    throw (IO.userError "fuel exhaustion counted as reaching dispatch")

private def callbackAtCut (p : Program) : IO Addr := do
  let linked ← IO.ofExcept (checkLink p)
  let some (site, _) := expressionCut? linked callFn 30 1 | throw (IO.userError "missing registration")
  let [.obj callback] := site.args | throw (IO.userError "expected a callback")
  return callback

def main : IO Unit := do
  let source : Program := ⟨"entry", [⟨"entry", [], setup ++ tailUnits, [("live", "live")]⟩]⟩
  let moved := splitProgram "read"
  let callback ← callbackAtCut source
  unless (← callbackAtCut moved) == callback do throw (IO.userError "split lost the callback")
  for p in [source, moved] do
    checkCut p false
    checkCut p true
    let .throw (.bool true) _ := runProgram World.probe [] 32 p
      | throw (IO.userError "expected the suffix to observe the callback write")
  -- Same call text and return value, but the imported callback no longer writes live.
  let wrong := splitProgram "other"
  if (← callbackAtCut wrong) == callback then throw (IO.userError "missed retargeted callback")
  let .throw (.bool false) _ := runProgram World.probe [] 32 wrong
    | throw (IO.userError "retargeting did not change the observable write")
  let wrongLinked ← IO.ofExcept (checkLink wrong)
  let .throw (.bool false) _ := EsmSplit.Approaches.Operations.MachineOuter.run (machineReenter false 32) 32
      (unitsOf wrongLinked.linked) wrongLinked.ready
    | throw (IO.userError "machine reentry missed the retargeted callback")

end

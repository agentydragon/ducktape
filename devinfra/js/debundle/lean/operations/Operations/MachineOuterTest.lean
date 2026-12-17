module

import Operations.MachineOuterOrdered

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private abbrev world : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "choose" (.prim .undef) [] false, s => (.done (.host "outer"), s ++ ["choose"])
    | .host "inner" (.prim .undef) [] false, s => (.done (.prim (.num 3)), s ++ ["inner"])
    | .host "fail" (.prim .undef) [] false, s => (.throw (.prim (.str "failed")), s ++ ["fail"])
    | _, s => (.unknown "unexpected production dispatch", s)

private def receiver (raises : Bool) (n : Nat) : Call world := fun f this args => do
  unless this == .undef do unknown "wrong receiver"
  match f, args with
  | .host "outer", [.num 3] =>
    -- The callee and argument each run their own nested call.
    unless n == 46 do unknown "wrong initializer budget"
    modifyState fun s => { s with out := s.out.push "outer" }
    if raises then throwVal (.str "after write") else pure (.num 7)
  | .host "record", [.num 7] =>
    unless n == 54 do unknown "wrong expression budget"
    modifyState fun s => { s with out := s.out.push "record" }
    pure (.num 9)
  | _, _ => unknown "wrong intercepted operation"

private def exampleProgram (inner : String) := Program.single [
  .decl .const "x" (.call (.call (.host "choose") []) [.call (.host inner) []]),
  .expr (.call (.host "record") [.var "x"]),
  .decl .const "done" (.bool true)]

private def opened (inner : String) (fuel : Nat) (raises : Bool) : IO (Res world Unit) := do
  let link := (← IO.ofExcept (checkLink (exampleProgram inner))).forWorld world []
  return MachineOuter.schedule (receiver raises) fuel link

public def main : IO Unit := do
  let .ok () normal ← opened "inner" 64 false | throw (IO.userError "did not finish")
  unless normal.world.state == ["choose", "inner"] && normal.out == #["outer", "record"] &&
      normal.region == 0 do throw (IO.userError "wrong order, interception or region")
  let .throw (.str "after write") abrupt ← opened "inner" 64 true
    | throw (IO.userError "lost reply throw")
  unless abrupt.world.state == normal.world.state && abrupt.out == #["outer"] && abrupt.region != 0 do
    throw (IO.userError "reply throw lost the write or resumed")
  let .throw (.str "failed") early ← opened "fail" 64 false
    | throw (IO.userError "lost argument throw")
  unless early.world.state == ["choose", "fail"] && early.out.isEmpty do
    throw (IO.userError "opened before the argument returned")
  for n in [0, 1, 2, 3, 4, 17] do
    unless (← opened "inner" n false) matches .fuel do
      throw (IO.userError "short run reached publication")

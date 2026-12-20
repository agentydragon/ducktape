module

import Operations.Machine.Outer.Requests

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

open MachineOuter in
private def checkRequests : IO Unit := do
  let l := (← IO.ofExcept (checkLink (exampleProgram "inner"))).forWorld world []
  match seen : requests (receiver false) 64 l with
  | [(first, s), (second, t)] =>
    have hit : Hit (receiver false) 64 l second t :=
      (mem_requests _ _ l).mp (by rw [seen]; exact .tail _ (.head _))
    have _suffix := hit.factor
    unless first.site.callee == .host "outer" && first.site.args == [.num 3] &&
        first.spare == 46 && first.rest.length == 2 && s.world.state == ["choose", "inner"] &&
        s.out.isEmpty && second.site.callee == .host "record" && second.site.args == [.num 7] &&
        second.spare == 54 && second.rest.length == 1 && t.out == #["outer"] do
      throw (IO.userError "changed request order, states, suffixes or budgets")
  | _ => throw (IO.userError "lost an outer request or recorded a nested call")
  let [(raised, _)] := requests (receiver true) 64 l
    | throw (IO.userError "expected only the throwing request")
  unless raised.site.callee == .host "outer" do throw (IO.userError "wrong throwing request")
  let early := (← IO.ofExcept (checkLink (exampleProgram "fail"))).forWorld world []
  unless (requests (receiver false) 64 early).isEmpty do
    throw (IO.userError "argument throw reached dispatch")
  for n in [0, 1, 2, 17] do
    unless (requests (receiver false) n l).isEmpty do throw (IO.userError "premature dispatch")
  let [(tight, _)] := requests (receiver false) 18 l
    | throw (IO.userError "lost the request when the handler stopped")
  unless tight.spare == 0 do throw (IO.userError "borrowed dispatch fuel")

public def main : IO Unit := do
  checkRequests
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

module

import Operations.SingleArgumentCall

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- An immutable outer cell cannot be incremented. Shadowing it with a
parameter must instead update the argument and leave the outer cell alone. -/
public def main : IO Unit := do
  for (param, kind) in [("x", DeclKind.let_), ("x", .const), ("calls", .const)] do
    let p := Program.single [
      .funDecl (.mk (.fixed "advance") .normal false [param] [
        .expr (.assignOp (.var "calls") .add (.num 1)),
        .ret (.binary .add (.var param) (.var "calls"))] none),
      .decl kind "calls" (.num 9)]
    let .ok mods ready := link p (initialState World.probe p.regions [])
      | throw (IO.userError "missing link")
    let [_, init] := unitsOf mods | throw (IO.userError "missing initializer")
    let .ok callee _ := readVar init.env "advance" ready | throw (IO.userError "missing closure")
    let shadow := param == "calls"
    if !shadow && (SingleArgumentCall.check? ready callee (.num 21)).isSome then
      throw (IO.userError "accepted an uninitialized increment")
    let .ok () reached := Machine.runUnits 8 [init] ready | throw (IO.userError "lost initializer")
    let accepted := SingleArgumentCall.check? reached callee (.num 21)
    if !shadow && kind == .const then
      if accepted.isSome then throw (IO.userError "accepted an immutable increment")
      continue
    let some c := accepted | throw (IO.userError "lost live increment")
    let .fuel := Machine.call (c.machineCost-1) callee .undef [.num 21] reached
      | throw (IO.userError "call completed below its budget")
    let .ok value actual := Machine.call c.machineCost callee .undef [.num 21] reached
      | throw (IO.userError "lost call")
    let .ok after _ := readVar init.env "calls" actual | throw (IO.userError "lost counter")
    unless (value, after) == (if shadow then (.num 44, .num 9) else (.num 31, .num 10)) do
      throw (IO.userError "wrong parameter or captured binding")

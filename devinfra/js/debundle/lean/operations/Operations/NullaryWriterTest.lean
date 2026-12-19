module

import Operations.NullaryWriter

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

public def main : IO Unit := do
  for kind in [DeclKind.let_, .const] do
    let p := Program.single [
      .funDecl (.mk (.fixed "twice") .normal false [] (NullaryWriter.body "calls" 1 42) none),
      .decl kind "calls" (.num 9)]
    let .ok mods ready := link p (initialState World.probe p.regions [])
      | throw (IO.userError "missing writer link")
    let [_, init] := unitsOf mods | throw (IO.userError "missing initializer")
    let .ok callee _ := readVar init.env "twice" ready | throw (IO.userError "missing hoisted function")
    if (NullaryWriter.check? ready callee).isSome then
      throw (IO.userError "accepted the writer before its captured cell was initialized")
    let .ok () reached := Machine.runUnits 8 [init] ready | throw (IO.userError "lost initializer")
    let some c := NullaryWriter.check? reached callee | do
      if kind == .const then continue
      throw (IO.userError "writer not recognized after mutable initialization")
    if kind == .const then throw (IO.userError "accepted a write to an immutable cell")
    let .ok first _ := readVar init.env "calls" reached | throw (IO.userError "missing original snapshot")
    let .fuel := Machine.call (c.machineCost-1) callee .undef [] reached
      | throw (IO.userError "call completed below its budget")
    let .ok value actual := Machine.call c.machineCost callee .undef [] reached | throw (IO.userError "lost call")
    let .ok after _ := readVar init.env "calls" actual | throw (IO.userError "missing later snapshot")
    unless first == .num 9 && after == .num 10 && value == .num 42 do
      throw (IO.userError "writer and snapshot did not distinguish the two orders")
    let some again := NullaryWriter.check? actual callee | throw (IO.userError "failed to summarize the second call")
    let .ok _ twice := Machine.call again.machineCost callee .undef [] actual | throw (IO.userError "lost second call")
    let .ok last _ := readVar init.env "calls" twice | throw (IO.userError "missing final snapshot")
    unless last == .num 11 do throw (IO.userError "second call reused the initial store")

module

import Checker.Machine.Footprint.Known

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def arrow (params : List Name) (body : List Stmt) : Expr :=
  .func (.mk (.fixed "") .arrow false params body none)

private def const (x : Name) (e : Expr) : Stmt := .decl .const x e
private def call (f : Name) (args : List Expr := []) : Expr := .call (.var f) args
private def host (args : List Expr := []) : Expr := .call (.host "external") args
private def record (n : Float) : Expr := .obj [.init (.str "v") (.num n)]
private def read (x : Name) : Expr := .get (.var x) (.str "v")

private inductive Verdict where
  /-- Both statements have summaries, and they may swap. -/
  | swap
  /-- Both have summaries, but they meet or need a fact the prefix lost. -/
  | keep
  /-- One of them has no summary. -/
  | opaque
  deriving BEq, Repr

private def linkUnits (body : List Stmt) : IO (State World.probe × List LinkedUnit) := do
  let p := Program.single body
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  return (ready, unitsOf linked)

/-- Compare the last `n` statements with their reversal, after the ones before them. -/
private def decide (n : Nat) (body : List Stmt) : IO Verdict := do
  let (ready, units) ← linkUnits body
  let window := units.drop (units.length-n)
  let k := (Footprint.Known.start ready).extend (units.take (units.length-n))
  if (k.compare? window window.reverse List.reverse fun rows same => by rw [List.map_reverse, same]).isSome then
    return .swap
  return if window.all fun u => (Footprint.summary? k.state u).isSome then .keep else .opaque

/-- The summary of the last statement from the exactly known state. -/
private def lastSummary (body : List Stmt) : IO (Option (Option (Nat × Bool))) := do
  let (ready, units) ← linkUnits body
  let some u := units.getLast? | throw (IO.userError "empty program")
  let k := (Footprint.Known.start ready).extend units.dropLast
  return some ((Footprint.summary? k.state u).map fun x => (x.threshold, x.throws))

public def main : IO Unit := do
  let check (name : String) (expected : Verdict) (body : List Stmt) (window := 2) := do
    let got ← decide window body
    unless got == expected do throw (IO.userError s!"{name}: {repr got} instead of {repr expected}")
  let start := const "start" (host)
  let box := const "box" (record 1)
  let label := const "label" (.str "ready")
  let counter := Stmt.decl .let_ "calls" (.num 0)
  let assign (n : Float) := Stmt.expr (.assign (.var "calls") (.num n))
  let put (n : Float) := Stmt.expr (.assign (.member (.var "box") (.str "v")) (.num n))
  let count := const "count" (arrow [] [assign 1, .ret (.num 7)])
  let twice := const "twice" (arrow ["x"] [.ret (.binary .add (.var "x") (.var "x"))])
  -- Both statements follow the host call and use only what it cannot reach.
  check "literals" .swap [start, const "a" (.num 1), label]
  check "own read" .swap [start, box, const "picked" (read "box"), label]
  check "two allocations" .swap [start, box, const "other" (record 2)]
  check "two arrays" .swap [start, const "a" (.arr [.num 1]), const "b" (.arr [.num 2])]
  check "local call" .swap [start, twice, const "picked" (call "twice" [.num 21]), label]
  check "two local calls" .swap [start, twice, const "a" (call "twice" [.num 1]), const "b" (call "twice" [.num 2])]
  check "writer beside a literal" .swap [start, counter, count, const "a" (call "count"), label]
  check "own property write beside a literal" .swap [start, box, put 2, label]
  check "class beside a literal" .swap [start, .decl .const "C" (.cls (.fixed "C") false (.mk (.fixed "C") .classCtor false [] [] none)
    [.method false (.str "m") (.mk (.fixed "m") .method false [] [.ret (.num 1)] none)]), label]
  check "completed reads" .swap [start, box, .expr (.var "box"), .expr (.var "box")]
  -- The two footprints meet, but both orders leave the same state.
  check "two writes of one value" .swap [start, counter, assign 1, assign 1]
  check "two calls that write one value" .swap [start, counter, count, const "a" (call "count"), const "b" (call "count")]
  check "overwritten value" .swap [start, counter, assign 1, assign 2, assign 1] (window := 3)
  check "three allocations" .swap [start, box, const "other" (record 2), label] (window := 3)
  -- The two orders end differently.
  check "two writes of one binding" .keep [start, counter, assign 1, assign 2]
  check "two writes of one property" .keep [start, box, put 2, put 3]
  check "property read by its neighbor" .keep [start, box, put 2, const "seen" (read "box")]
  check "property of an object handed to the host" .keep [box, const "start" (host [.var "box"]), put 2, label]
  check "last value differs" .keep [start, counter, assign 1, assign 2, assign 3] (window := 3)
  -- Reading an uninitialized binding throws an error object of the realm.
  check "binding read by its neighbor" .opaque [start, const "a" (.num 1), const "b" (.var "a")]
  check "write captured by a call" .keep [start, counter, count, const "a" (call "count"),
    const "seen" (.var "calls")]
  -- The host may keep and change what it can reach.
  check "object handed to the host" .keep [box, const "start" (host [.var "box"]), const "picked" (read "box"), label]
  check "closure handed to the host" .keep [counter,
    const "start" (host [arrow [] [assign 1]]), const "seen" (.var "calls"), label]
  -- The reply is unknown, so the binding that holds it stays uninitialized here.
  check "reply of the host" .opaque [start, const "seen" (.var "start"), label]
  -- Neither statement may be the host call, since it can throw or stop.
  check "across the host call" .opaque [start, label]
  check "two host calls" .opaque [start, const "again" (host)]
  -- A throw stops the second statement of either order.
  check "throwing neighbor" .keep [start, .throw (.num 1), label]
  let threw ← lastSummary [box, .throw (read "box")]
  unless threw matches some (some (_, true)) do throw (IO.userError "expected a summary that throws")
  let opaqueCall ← lastSummary [start]
  unless opaqueCall matches some none do throw (IO.userError "summarized a host call")
  -- Exhaustion is part of the summary: this pair has different thresholds.
  let some (some (short, false)) ← lastSummary [label] | throw (IO.userError "expected a literal summary")
  let some (some (long, false)) ← lastSummary [twice, const "a" (call "twice" [.num 1])]
    | throw (IO.userError "expected a call summary")
  unless short < long do throw (IO.userError "expected a longer call")

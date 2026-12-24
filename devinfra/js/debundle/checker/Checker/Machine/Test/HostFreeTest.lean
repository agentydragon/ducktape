module

import Checker.Machine.Prefix
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def fn (name : Name) (params : List Name) (body : List Stmt) : Stmt :=
  .funDecl (.mk (.fixed name) .normal false params body none)

private def arrow (params : List Name) (body : List Stmt) : Expr :=
  .func (.mk (.fixed "") .arrow false params body none)

private def add (x : Name) (n : Float) : Stmt := .expr (.assignOp (.var x) .add (.num n))
private def call (f : Name) (args : List Expr := []) : Expr := .call (.var f) args
private def declare (e : Expr) : Stmt := .decl .const "x" e

/-- The budget of the last statement after running the ones before it. -/
private def last (body : List Stmt) : IO (Option Nat) := do
  let p := Program.single body
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  let units := unitsOf linked
  let some u := units.getLast? | throw (IO.userError "empty program")
  let .ok () reached := Machine.runUnits 200 units.dropLast ready | throw (IO.userError "the prefix stopped")
  let some b := HostFree.budget? reached u | return none
  -- The certified boundary is also where the ordinary machine changes result.
  let .fuel := Machine.runUnits (b.threshold-1) [u] reached | throw (IO.userError "finished below the threshold")
  let .ok () next := Machine.runUnits b.threshold [u] reached | throw (IO.userError "stopped at the threshold")
  unless (StateMatch.probe next b.next).isSome do throw (IO.userError "wrong post-state")
  return some b.threshold

private def caught (rest : List Stmt := []) : Stmt :=
  .expr (.call (arrow [] (rest ++ [.decl .let_ "x" (.str "inner"),
    .tryCatch (.block [.throw (.var "x")]) (some "x") (.block [.ret (.var "x")])])) [])

private def counter := Stmt.decl .let_ "calls" (.num 9)

/-- The increment is refused before its captured cell is initialized. -/
private def uninitialized : IO Unit := do
  let p := Program.single [fn "f" [] [add "calls" 1, .ret (.num 1)], declare (call "f"), counter]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw (IO.userError "link failed")
  let [_, use, _] := unitsOf linked | throw (IO.userError "unexpected units")
  if (HostFree.budget? ready use).isSome then throw (IO.userError "accepted an uninitialized increment")

/-- Two orders of a call and a declaration agree at every budget exactly
when the call neither reads nor writes what the declaration does. -/
private def crossing : IO Unit := do
  for (body, safe) in [([.decl .let_ "x" (.num 1), .ret (.var "x")], true), ([add "calls" 1], false),
      ([.ret (.var "peer")], false)] do
    let p := Program.single [counter, .expr (.call (arrow [] body) []), .decl .let_ "peer" (.var "calls")]
    let .ok linked ready := link p (initialState World.probe p.regions [])
      | throw (IO.userError "link failed")
    let [first, use, peer] := unitsOf linked | throw (IO.userError "unexpected units")
    unless (MachinePrefix.compare? ready [first, use, peer] [first, peer, use] false).isSome == safe do
      throw (IO.userError s!"wrong crossing decision, expected {safe}")

public def main : IO Unit := do
  let accept (name : String) (body : List Stmt) (cost : Option Nat := none) := do
    let some n ← last body | throw (IO.userError s!"refused {name}")
    if let some k := cost then unless n == k do throw (IO.userError s!"{name}: {n} instead of {k}")
  let refuse (name : String) (body : List Stmt) := do
    if (← last body).isSome then throw (IO.userError s!"accepted {name}")
  -- Costs proved independently for these shapes by the exact call laws.
  accept "caught throw" [caught] (some 29)
  accept "forwarded closure" [fn "id" ["a"] [.ret (.var "a")], declare (call "id" [arrow [] []])] (some 17)
  accept "writer" [counter, fn "f" [] [add "calls" 1, .ret (.num 42)], declare (call "f")] (some 22)
  -- Function bodies are executed, not recognized.
  accept "statement before the throw" [caught [.decl .const "y" (.num 1)]]
  accept "two writes" [counter, fn "f" [] [add "calls" 1, add "calls" 2, .ret (.var "calls")], declare (call "f")]
  accept "two arguments" [fn "f" ["a", "b"] [.ret (.binary .mul (.var "a") (.var "b"))],
    declare (call "f" [.num 6, .num 7])]
  accept "nested calls" [counter, fn "g" [] [add "calls" 1], fn "f" [] [.expr (call "g"), .expr (call "g")],
    .expr (call "f")]
  accept "recursion" [fn "f" ["n"] [.ite (.binary .lt (.var "n") (.num 1)) (.ret (.num 1))
      (.ret (.binary .mul (.var "n") (call "f" [.binary .sub (.var "n") (.num 1)])))],
    declare (call "f" [.num 5])]
  accept "object result" [fn "f" ["a"] [.ret (.obj [.init (.str "k") (.var "a")])], declare (call "f" [.num 1])]
  accept "finally" [counter, .tryFinally (.expr (.var "calls")) (.block [add "calls" 1])]
  let record := Stmt.decl .const "r" (.obj [.init (.str "k") (.obj [.init (.str "n") (.num 3)]),
    .method (.str "m") (.mk (.fixed "m") .normal false ["a"] [.ret (.get .this (.str "k"))] none)])
  accept "property path in a body" [record, fn "f" ["o"] [.ret (.get (.get (.var "o") (.str "k")) (.str "n"))],
    declare (call "f" [.var "r"])]
  accept "method call" [record, declare (.callMethod (.var "r") (.str "m") [.num 1])]
  -- A parameter shadows the captured counter.
  accept "shadowed increment" [.decl .const "calls" (.num 9),
    fn "f" ["calls"] [add "calls" 1, .ret (.var "calls")], declare (call "f" [.num 21])]
  refuse "immutable increment" [.decl .const "calls" (.num 9), fn "f" [] [add "calls" 1, .ret (.num 1)],
    declare (call "f")]
  refuse "inherited property" [record, declare (.get (.var "r") (.str "toString"))]
  refuse "getter" [.decl .const "r" (.obj [.getter (.str "k") (.mk (.fixed "k") .normal false [] [.ret (.num 1)] none)]),
    declare (.get (.var "r") (.str "k"))]
  -- Any operation the host could answer or observe stops the interpreter,
  -- including below a function call and in an untaken-looking position.
  let host := Expr.call (.host "external") []
  refuse "host call" [.expr host]
  refuse "host call below a function" [fn "f" [] [.expr host], .expr (call "f")]
  refuse "caught host call" [.tryCatch (.expr host) none (.block [])]
  refuse "truthiness of a host value" [.ite (.host "external") (.block []) (.block [])]
  refuse "equality with a host value" [declare (.binary .eq (.host "external") .null)]
  refuse "typeof a host value" [declare (.unary .typeof (.host "external"))]
  -- The realm chooses the ReferenceError object, even when it is caught.
  refuse "caught uninitialized read" [fn "f" [] [.ret (.var "late")],
    .tryCatch (.expr (call "f")) (some "e") (.block [.expr (.var "e")]), .decl .let_ "late" (.num 1),
    .tryCatch (.expr (.call (arrow [] [.expr (.var "z"), .decl .let_ "z" (.num 1)]) [])) (some "e") (.block [])]
  refuse "write to an immutable binding" [.decl .const "k" (.num 1), .expr (.assign (.var "k") (.num 2))]
  uninitialized
  crossing
  -- Exponential work is abandoned instead of hanging the checker.
  refuse "doubling recursion" [fn "f" [] [.expr (call "f"), .expr (call "f")], .expr (call "f")]

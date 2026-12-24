module

import Checker.Machine.Scope.Check
import Checker.Startup.Transfer
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker
open MachineScope

private def visit (values : List Expr) (body : Expr) : Stmt :=
  .loop [.expr (.seq (.assign (.var "i") (.num 0)) (.assign (.var "rows") (.arr values)))]
    (.binary .lt (.var "i") (.get (.var "rows") (.str "length")))
    (.assignOp (.var "i") .add (.num 1)) (.expr body) false

private def expectResult (ss : List Stmt) (expected : Float) : IO Unit := do
  let .throw (.num n) _ := Machine.runProgram World.probe [] 512 (.single ss)
    | throw (IO.userError "expected loop result")
  unless n == expected do throw (IO.userError s!"expected {expected}, got {n}")

private def expect (values : List Expr) (expected : Float) : IO Unit := do
  -- The parameter shadows the loop index; the sum is a live capture.
  let add := Expr.func (.mk (.fixed "") .normal false ["i"]
    [.ite (.binary .lt (.var "i") (.num 0)) (.throw (.var "sum"))
      (.expr (.assignOp (.var "sum") .add (.var "i")))])
  let step := Expr.seq (.assign (.var "item") (.get (.var "rows") (.var "i")))
    (.call (.var "add") [.var "item"])
  let stmt := visit values step
  unless supported stmt do throw (IO.userError "rejected expression loop")
  let p : List Stmt := [
    .decl .let_ "i" .undef, .decl .let_ "rows" .undef, .decl .let_ "item" .undef,
    .decl .let_ "sum" (.num 0), .decl .const "add" add, stmt,
    .throw (.binary .add (.var "sum") (.num 100))]
  expectResult p expected

private def saveReader (value : Expr) : Stmt :=
  let read := Expr.func (.mk (.fixed "") .normal false [] [.ret value])
  .expr (.assign (.member (.var "readers") (.var "i")) read)

private def captures (body : List Stmt) (kind : DeclKind) (first second outer : Float) : IO Unit := do
  let stmt := Stmt.loop [.decl kind "i" (.num 0)] (.binary .lt (.var "i") (.num 2))
    (.assignOp (.var "i") .add (.num 1)) (.block body) false
  unless supported stmt do throw (IO.userError "rejected scoped loop")
  let start := [Stmt.decl .var "i" (.num 7), .decl .const "readers" (.arr []), stmt]
  let read := fun index => Expr.call (.get (.var "readers") (.num index)) []
  expectResult (start ++ [.throw (read 0)]) first
  expectResult (start ++ [.throw (read 1)]) second
  expectResult (start ++ [.throw (.var "i")]) outer

-- The first two declarations exchange. The retained loop has the same
-- free cells but a different enclosing scope in the split module.
private def retainedLoop : IO Unit := do
  let source := "var i = 5; const n = 2; for (var i = 0; i < n; i += 1) {} export { i };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let move := Operation.move ⟨"entry.mjs", "limit.mjs", [1], .exact []⟩
  let next ← IO.ofExcept ((graph.apply move []).mapError (·.reason))
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let rows := OrderedMachine.scheduleRows pair
  let [before] := rows.before.units.drop 2 | throw (IO.userError "expected loop suffix")
  let [after] := rows.after.units.drop 2 | throw (IO.userError "lost loop suffix")
  unless (before.stmt matches .loop ..) && before.env != after.env do
    throw (IO.userError "expected a changed loop scope")
  let _ ← IO.ofExcept (MachineFamily.schedule pair 2 rows)
  let moved ← IO.ofExcept (checkLinkedMove [] pair true)
  unless (⟨pair, moved.proof⟩ : CheckedSchedule _ _ _).checkedFor?.isSome do
    throw (IO.userError "loop suffix required a shared run")
  let some i := after.env.vars.lookup "i" | throw (IO.userError "missing loop variable")
  let .ok () final := Machine.runProgram World.probe [] 256 next.layout.installed
    | throw (IO.userError "loop did not complete")
  unless (final.cellAt i).bind Binding.value == some (.num 2) do
    throw (IO.userError "wrong final loop index")
  let wrong : LinkedUnit := (after.id, after.stmt, { after.env with vars := ("n", i) :: after.env.vars })
  if (sameUnits? [before] [wrong]).isSome then
    throw (IO.userError "accepted the loop index in place of its bound")

private def checkForOf : IO Unit := do
  let loop := Stmt.forOf .const (.name "x") (.arr [.num 0, .num 1]) (.expr
    (.assign (.member (.var "readers") (.var "x"))
      (.func (.mk (.fixed "") .normal false [] [.ret (.var "x")]))))
  unless supported loop do throw (IO.userError "rejected a for-of with a captured binding")
  let start := [Stmt.decl .let_ "x" (.num 7), .decl .const "readers" (.arr []), loop]
  for index in ([0, 1] : List Float) do
    expectResult (start ++ [.throw (.call (.get (.var "readers") (.num index)) [])]) index
  expectResult (start ++ [.throw (.var "x")]) 7
  -- The source sees the uninitialized loop name, not the outer array.
  let tdz := Stmt.forOf .let_ (.name "x") (.var "x") (.block [])
  unless supported tdz do throw (IO.userError "rejected a for-of with a shadowed source")
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 128
      (.single [.decl .const "x" (.arr []), tdz])
    | throw (IO.userError "for-of source missed its temporal dead zone")
  let pause := Expr.prim .awaitValue [.undef]
  for s in [Stmt.forOf .let_ (.name "x") pause (.block []),
      .forOf .let_ (.defaultValue (.name "x") pause) (.arr []) (.block []),
      .forOf .let_ (.name "x") (.arr []) (.expr pause)] do
    if supported s then throw (IO.userError "accepted a suspending for-of")

public def main : IO Unit := do
  checkForOf
  retainedLoop
  -- Body-local cells are fresh even when the loop index is shared.
  let locals := [Stmt.decl .let_ "local" (.binary .add (.var "i") (.num 10)),
    saveReader (.binary .add (.var "i") (.var "local"))]
  captures locals .let_ 10 12 7
  captures locals .var 12 13 2
  -- Continue skips the throw but still copies the let cell before the update.
  let skip := [saveReader (.var "i"), .cont, .throw (.num 99)]
  captures skip .let_ 0 1 7
  captures skip .var 2 2 2
  -- The initializer's closure keeps the original cell even on turn one.
  let initial := Expr.func (.mk (.fixed "") .normal false [] [.ret (.var "i")])
  let first := Stmt.loop [.decl .let_ "i" (.num 0), .decl .let_ "read" initial] (.bool true) .undef
    (.block [.expr (.assign (.var "i") (.num 1)), .throw (.call (.var "read") [])]) false
  unless supported first do throw (IO.userError "rejected capturing initializer")
  expectResult [first] 0
  let once := Stmt.loop [] (.bool false) .undef (.block [
    .varDecl "x", .expr (.assignOp (.var "x") .add (.num 1))]) true
  unless supported once do throw (IO.userError "rejected post-test loop with a bare var")
  expectResult [.expr (.assign (.var "x") (.num 3)), once, .throw (.var "x")] 4
  expect [] 100
  expect [.num 7, .num 3] 110
  expect [.num 7, .num (-1), .num 3] 7
  if supported (visit [.num 1] (.prim .awaitValue [.var "i"])) then
    throw (IO.userError "accepted a loop with a suspending body")
  let pause := Stmt.expr (.prim (.await .discard) [.var "pending"])
  if supported (.loop [.decl .let_ "i" (.num 0)] (.bool false) .undef (.block [pause]) false) ||
      supported (.loop [pause] (.bool false) .undef (.block []) false) then
    throw (IO.userError "accepted an initializer or body that can save the stack")

module

import CoreJS.Machine.Job

open CoreJS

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
  let start := [Stmt.decl .var "i" (.num 7), .decl .const "readers" (.arr []), stmt]
  let read := fun index => Expr.call (.get (.var "readers") (.num index)) []
  expectResult (start ++ [.throw (read 0)]) first
  expectResult (start ++ [.throw (read 1)]) second
  expectResult (start ++ [.throw (.var "i")]) outer

private def checkForOf : IO Unit := do
  expectResult [.decl .let_ "n" (.num 0),
    .forOf .const (.name "x") (.str "𝄞x")
      (.expr (.assign (.var "n") (.binary .add (.var "n") (.num 1)))),
    .throw (.var "n")] 2
  let loop := Stmt.forOf .const (.name "x") (.arr [.num 0, .num 1]) (.expr
    (.assign (.member (.var "readers") (.var "x"))
      (.func (.mk (.fixed "") .normal false [] [.ret (.var "x")]))))
  let start := [Stmt.decl .let_ "x" (.num 7), .decl .const "readers" (.arr []), loop]
  for index in ([0, 1] : List Float) do
    expectResult (start ++ [.throw (.call (.get (.var "readers") (.num index)) [])]) index
  expectResult (start ++ [.throw (.var "x")]) 7
  -- The source sees the uninitialized loop name, not the outer array.
  let tdz := Stmt.forOf .let_ (.name "x") (.var "x") (.block [])
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 128
      (.single [.decl .const "x" (.arr []), tdz])
    | throw (IO.userError "for-of source missed its temporal dead zone")

public def main : IO Unit := do
  checkForOf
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
  expectResult [first] 0
  let once := Stmt.loop [] (.bool false) .undef (.block [
    .varDecl "x", .expr (.assignOp (.var "x") .add (.num 1))]) true
  expectResult [.expr (.assign (.var "x") (.num 3)), once, .throw (.var "x")] 4
  expect [] 100
  expect [.num 7, .num 3] 110
  expect [.num 7, .num (-1), .num 3] 7

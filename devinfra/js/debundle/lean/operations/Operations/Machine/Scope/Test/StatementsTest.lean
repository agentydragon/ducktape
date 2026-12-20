module

import Operations.Machine.Scope.Check
import EsmSplit.CoreJS.Equivalence.UnitMatch

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def save (value : Expr) : Stmt := .expr (.assign (.var "result") value)

private def expect (label : String) (stmt : Stmt) (expected : Float) : IO Unit := do
  unless supported stmt do throw (IO.userError s!"{label}: scope check failed")
  let program := Program.single [
    .decl .let_ "result" (.num 0), .decl .const "err" (.num 10), stmt,
    .throw (.binary .add (.var "result") (.var "err"))]
  let .throw (.num actual) _ := Machine.runProgram World.probe [] 192 program
    | throw (IO.userError s!"{label}: expected numeric result")
  unless expected == actual do throw (IO.userError s!"{label}: got {actual}")

private def checkOpaque : IO Unit := do
  let decls := [("result", DeclKind.var)]
  let funs : List OpaqueHoist := [("helper", 0, .ordinary false)]
  let vars : List (Name × Addr) := [("result", ⟨1, 0⟩), ("helper", ⟨1, 1⟩), ("input", ⟨1, 2⟩)]
  let env : Env := ⟨vars, .undef, none⟩
  for action in [OpaqueRun.world, .closures [("result", 0, false)]] do
    let stmt := Stmt.opaque 7 decls funs ["input", "missing"] action
    unless supported stmt do throw (IO.userError "opaque statement failed scope check")
    let agrees := fun name =>
      let other := { env with vars := (name, ⟨1, 3⟩) :: vars }
      (LinkedBehavior.sameUnits? [(0, stmt, env)] [(0, stmt, other)]).isSome
    unless agrees "unrelated" do throw (IO.userError "unrelated binding blocked opaque scope")
    for name in ["result", "helper", "input", "missing"] do
      if agrees name then throw (IO.userError s!"opaque scope ignored changed binding: {name}")

/-- The first await tick can retain an environment even when all free cells agree. -/
private def checkPausedScope : IO Unit := do
  let stmt := Stmt.expr (.prim (.await (.assign "dst")) [.var "src"])
  let env : Env := ⟨[("src", ⟨0, 0⟩), ("dst", ⟨0, 1⟩), ("unused", ⟨0, 2⟩)], .undef, none⟩
  let small := env.capture stmt.free
  unless (LinkedBehavior.sameUnits? [(0, stmt, env)] [(0, stmt, small)]).isSome do
    throw (IO.userError "fixture changed a free binding")
  if supported stmt then throw (IO.userError "scope checker accepted a retained assignment environment")
  let state := { initialState World.probe 1 [] with
    cells := #[#[⟨some (.bool true), true⟩, ⟨some .undef, true⟩, ⟨some .undef, true⟩], #[]] }
  for (current, unused) in [(env, some (⟨0, 2⟩ : Addr)), (small, none)] do
    let .ok (.paused (.bool true) [.assignPut saved (.name "dst"), .exprStmt]) _ :=
      Machine.run 1 (.stmt current stmt, []) state | throw (IO.userError "missing first-tick assignment frame")
    unless saved.vars.lookup "unused" == unused do throw (IO.userError "wrong retained environment")

/-- Each effect appends one digit to the same captured cell. -/
private def record (digit : Expr) : Expr :=
  .assign (.var "result") (.binary .add (.binary .mul (.var "result") (.num 10)) digit)

/-- Getter 1, argument 2, method 3, catch the actual reason, finally 5. -/
private def protectedCall (body : List Stmt) : Stmt :=
  let getter := Func.mk (.fixed "get m") .method false [] (.expr (record (.num 1)) :: body)
  let invoke := Expr.callMethod (.obj [.getter (.str "m") getter]) (.str "m") [record (.num 2)]
  .tryFinally (.tryCatch (.expr invoke) (some "err") (.expr (record (.var "err"))))
    (.expr (record (.num 5)))

private def checkGetter : IO Unit := do
  let s := { initialState World.probe 1 [] with region := 1 }
  let .ok cell start := newCell ⟨some (.num 0), true⟩ s
    | throw (IO.userError "missing result cell")
  let env : Env := ⟨[("result", cell)], .undef, none⟩
  let method := fun (tail : List Stmt) =>
    Stmt.ret (.func (.mk (.fixed "method") .normal false [] (.expr (record (.num 3)) :: tail)))
  for (body, expected) in [([method []], (1235 : Float)), ([.throw (.num 4)], 145),
      ([method [.throw (.num 4)]], 12345)] do
    let stmt := protectedCall body
    unless supported stmt do throw (IO.userError "guarded method call failed scope check")
    let .ok .normal final := Machine.execStmt 256 env stmt start
      | throw (IO.userError "guarded method call did not finish normally")
    let .ok (.num actual) _ := readCell cell final | throw (IO.userError "lost result cell")
    unless actual == expected do
      throw (IO.userError s!"getter, call and handlers recorded {actual}, expected {expected}")

  -- A refusal cuts off the argument, catch and finally. The getter already wrote 1.
  let refuse := protectedCall [.expr (.prim (.unresolvedImport (some "main") "../missing.mjs") [])]
  unless supported refuse do throw (IO.userError "refusing getter failed scope check")
  let .unknown (.model _) stopped := Machine.execStmt 256 env refuse start
    | throw (IO.userError "a handler intercepted a model refusal")
  unless readCell cell stopped matches .ok (.num 1) _ do
    throw (IO.userError "refusing getter lost its write or resumed later effects")

  -- With an ordinary realm the same write succeeds and the method runs.
  let write := Stmt.expr (.assign (.member (.prim .getPrototypeOf [.obj []]) (.str "x")) (.num 1))
  let edit := protectedCall [write, method []]
  unless supported edit do throw (IO.userError "writing getter failed scope check")
  let .ok .normal final := Machine.execStmt 256 env edit start
    | throw (IO.userError "unrestricted prototype write failed")
  unless readCell cell final matches .ok (.num 1235) _ do
    throw (IO.userError "unrestricted prototype write skipped the method")
  let sealedWorld := { World.probe with sealed := [(objectProto.index, "sealed-object")] }
  let .ok sealedCell before := newCell ⟨some (.num 0), true⟩ { initialState sealedWorld 1 [] with region := 1 }
    | throw (IO.userError "missing sealed-world result cell")
  let .violated "sealed-object" := Machine.execStmt 256 ⟨[("result", sealedCell)], .undef, none⟩ edit before
    | throw (IO.userError "a handler intercepted a sealed write")

private def checkReturn : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let s := initialState World.probe 1 []
  -- Entry, two three-step returns, two finally frames and the terminal observation.
  let stmt := Stmt.tryFinally (.ret (.num 1)) (.ret (.num 2))
  let .fuel := Machine.execStmt 9 env stmt s
    | throw (IO.userError "finished before observing the finalizer's return")
  let .ok (.ret (.num 2)) _ := Machine.execStmt 10 env stmt s
    | throw (IO.userError "the pending return overrode the finalizer")

public def main : IO Unit := do
  checkGetter
  checkReturn
  checkOpaque
  checkPausedScope
  let construct := Expr.new (.prim (.globalRef "RegExp") []) [.str "x", .str "g"]
  unless supported (.tryCatch (.block [save construct]) none
      (.block [save (.regexp ⟨"x", "g"⟩)])) do
    throw (IO.userError "constructor with literal fallback")
  expect "normal skips catch" (.tryCatch (.block [save (.num 2)]) none
    (.block [save (.num 9)])) 12
  expect "unbound catch keeps prior effects" (.tryCatch
    (.block [save (.num 1), .throw (.num 3), save (.num 9)]) none
    (.block [save (.binary .add (.var "result") (.num 4))])) 15
  expect "catch shadows outer binding" (.tryCatch (.block [.throw (.num 3)]) (some "err")
    (.block [.decl .const "copy" (.var "err"), save (.var "copy")])) 13
  expect "rethrow reaches outer catch" (.tryCatch
    (.block [.tryCatch (.block [.throw (.num 1)]) none (.block [.throw (.num 7)])])
    (some "err") (.block [save (.var "err")])) 17
  expect "skip throwing alternate" (.ite (.num 1) (save (.num 6)) (.throw (.num 3))) 16
  expect "choose alternate" (.ite (.num 0) (.throw (.num 3)) (save (.num 8))) 18
  expect "catch throwing test" (.tryCatch
    (.ite (.var "missing") (save (.num 1)) (save (.num 2))) none (save (.num 7))) 17
  expect "finally sees outer binding" (.tryFinally
    (.block [.decl .const "err" (.num 3), save (.var "err")])
    (save (.binary .add (.var "result") (.var "err")))) 23
  expect "normal finalizer preserves throw and effects" (.tryCatch
    (.tryFinally (.throw (.num 3)) (save (.num 5))) (some "err")
    (save (.binary .add (.var "result") (.var "err")))) 18
  expect "throw overrides continue" (.tryFinally .cont (.throw (.num 7))) 7
  expect "break overrides throw" (.breakScope (.tryFinally (.throw (.num 2)) .brk)) 10
  expect "break crosses unrelated label" (.labelScope "outer" (.block [
    .labelScope "inner" (.tryFinally (.breakTo "outer") (save (.num 6))), save (.num 7)])) 16
  let jump := Stmt.labelContinue "outer" (.tryFinally .brk (.continueTo "outer"))
  unless supported jump do throw (IO.userError "labelled continue rejected")
  let .ok .cont _ := Machine.execStmt 64 ⟨[], .undef, none⟩ jump (initialState World.probe 1 [])
    | throw (IO.userError "labelled continue did not override break")
  let pause := Stmt.expr (.prim .awaitValue [.var "pending"])
  if supported (.tryCatch (.block []) none (.block [pause])) then
    throw (IO.userError "accepted a handler that could retain the stack")
  if supported (.tryFinally (.block []) (.block [pause])) then
    throw (IO.userError "accepted a finalizer that could retain the stack")

module

import CoreJS.Machine.Job

open CoreJS

private def save (value : Expr) : Stmt := .expr (.assign (.var "result") value)

private def expect (label : String) (stmt : Stmt) (expected : Float) : IO Unit := do
  let program := Program.single [
    .decl .let_ "result" (.num 0), .decl .const "err" (.num 10), stmt,
    .throw (.binary .add (.var "result") (.var "err"))]
  let .throw (.num actual) _ := Machine.runProgram World.probe [] 192 program
    | throw (IO.userError s!"{label}: expected numeric result")
  unless expected == actual do throw (IO.userError s!"{label}: got {actual}")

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
    let .ok .normal final := Machine.execStmt 256 env stmt start
      | throw (IO.userError "guarded method call did not finish normally")
    let .ok (.num actual) _ := readCell cell final | throw (IO.userError "lost result cell")
    unless actual == expected do
      throw (IO.userError s!"getter, call and handlers recorded {actual}, expected {expected}")

  -- A refusal cuts off the argument, catch and finally. The getter already wrote 1.
  let refuse := protectedCall [.expr (.prim (.unresolvedImport "main" "../missing.mjs") [])]
  let .unknown (.model _) stopped := Machine.execStmt 256 env refuse start
    | throw (IO.userError "a handler intercepted a model refusal")
  unless readCell cell stopped matches .ok (.num 1) _ do
    throw (IO.userError "refusing getter lost its write or resumed later effects")

  -- With an ordinary realm the same write succeeds and the method runs.
  let write := Stmt.expr (.assign (.member (.prim .getPrototypeOf [.obj []]) (.str "x")) (.num 1))
  let edit := protectedCall [write, method []]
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

private def checkOpaqueClosureCount : IO Unit := do
  let initial := { initialState World.probe 1 [] with region := 1 }
  let .ok first s := newCell ⟨some .undef, true⟩ initial |
    throw (IO.userError "could not allocate first opaque declaration")
  let .ok second s := newCell ⟨some .undef, true⟩ s |
    throw (IO.userError "could not allocate second opaque declaration")
  let env : Env := ⟨[("first", first), ("second", second)], .undef, none⟩
  let mismatch := Stmt.opaque 0 [("first", .let_), ("second", .let_)] [] []
    (.closures [{ name := "first", length := 0, constructibility := true }])
  let .unknown (.model _) after := Machine.execStmt 64 env mismatch s |
    throw (IO.userError "opaque closure/declaration count mismatch was accepted")
  unless readCell first after matches .ok .undef _ && readCell second after matches .ok .undef _ do
    throw (IO.userError "opaque count validation wrote a declaration before rejecting the mismatch")

private def checkAccessorStaticIdentity : IO Unit := do
  let instanceAccessor : Accessor := { key := "#value", isStatic := false, getter := none, setter := none }
  let static : Accessor := { key := "#value", isStatic := true, getter := none, setter := none }
  let accessors := Accessor.upsert (Accessor.upsert #[] instanceAccessor) static
  unless accessors.size == 2 &&
      (accessors.find? (fun accessor => accessor.key == "#value" && !accessor.isStatic)).isSome &&
      (accessors.find? (fun accessor => accessor.key == "#value" && accessor.isStatic)).isSome do
    throw (IO.userError "same private spelling merged static and instance accessors")

public def main : IO Unit := do
  checkGetter
  checkReturn
  checkOpaqueClosureCount
  checkAccessorStaticIdentity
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
  let .ok .cont _ := Machine.execStmt 64 ⟨[], .undef, none⟩ jump (initialState World.probe 1 [])
    | throw (IO.userError "labelled continue did not override break")

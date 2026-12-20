module

import Operations.Machine.Scope.Check

public section

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def fn (body : Stmt) : Func := .mk (.fixed "") .normal false [] [body]

private def invoke (body : Stmt) : Expr := .call (.func (fn body)) []

private theorem scopedInvoke {body : Stmt} : Scoped (invoke body) := by
  refine Scoped.call (f := .func (fn body)) ?_ .nil
  intro w e e' agree k l ret
  exact EsmSplit.Approaches.Operations.OrderedGlobalRead.Immediate.eval (.inlineFunc agree) ret

-- Use an effectful base expression; its result must be the receiver.
private def run (props : List PropDef) (es : List Expr) (args : Args es) : Res World.probe Machine.Ret :=
  let expr := Expr.callMethod (invoke (.ret (.obj props))) (.str "m") es
  have _proof : Scoped expr := Scoped.callMethod scopedInvoke (by
    intro w e e' agree k l ret n
    cases n with
    | zero => rfl
    | succ n => exact ret.value n (.str "m")) args
  Machine.run 128 (.expr ⟨[], .undef, none⟩ expr, []) (initialState World.probe 1 [])

-- The first abrupt operation wins, even with a pending super call frame.
private def superThrow (key : Expr) (prop : PropDef) (expected : Float) : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let .ok (.val (.obj home)) s := Machine.run 128 (.expr env (.obj [.proto (.obj [prop])]), [])
      (initialState World.probe 1 []) | throw (IO.userError "super home")
  let expr := Expr.callSuper key [invoke (.throw (.num 4))]
  let some _ := check expr | throw (IO.userError "lost scoped super call")
  let scope := {env with home := some home, this := .obj home}
  let .throw (.num err) _ := Machine.run 128 (.expr scope expr, []) s
    | throw (IO.userError "expected abrupt super call")
  unless err == expected do throw (IO.userError "wrong super call order")

-- Read on the home object's prototype but write on the receiver.
private def superAssignment : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let proto := Expr.obj [.init (.str "x") (.num 7)]
  let .ok (.val (.obj home)) s := Machine.run 128 (.expr env (.obj [.proto proto]), [])
      (initialState World.probe 1 []) | throw (IO.userError "super home")
  let .ok (.val (.obj receiver)) s := Machine.run 128 (.expr env (.obj []), []) s
    | throw (IO.userError "super receiver")
  let scope := {env with home := some home, this := .obj receiver}
  let expr := Expr.assign (.superMember (.str "x")) (.getSuper (.str "x"))
  let some _ := check expr | throw (IO.userError "lost scoped super assignment")
  let .ok _ after := Machine.run 128 (.expr scope expr, []) s
    | throw (IO.userError "super assignment")
  let some (.data (.num x) ..) := (after.objAt receiver).bind (·.props.lookup (.str "x"))
    | throw (IO.userError "missing receiver property")
  unless x == 7 do throw (IO.userError "wrong super value")

private def mark (text : String) : Expr := .prim .log [.str (.text text)]

private def parent (tag : String) (offset : Float) : Expr :=
  let seeded := Expr.binary .add (.get .this (.str "seed")) (.num offset)
  let method := Expr.func (.mk (.fixed "m") .normal false ["v"] [
    .expr (mark (tag ++ ".call")), .ret (.binary .add seeded (.var "v"))])
  .obj [
    .getter (.str "x") (.mk (.fixed "get x") .method false [] [
      .expr (mark (tag ++ ".get")), .ret seeded]),
    .setter (.str "x") (.mk (.fixed "set x") .method false ["v"] [
      .expr (mark (tag ++ ".set")), .expr (.assign (.member .this (.str "seen")) (.var "v"))]),
    .getter (.str "m") (.mk (.fixed "get m") .method false [] [
      .expr (mark (tag ++ ".lookup")), .ret method])]

private def retarget (name : Name) : Expr :=
  .prim .setPrototypeOf [.var "home", .var name]

/-- Call a literal method through an unrelated object. Its own x must
not shadow the accessor on the home object's parent. Both objects have
their own seed and write destination so either receiver is observable. -/
private def borrowed (expr : Expr) (before : List Stmt := []) : IO (Res World.probe Unit) := do
  let some _ := check expr | throw (IO.userError "lost scope evidence inside the borrowed method")
  let home := Expr.obj [
    .proto (.var "old"), .init (.str "seed") (.num 90), .init (.str "seen") (.num 0),
    .method (.str "run") (.mk (.fixed "run") .method false [] [.ret expr])]
  let receiver := Expr.obj [
    .init (.str "seed") (.num 7), .init (.str "x") (.num 99), .init (.str "seen") (.num 0),
    .init (.str "run") (.get (.var "home") (.str "run"))]
  let setup := [Stmt.decl .const "old" (parent "old" 1), .decl .const "other" (parent "new" 10),
    .decl .const "home" home, .decl .const "receiver" receiver]
  let report := fun (value : Expr) => Stmt.expr (.prim .log [value])
  return Machine.runProgram World.probe [] 512 (.single (setup ++ before ++ [
    report (.callMethod (.var "receiver") (.str "run") []),
    report (.get (.var "receiver") (.str "seen")),
    report (.get (.var "home") (.str "seen")),
    report (.get (.var "receiver") (.str "x"))]))

private def expectBorrowed (expr : Expr) (expected : Array String) (before : List Stmt := []) : IO Unit := do
  let .ok () s ← borrowed expr before | throw (IO.userError "borrowed method did not return")
  unless s.out == expected do throw (IO.userError s!"borrowed method logged {s.out}, expected {expected}")

private def superEffects : IO Unit := do
  let key := Expr.seq (mark "key") (.str "x")
  let rhs := Expr.seq (mark "rhs") (.num 5)
  let add := Expr.assignOp (.superMember key) .add rhs
  expectBorrowed add #["key", "old.get", "rhs", "old.set", "13", "13", "0", "99"]
  expectBorrowed add #["key", "new.get", "rhs", "new.set", "22", "22", "0", "99"]
    [.expr (retarget "other")]

  -- Changing the base inside the key precedes creation of the reference.
  let switchKey := Expr.seq (retarget "other") key
  expectBorrowed (.getSuper switchKey) #["key", "new.get", "17", "0", "0", "99"]
  expectBorrowed (.assign (.superMember switchKey) rhs) #["key", "rhs", "new.set", "5", "5", "0", "99"]
  expectBorrowed (.assignOp (.superMember switchKey) .add rhs)
    #["key", "new.get", "rhs", "new.set", "22", "22", "0", "99"]
  expectBorrowed (.update (.superMember switchKey) true false)
    #["key", "new.get", "new.set", "17", "18", "0", "99"]
  expectBorrowed (.assignLogical (.superMember switchKey) .or rhs)
    #["key", "new.get", "17", "0", "0", "99"]

  -- The getter has already supplied the callee when the argument changes
  -- the prototype back. Call must still use that callee with the borrower.
  let select := Expr.seq (retarget "other") (.str "m")
  let argument := Expr.seq (retarget "old") rhs
  expectBorrowed (.callSuper select [argument]) #["new.lookup", "rhs", "new.call", "22", "0", "0", "99"]

  -- If the RHS changes the saved base, preserve prior effects and stop
  -- before either setter. Reinstalling the same parent remains safe.
  let change := fun name => Expr.assignOp (.superMember key) .add (.seq (retarget name) rhs)
  let .unknown (.model "the right-hand side changed the super base") s ← borrowed (change "other")
    | throw (IO.userError "accepted a write after the super base changed")
  unless s.out == #["key", "old.get", "rhs"] do throw (IO.userError "wrong effects at the changed-base stop")
  expectBorrowed (change "old") #["key", "old.get", "rhs", "old.set", "13", "13", "0", "99"]

  let badKey := Expr.seq (mark "key") (invoke (.throw (.num 41)))
  for expr in [Expr.getSuper badKey, .callSuper badKey [rhs], .assign (.superMember badKey) rhs] do
    let .throw (.num 41) s ← borrowed expr | throw (IO.userError "lost a computed key throw")
    unless s.out == #["key"] do throw (IO.userError "a failed key ran its consumer")

def main : IO Unit := do
  superAssignment
  superEffects
  let getter := PropDef.getter (.str "m") (fn (.throw (.num 3)))
  superThrow (invoke (.throw (.num 2))) getter 2
  superThrow (.str "m") getter 3
  superThrow (.str "m") (.method (.str "m") (fn (.throw (.num 5)))) 4
  let pause := Expr.prim .awaitValue [.var "pending"]
  for expr in [Expr.callSuper pause [], .callSuper (.str "m") [pause],
      .getSuper pause, .assign (.superMember pause) (.num 1)] do
    if (check expr).isSome then throw (IO.userError "accepted a suspended super frame")

  let proto := Expr.obj [.init (.str "x") (.num 1),
    .method (.str "m") (fn (.ret (.get .this (.str "x"))))]
  let .ok (.val (.num x)) _ := run [.proto proto, .init (.str "x") (.num 2)] [] .nil
    | throw <| IO.userError "inherited method call"
  unless x == 2 do throw <| IO.userError "used prototype instead of receiver"

  let arg := invoke (.throw (.num 4))
  let .throw (.num err) _ := run [.getter (.str "m") (fn (.throw (.num 3)))]
      [arg] (.cons scopedInvoke .nil)
    | throw <| IO.userError "expected getter throw"
  unless err == 3 do throw <| IO.userError "evaluated argument before getter"

  let .throw (.num err) _ := run [.method (.str "m") (fn (.throw (.num 5)))]
      [arg] (.cons scopedInvoke .nil)
    | throw <| IO.userError "expected argument throw"
  unless err == 4 do throw <| IO.userError "called method after argument throw"

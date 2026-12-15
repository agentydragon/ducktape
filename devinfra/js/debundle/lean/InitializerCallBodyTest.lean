module

import EsmSplit.CoreJS.InitializerCallBody

open CoreJS CoreJS.InitializerCallBody

private abbrev ProbeState := State World.probe

private def inScope : Env :=
  { vars := [("owner", ⟨1, 0⟩), ("result", ⟨3, 0⟩)], this := .undef }

private def withWrapper (env : Env) : Env :=
  { env with vars := ("initialize", ⟨2, 0⟩) :: env.vars }

private def readResult (s : ProbeState) : Option Val := (s.cellAt ⟨3, 0⟩).bind (·.value)

private def predeclared : ProbeState :=
  let cell : Binding := { value := none, mutable := false }
  let s := initialState World.probe 4 []
  { s with cells := ((s.cells.set! 1 #[cell]).set! 2 #[cell]).set! 3 #[cell] }

private def source (body : Expr) : LinkedUnit := (2, .decl .const "result" body, inScope)

private def candidate : LinkedUnit := (2, .decl .const "result" (.call (.var "initialize") []), withWrapper inScope)

private def require (holds : Bool) (why : String) : IO Unit :=
  unless holds do throw (IO.userError why)

private def install (s : ProbeState) (id : Nat) (env : Env) (stmt : Stmt) : IO ProbeState :=
  match runUnit 64 env id stmt s with
  | .ok .normal t => pure t
  | _ => throw (IO.userError "test setup failed to initialize a declaration")

private def installWrapper (s : ProbeState) (closed : Env) (body : Expr) : IO ProbeState :=
  install s 1 (withWrapper closed)
    (.decl .const "initialize" (.func (.mk (.fixed "initialize") .arrow false [] [.ret body])))

private def installOwner (body : List Stmt) : IO ProbeState :=
  install predeclared 0 inScope (.decl .const "owner"
    (.obj [.method (.str "make") (.mk (.fixed "make") .method false ["item"] body)]))

private def log (text : JSString) : Expr := .prim .log [.str text]

private def methodInit : Expr :=
  .callMethod (.var "owner") (.str "make") [.seq (log "argument") (.obj [])]

private def check (s : ProbeState) (closed : Env) (body : Expr) : IO ProbeState := do
  let wrapped ← installWrapper s closed body
  let H := wrapped.heap[2]!
  let C := wrapped.cells[2]!
  require (checkPrivateUnitAt? s 2 H C (source body) candidate).isSome "rejected the linked wrapper"
  pure wrapped

private def getData (s : ProbeState) (addr : Addr) (key : String) : Option Val := do
  let obj ← s.objAt addr
  match obj.props.lookup (.str key) with
  | some (.data value ..) => some value
  | _ => none

private def normal : IO Unit := do
  let initial ← installOwner [
    .expr (log "factory"),
    .ret (.obj [.init (.str "receiver") .this, .init (.str "argument") (.var "item")])]
  let wrapped ← check initial inScope methodInit
  let .ok .normal t := runUnit 68 candidate.env candidate.id candidate.stmt wrapped |
    throw (IO.userError "expected the wrapped initializer to complete")
  require (t.out == #["argument", "factory"]) "argument and method ran out of order"
  require (t.region == 0 && readResult t == some (.obj ⟨3, 1⟩)) "allocation or result changed regions"
  require (getData t ⟨3, 1⟩ "receiver" == some (.obj ⟨1, 0⟩)) "method received the wrong this"
  require (getData t ⟨3, 1⟩ "argument" == some (.obj ⟨3, 0⟩)) "argument lost its identity"

  let H := wrapped.heap[2]!
  let some wrapper := H[0]? | throw (IO.userError "missing wrapper")
  let some (.closure f closed fields) := wrapper.code | throw (IO.userError "expected a closure")
  let rejected (other : Obj) :=
    (checkPrivateUnitAt? initial 2 (H.set! 0 other) wrapped.cells[2]! (source methodInit) candidate).isNone
  require (rejected { wrapper with kind := .proxy ⟨⟨1, 0⟩, ⟨1, 0⟩, false⟩ })
    "accepted a proxy carrying the expected closure code"
  let ctor := Func.mk f.display .classCtor false [] [.ret methodInit]
  require (rejected { wrapper with code := some (.closure ctor closed fields) })
    "accepted a class constructor with the expected body"
  let deferred := Func.opaque f.display .arrow false 0 0 0 [] .world
  require (rejected { wrapper with code := some (.closure deferred closed fields) })
    "accepted a deferred arrow"

  let wrongScope := { inScope with vars := ("owner", ⟨4, 0⟩) :: inScope.vars }
  let some owner := initial.cellAt ⟨1, 0⟩ | throw (IO.userError "missing owner binding")
  let rebound : ProbeState := { initial with cells := initial.cells.set! 4 #[owner] }
  let wrong ← installWrapper rebound wrongScope methodInit
  require (checkPrivateUnitAt? rebound 2 wrong.heap[2]! wrong.cells[2]! (source methodInit) candidate).isNone
    "a same-valued capture from a different live binding was accepted"
  let changedBody ← installWrapper initial inScope (.call (.get (.var "owner") (.str "make"))
    [.seq (log "argument") (.obj [])])
  require (checkPrivateUnitAt? initial 2 changedBody.heap[2]! changedBody.cells[2]!
    (source methodInit) candidate).isNone "a wrapper that lost the method receiver was accepted"
  require (checkPrivateUnitAt? initial 2 #[] initial.cells[2]! (source methodInit) candidate).isNone
    "an uninitialized wrapper was accepted"
  let .ok _ exposed := toW (.obj ⟨2, 0⟩) wrapped | throw (IO.userError "expected a wrapper handle")
  require (checkPrivateUnitAt? exposed 2 wrapped.heap[2]! wrapped.cells[2]!
    (source methodInit) candidate).isNone "a wrapper region visible to the host was accepted"

private def abrupt : IO Unit := do
  let initial ← installOwner [.expr (log "factory"), .throw (.var "item")]
  let wrapped ← check initial inScope methodInit
  let .throw value t := runUnit 68 candidate.env candidate.id candidate.stmt wrapped |
    throw (IO.userError "expected the wrapped initializer to throw")
  require (t.out == #["argument", "factory"]) "argument and throwing factory ran out of order"
  require (value == .obj ⟨3, 0⟩ && t.region == 3) "throw lost its identity or region"
  require (readResult t == none) "throw incorrectly initialized the result"

private def hostCall : IO Unit := do
  let body := Expr.call (.host "factory") [.obj []]
  let wrapped ← check predeclared inScope body
  let .unknown why t := runUnit 68 candidate.env candidate.id candidate.stmt wrapped |
    throw (IO.userError "expected the same unsupported host call")
  require (why.message == "host function factory is called") "wrapper lost the opaque call"
  require (t.world.handed == #[⟨3, 0⟩]) "wrapper changed what the host received"
  require (readResult t == none) "unsupported call incorrectly initialized the result"

public def main : IO Unit := do
  normal
  abrupt
  hostCall

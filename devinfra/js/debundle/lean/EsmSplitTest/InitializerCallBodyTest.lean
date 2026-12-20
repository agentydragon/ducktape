module

import EsmSplit.CoreJS.Transformation.Initializer.InitializerClosure
import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.StateMatch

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
  match inRegion id (Machine.execStmt 64 env stmt) s with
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

/-- Check the actual private rows, destination and captured bindings before
comparing the two machine executions. -/
private def wrapper? (s : ProbeState) (q : Nat) (heap : Array Obj) (cells : Array Binding)
    (original wrapped : LinkedUnit) : Option Unit := do
  let _ ← LinkedBehavior.checkIsolated? s q [LinkedBehavior.PreparedUnit.ofUnit original]
  let .decl kind name body := original.stmt | none
  let .decl nextKind dest call := wrapped.stmt | none
  guard (original.id == wrapped.id && kind == nextKind && name == dest)
  guard (original.env.vars.lookup name == wrapped.env.vars.lookup dest)
  let start := { s.put q heap cells with region := original.id + 1 }
  let _ ← ClosureAt.check start original.env body wrapped.env call
  return ()

private def check (s : ProbeState) (body : Expr) : IO (ProbeState × Res World.probe Flow) := do
  let wrapped ← installWrapper s inScope body
  require (wrapper? s 2 wrapped.heap[2]! wrapped.cells[2]! (source body) candidate).isSome
    "rejected the linked wrapper"
  let original := source body
  let direct := inRegion original.id (Machine.execStmt 68 original.env original.stmt) s
  let result := inRegion candidate.id (Machine.execStmt 68 candidate.env candidate.stmt) wrapped
  let same := fun (a b : ProbeState) => (StateMatch.probe (a.put 2 wrapped.heap[2]! wrapped.cells[2]!) b).isSome
  let equal := match direct, result with
    | .ok .normal a, .ok .normal b => same a b
    | .throw v a, .throw u b => v == u && same a b
    | .unknown why a, .unknown other b => why == other && same a b
    | _, _ => false
  require equal "wrapper changed the outcome or state outside its private row"
  return (wrapped, result)

private def getData (s : ProbeState) (addr : Addr) (key : String) : Option Val := do
  let obj ← s.objAt addr
  match obj.props.lookup (.str key) with
  | some (.data value ..) => some value
  | _ => none

private def normal : IO Unit := do
  let initial ← installOwner [
    .expr (log "factory"),
    .ret (.obj [.init (.str "receiver") .this, .init (.str "argument") (.var "item")])]
  let (wrapped, .ok .normal t) ← check initial methodInit |
    throw (IO.userError "expected the wrapped initializer to complete")
  require (t.out == #["argument", "factory"]) "argument and method ran out of order"
  require (t.region == 0 && readResult t == some (.obj ⟨3, 1⟩)) "allocation or result changed regions"
  require (getData t ⟨3, 1⟩ "receiver" == some (.obj ⟨1, 0⟩)) "method received the wrong this"
  require (getData t ⟨3, 1⟩ "argument" == some (.obj ⟨3, 0⟩)) "argument lost its identity"

  let H := wrapped.heap[2]!
  let some wrapper := H[0]? | throw (IO.userError "missing wrapper")
  let some (.closure f closed fields) := wrapper.code | throw (IO.userError "expected a closure")
  let rejected (other : Obj) :=
    (wrapper? initial 2 (H.set! 0 other) wrapped.cells[2]! (source methodInit) candidate).isNone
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
  require (wrapper? rebound 2 wrong.heap[2]! wrong.cells[2]! (source methodInit) candidate).isNone
    "a same-valued capture from a different live binding was accepted"
  let changedBody ← installWrapper initial inScope (.call (.get (.var "owner") (.str "make"))
    [.seq (log "argument") (.obj [])])
  require (wrapper? initial 2 changedBody.heap[2]! changedBody.cells[2]!
    (source methodInit) candidate).isNone "a wrapper that lost the method receiver was accepted"
  require (wrapper? initial 2 #[] initial.cells[2]! (source methodInit) candidate).isNone
    "an uninitialized wrapper was accepted"
  let .ok _ exposed := toW (.obj ⟨2, 0⟩) wrapped | throw (IO.userError "expected a wrapper handle")
  require (wrapper? exposed 2 wrapped.heap[2]! wrapped.cells[2]!
    (source methodInit) candidate).isNone "a wrapper region visible to the host was accepted"

private def abrupt : IO Unit := do
  let initial ← installOwner [.expr (log "factory"), .throw (.var "item")]
  let (_, .throw value t) ← check initial methodInit |
    throw (IO.userError "expected the wrapped initializer to throw")
  require (t.out == #["argument", "factory"]) "argument and throwing factory ran out of order"
  require (value == .obj ⟨3, 0⟩ && t.region == 3) "throw lost its identity or region"
  require (readResult t == none) "throw incorrectly initialized the result"

private def hostCall : IO Unit := do
  let body := Expr.call (.host "factory") [.obj []]
  let (_, .unknown why t) ← check predeclared body |
    throw (IO.userError "expected the same unsupported host call")
  require (why.message == "host function factory is called") "wrapper lost the opaque call"
  require (t.world.handed == #[⟨3, 0⟩]) "wrapper changed what the host received"
  require (readResult t == none) "unsupported call incorrectly initialized the result"

public def main : IO Unit := do
  normal
  abrupt
  hostCall

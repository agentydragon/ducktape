module

public import EsmSplit.CoreJS.AsyncPrefix
public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

namespace CoreJS

variable {W : World}

/-- The synchronous entry actions hand their resulting effect to the body;
its completion returns to the caller without projecting the effect. -/
abbrev ordinaryCallBody {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (body : Env → List Stmt → m Flow) (f : Func) (closed : Env) (this : Val) (args : List Val) :
    m Val := do
  let env ← sync (enterFunction f closed this args)
  sync (Flow.functionResult (← body env f.body))

/-- The first `await` statement of `stmts` (`Prim.await`): the statements before it, its target, the name holding
the awaited value, and the statements after it. -/
def splitAwait : List Stmt → Option (List Stmt × AwaitTarget × Name × List Stmt)
  | [] => none
  | .expr (.prim (.await target) [.var x]) :: rest => some ([], target, x, rest)
  | stmt :: rest => (splitAwait rest).map fun (before, target, x, after) => (stmt :: before, target, x, after)

/-- `promise` is an intrinsic Promise whose `constructor` lookup reaches the intrinsic `Promise` (§ 27.2.4.7.1
PromiseResolve's `SameValue(xConstructor, C)` check). -/
def standardPromise (o proto : Obj) : Bool :=
  o.promise.isSome && o.proto == some promiseProto && (o.props.lookup (.str "constructor")).isNone &&
    match proto.props.lookup (.str "constructor") with
    | some (.data (.host name) ..) => name == Promise.identity
    | _ => false

/-- PromiseResolve(%Promise%, value) (ECMA-262 § 27.2.4.7.1) for an `await`. A primitive gets a new fulfilled
promise. An intrinsic promise whose `constructor` is %Promise%, read as a data property of
%Promise.prototype%, is itself. An ordinary object
resolves a fresh wrapper synchronously. Nonstandard Promise constructors can run
user code and throw into the paused activation, which is not yet modeled. -/
def awaitedPromise (call : Call W) (value : Val) : M W Addr := do
  match value with
  | .obj a =>
    let obj ← getNonProxyObj a
    if obj.promise.isSome then
      if standardPromise obj (← getNonProxyObj promiseProto) then pure a
      else unknown "await requires an intrinsic Promise constructor"
    else
      let wrapper ← AsyncPrefix.allocate promiseProto
      let _ ← AsyncPrefix.resolveObject call wrapper a
      pure wrapper
  | .host _ | .error .. => unknown "await of an opaque value requires thenable semantics"
  | _ => alloc { proto := some promiseProto, props := [], kind := .promise (.fulfilled value) }

/-- A handler that resumes `rest` in `env` once the awaited promise settles. -/
def awaitHandler (rest : List Stmt) (env : Env) (target : AwaitTarget) (promise : Addr) (rejected : Bool) : Obj :=
  { proto := some functionProto, props := [], code := some (.awaitResume rest env target promise rejected) }

/-- Await (§ 27.7.5.3) at the top level of an async function body: the awaited promise gets two handlers, which
resume `rest` in `env` once a job runs them. -/
def awaitValue (call : Call W) (promise : Addr) (env : Env) (target : AwaitTarget) (rest : List Stmt) (value : Val) : M W Unit := do
  let awaited ← awaitedPromise call value
  let onFulfilled ← alloc (awaitHandler rest env target promise false)
  let onRejected ← alloc (awaitHandler rest env target promise true)
  performPromiseThen awaited
    { capability := none, onFulfilled := some (.obj onFulfilled), onRejected := some (.obj onRejected) }

/-- Run an async function's body, whose promise is `promise`, up to its first `await` statement. `none`: it
suspended there. -/
def runAsyncBody (call : Call W) (body : Env → List Stmt → M W Flow) (promise : Addr) (env : Env) (stmts : List Stmt) :
    M W (Option Val) :=
  match splitAwait stmts with
  | none => do pure (some (← Flow.functionResult (← body env stmts)))
  | some (before, target, operand, rest) => do
    match ← body env before with
    | .normal =>
      awaitValue call promise env target rest (← readVar env operand)
      pure none
    | flow => pure (some (← Flow.functionResult flow))

/-- Enter and run a local closure. An async body runs to its first `await`; its completion settles the Promise
using the synchronous prefix rules. A deferred body never reaches here. -/
def runLocalCall (call : Call W) (body : Env → List Stmt → M W Flow) (f : Func) (closed : Env) (this : Val)
    (args : List Val) : M W Val :=
  if f.kind.isAsync then
    AsyncPrefix.invokeBody call promiseProto fun promise => do
      runAsyncBody call body promise (← enterFunction f closed this args) f.body
  else ordinaryCallBody (m := M W) (fun run => run) body f closed this args

end CoreJS

end

module

public import CoreJS.Runtime.Dispatch

@[expose] public section

/-! The synchronous completion boundary of an async call.

The caller supplies the realm's intrinsic Promise prototype and an ordinary
body computation (including parameter initialization). This module neither
starts jobs nor resumes an
await. Unknown and fuel exhaustion from the computation stay unknown and fuel.
-/

namespace CoreJS.AsyncPrefix

variable {W : World}

def pendingObject (prototype : Addr) : Obj :=
  { proto := some prototype, props := [], kind := .promise (.pending []) }

def allocate (prototype : Addr) : M W Addr :=
  alloc (pendingObject prototype)

/-- Internal settlement operates only on a fresh pending promise from this
boundary. It never changes the object's ordinary properties or prototype. -/
def settle (promise : Addr) (reject : Bool) (value : Val) : M W Val := do
  let obj ← getNonProxyObj promise
  match obj.promise with
  | some (.pending reactions) =>
    settlePending promise reactions reject value
    pure (.obj promise)
  | _ => unknown "model: expected a pending promise"

/-- An async completion or a fresh await wrapper owns its one initial
resolution. Perform the synchronous Get here, then reuse the same settlement
primitive and thenable job as a native resolving function. Only a JS throw
becomes a rejection; a model stop or exhausted getter propagates. -/
def resolveObject (call : Call W) (promise source : Addr) : M W Val := do
  let observed ← attempt (if promise == source then
      Error.raiseType "Chaining cycle detected for promise #<Promise>"
    else getFrom call source (.obj source) (.str "then"))
  match observed with
  | .error reason => settle promise true reason
  | .ok then_ =>
    let _ ← prim call (.settlePromise false) [.obj promise, .obj source, then_]
    pure (.obj promise)

/-- Rejection stores the thrown value without inspecting it. -/
def complete (call : Call W) (promise : Addr) : Except Val Val → M W Val
  | .ok value =>
    match value with
    | .obj a => resolveObject call promise a
    | .host _ | .error .. => unknown "async resolution of an opaque value requires thenable semantics"
    | _ => settle promise false value
  | .error reason => settle promise true reason

/-- How the body's outcome settles the promise: `none` suspended at an `await`, which keeps it pending. -/
def finish (call : Call W) (promise : Addr) : Res W (Option Val) → Res W Val
  | .ok none s => .ok (.obj promise) s
  | .ok (some value) s => complete call promise (.ok value) s
  | .throw reason s => complete call promise (.error reason) s
  | .unknown why s => .unknown why s
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- Start an async invocation (AsyncFunctionStart, § 27.7.5.1). `body` gets the new promise, and is passed at the
caller's smaller fuel, just as it is for a synchronous function call. It returns the function's result, or `none`
when it suspended at an `await`; the caller then gets the pending promise. -/
def invokeBody (call : Call W) (prototype : Addr) (body : Addr → M W (Option Val)) : M W Val := do
  let promise ← allocate prototype
  match ← attempt (body promise) with
  | .ok none => pure (.obj promise)
  | .ok (some value) => complete call promise (.ok value)
  | .error reason => complete call promise (.error reason)

/-- Allocates before running the supplied body at smaller fuel. A completed
body returns the promise reference; it does not return the settled value. -/
def invoke (call : Nat → Call W) (prototype : Addr) (body : Nat → Addr → M W (Option Val)) : Nat → M W Val
  | 0 => outOfFuel
  | n + 1 => invokeBody (call n) prototype (body n)

@[simp]
theorem invoke_zero (call : Nat → Call W) (prototype : Addr) (body : Nat → Addr → M W (Option Val)) (s : State W) :
    invoke call prototype body 0 s = .fuel :=
  rfl

private theorem bindResult {α β : Type} (m : M W α) (next : α → M W β) (s : State W) :
    (m >>= next) s =
      match m s with
      | .ok value t => next value t
      | .throw e t => .throw e t
      | .unknown why t => .unknown why t
      | .fuel => .fuel
      | .violated promise => .violated promise :=
  rfl

theorem invoke_after_allocate {call : Nat → Call W} {prototype promise : Addr} {body : Nat → Addr → M W (Option Val)} {n : Nat}
    {s allocated : State W} (fresh : allocate prototype s = .ok promise allocated) :
    invoke call prototype body (n + 1) s = finish (call n) promise (body n promise allocated) := by
  simp only [invoke, invokeBody, bindResult, fresh, attempt]
  cases body n promise allocated with
  | ok value t => cases value <;> rfl
  | _ => rfl

end CoreJS.AsyncPrefix

end

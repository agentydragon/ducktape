module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import EsmSplit.CoreJS.World

@[expose] public section

/-! Synchronous setup for native Promise construction, settlement and reactions.
A world can dispatch these requests when it supplies the native Promise and
its initial species. For the intrinsic constructor,
[PromiseResolve](https://tc39.es/ecma262/#sec-promise-resolve) reads a branded
Promise's constructor before allocation. The getter can reenter or throw.
An exact match returns the input without touching then. New fulfillment
accepts primitive values. `then` registers its reactions on the heap Promise
(`Prim.performPromiseThen`); settlement turns them into jobs on the realm's
queue, which no synchronous run executes. Thenable assimilation remains
outside this model. -/

namespace CoreJS.PromiseSetup

inductive Pending where
  | promiseType (executor : WVal)
  | promiseAllocate (executor : WVal)
  | promiseExecutor (promise : WVal)
  | promiseFinish (promise : WVal)
  | resolveBrand (value : WVal)
  | resolveConstructor (value : WVal)
  | promiseStatic (value : WVal) (reject : Bool)
  | promiseThenBrand (receiver fulfill reject : WVal)
  | promiseThenConstructor (receiver fulfill reject : WVal)
  | promiseReaction (receiver fulfill reject : WVal)
  | promiseCatch (receiver handler : WVal)
  | forward

structure State where
  resolvers : List (String × (WVal × Bool)) := []

abbrev Next := Request × Option Pending × State

def resolverPrefix : String := "promise resolver "

/-- The world reserves these host identities for resolving functions. -/
def isResolver (name : String) : Bool :=
  name.startsWith resolverPrefix

def propertyKey (name : String) : WVal := .prim (.str name)

/-- Promise native functions and allocated resolver identities. -/
def recognizes (name : String) : Bool :=
  isResolver name ||
    [Promise.identity, Promise.resolve, Promise.reject, Promise.prototypeThen, Promise.prototypeCatch].contains name

def start (name : String) (receiver : WVal) (args : List WVal) (construct : Bool) (s : State) : Option Next :=
  let arg := args.headD (.prim .undef)
  match name, receiver, construct with
  | Promise.identity, _, false => some (.throw (.error .type "Promise constructor cannot be invoked without new"), none, s)
  | Promise.identity, .host Promise.identity, true => some (.prim .valueTypeof [arg], some (.promiseType arg), s)
  | Promise.resolve, .host Promise.identity, false => some (.prim .isPromise [arg], some (.resolveBrand arg), s)
  | Promise.reject, .host Promise.identity, false => some (.prim .allocatePromise [], some (.promiseStatic arg true), s)
  | Promise.prototypeThen, _, false =>
    some (.prim .isPromise [receiver], some (.promiseThenBrand receiver arg (args[1]?.getD (.prim .undef))), s)
  | Promise.prototypeCatch, _, false =>
    some (.get receiver (propertyKey "then"), some (.promiseCatch receiver arg), s)
  | _, _, false => do
    let (promise, reject) ← s.resolvers.lookup name
    return (.prim (.settlePromise reject) [promise, arg], some .forward, s)
  | _, _, true => none

/-- Reserve the resolving functions of `promise` (CreateResolvingFunctions, § 27.2.1.3). -/
def State.resolving (s : State) (promise : WVal) : String × String × State :=
  let resolve := s!"{resolverPrefix}{s.resolvers.length}"
  let reject := s!"{resolverPrefix}{s.resolvers.length + 1}"
  (resolve, reject, {s with resolvers := (resolve, promise, false) :: (reject, promise, true) :: s.resolvers})

def resume (pending : Pending) (v : WVal) (s : State) : Next :=
  match pending with
  | .promiseType executor =>
    match v with
    | .prim (.str "function") => (.prim .allocatePromise [], some (.promiseAllocate executor), s)
    | .prim (.str _) => (.throw (.error .type "Promise executor is not a function"), none, s)
    | _ => (.unknown "missing Promise executor type", none, s)
  | .promiseAllocate executor =>
    let (resolve, reject, s) := s.resolving v
    (.call executor (.prim .undef) [.host resolve, .host reject], some (.promiseExecutor v), s)
  | .resolveBrand value =>
    match v with
    | .prim (.bool true) => (.get value (propertyKey "constructor"), some (.resolveConstructor value), s)
    | .prim (.bool false) => (.prim .allocatePromise [], some (.promiseStatic value false), s)
    | _ => (.unknown "missing Promise brand classification", none, s)
  | .resolveConstructor value =>
    match v with
    | .host Promise.identity => (.done value, none, s)
    | _ => (.prim .allocatePromise [], some (.promiseStatic value false), s)
  | .promiseThenBrand receiver fulfill reject =>
    match v with
    | .prim (.bool true) => (.get receiver (propertyKey "constructor"), some (.promiseThenConstructor receiver fulfill reject), s)
    | .prim (.bool false) => (.throw (.error .type "Promise.then requires a Promise receiver"), none, s)
    | _ => (.unknown "missing Promise brand classification", none, s)
  | .promiseThenConstructor receiver fulfill reject =>
    -- SpeciesConstructor is restricted to the standard Promise constructor
    -- with its initial species, or the undefined constructor fallback.
    match v with
    | .prim .undef | .host Promise.identity =>
      (.prim .allocatePromise [], some (.promiseReaction receiver fulfill reject), s)
    | _ => (.unknown "Promise.then requires the intrinsic species", none, s)
  | .promiseReaction receiver onFulfilled onRejected =>
    let (resolve, reject, s) := s.resolving v
    (.prim .performPromiseThen [receiver, onFulfilled, onRejected, v, .host resolve, .host reject],
      some (.promiseFinish v), s)
  | .promiseCatch receiver handler => (.call v receiver [.prim .undef, handler], some .forward, s)
  | .promiseStatic value reject => (.prim (.settlePromise reject) [v, value], some (.promiseFinish v), s)
  | .promiseExecutor promise | .promiseFinish promise => (.done promise, none, s)
  | .forward => (.done v, none, s)

def threw (pending : Pending) (v : WVal) (s : State) : Next :=
  match pending with
  | .promiseExecutor promise => (.prim (.settlePromise true) [promise, v], some (.promiseFinish promise), s)
  | _ => (.throw v, none, s)

end CoreJS.PromiseSetup

end

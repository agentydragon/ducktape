module

public import CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import CoreJS.State.World

@[expose] public section

/-! Synchronous setup for native Promise construction, settlement and reactions.
A world can dispatch these requests when it supplies the native Promise and
its initial species. For the intrinsic constructor,
[PromiseResolve](https://tc39.es/ecma262/#sec-promise-resolve) reads a branded
Promise's constructor before allocation. The getter can reenter or throw.
An exact match returns the input without touching then. Otherwise resolution
reads an object's then once, synchronously. A callable result schedules a
job on the same FIFO as reactions; the job creates its own resolving pair. -/

namespace CoreJS.PromiseSetup

inductive Pending where
  | promiseType (executor : WVal)
  | promiseAllocate (executor : WVal)
  | promiseExecutor (result : WVal) (reject : String)
  | thenValue (promise value : WVal) (result : WVal)
  | rejectSelf (promise : WVal)
  | promiseFinish (promise : WVal)
  | resolveBrand (value : WVal)
  | resolveConstructor (value : WVal)
  | promiseStatic (value : WVal) (reject : Bool)
  | promiseThenBrand (receiver fulfill reject : WVal)
  | promiseThenConstructor (receiver fulfill reject : WVal)
  | promiseReaction (receiver fulfill reject : WVal)
  | promiseCatch (receiver handler : WVal)
  | forward

inductive ResolverAction where
  | resolve
  | reject
  deriving DecidableEq, Repr

structure Resolver where
  promise : WVal
  action : ResolverAction

structure ResolverPair where
  resolve : String
  reject : String
  deriving DecidableEq, Repr

structure State where
  resolvers : List (String × Resolver) := []
  /-- Membership is the negation of the pair's shared [[AlreadyResolved]].
  Never recycle identities: already-used functions stay in resolvers. -/
  openPairs : List ResolverPair := []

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

/-- Reserve the resolving functions of `promise` (CreateResolvingFunctions, § 27.2.1.3). -/
def State.resolving (s : State) (promise : WVal) : ResolverPair × State :=
  let resolve := s!"{resolverPrefix}{s.resolvers.length}"
  let reject := s!"{resolverPrefix}{s.resolvers.length + 1}"
  let pair := { resolve, reject }
  (pair, {
    resolvers := (resolve, ⟨promise, .resolve⟩) :: (reject, ⟨promise, .reject⟩) :: s.resolvers,
    openPairs := pair :: s.openPairs })

/-- Resolution after the guard has been claimed. Read then before returning to
the caller. A getter throw rejects instead of escaping the resolving function. -/
def resolveValue (promise value result : WVal) (s : State) : Next :=
  match value with
  | .handle _ => (.get value (propertyKey "then"), some (.thenValue promise value result), s)
  | _ => (.prim (.settlePromise false) [promise, value], some (.promiseFinish result), s)

def invokeResolver (name : String) (value : WVal) (s : State)
    (errorRealm : Option ErrorRealmSnapshot) : Option Next := do
  let resolver ← s.resolvers.lookup name
  let matchesPair := fun pair => pair.resolve == name || pair.reject == name
  unless s.openPairs.any matchesPair do return (.done (.prim .undef), none, s)
  -- Claim *before* Get: even a reentrant getter sees an inert pair.
  let claimed := { s with openPairs := s.openPairs.filter (fun pair => !matchesPair pair) }
  if resolver.action == .reject then
    return (.prim (.settlePromise true) [resolver.promise, value], some .forward, claimed)
  let promise := resolver.promise
  if let .handle target := promise then
    if let .handle source := value then
      if target == source then
        -- As in Error.raiseType, keep the opaque error in a world without
        -- native prototypes. In a selected realm use the intrinsic allocator.
        let message := "Chaining cycle detected for promise #<Promise>"
        if errorRealm.isNone then
          return (.prim (.settlePromise true) [promise, .error .type message], some .forward, claimed)
        return (.newError (some .type) (some (.text message)),
          some (.rejectSelf promise), claimed)
  return resolveValue promise value (.prim .undef) claimed

def start (name : String) (receiver : WVal) (args : List WVal) (construct : Bool) (s : State)
    (errorRealm : Option ErrorRealmSnapshot) : Option Next :=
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
  | Promise.runThenable, promise@(.handle _), false =>
    match args with
    | [thenable@(.handle _), then_] =>
      let (pair, s) := s.resolving promise
      some (.call then_ thenable [.host pair.resolve, .host pair.reject],
        some (.promiseExecutor (.prim .undef) pair.reject), s)
    | _ => none
  | _, _, false => invokeResolver name arg s errorRealm
  | _, _, true => none

def resume (pending : Pending) (v : WVal) (s : State) : Next :=
  match pending with
  | .promiseType executor =>
    match v with
    | .prim (.str "function") => (.prim .allocatePromise [], some (.promiseAllocate executor), s)
    | .prim (.str _) => (.throw (.error .type "Promise executor is not a function"), none, s)
    | _ => (.unknown "missing Promise executor type", none, s)
  | .promiseAllocate executor =>
    let (pair, s) := s.resolving v
    (.call executor (.prim .undef) [.host pair.resolve, .host pair.reject],
      some (.promiseExecutor v pair.reject), s)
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
    let (pair, s) := s.resolving v
    (.prim .performPromiseThen [receiver, onFulfilled, onRejected, v, .host pair.resolve, .host pair.reject],
      some (.promiseFinish v), s)
  | .promiseCatch receiver handler => (.call v receiver [.prim .undef, handler], some .forward, s)
  | .promiseStatic value true => (.prim (.settlePromise true) [v, value], some (.promiseFinish v), s)
  | .promiseStatic value false => resolveValue v value v s
  | .thenValue promise value result =>
    (.prim (.settlePromise false) [promise, value, v], some (.promiseFinish result), s)
  | .rejectSelf promise => (.prim (.settlePromise true) [promise, v], some .forward, s)
  | .promiseExecutor result _ | .promiseFinish result => (.done result, none, s)
  | .forward => (.done v, none, s)

def threw (pending : Pending) (v : WVal) (s : State) : Next :=
  match pending with
  | .promiseExecutor result reject =>
    (.call (.host reject) (.prim .undef) [v], some (.promiseFinish result), s)
  | .thenValue promise _ result => (.prim (.settlePromise true) [promise, v], some (.promiseFinish result), s)
  | _ => (.throw v, none, s)

end CoreJS.PromiseSetup

end

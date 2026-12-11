module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.HostCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.SetForEach
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.ECMAScript.FinalizationRegistry
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Apply
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Bind
public import EsmSplit.CoreJS.Runtime.ECMAScript.NativeCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Assign
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
public import EsmSplit.CoreJS.Runtime.ECMAScript.PrimitiveCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Setup
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Test
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExpMatch
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import EsmSplit.CoreJS.Runtime.Host.Dispatch
public import Lean.Data.Json

public section

namespace CoreJS.ECMAScriptStartup

open NativePrimitiveCalls

structure RandomDraw where
  bits : UInt64
  radix36 : String

structure ArraySortObservation where
  property : String
  keys : List (List Nat)
  order : List Nat
  deriving Lean.FromJson

/-- Deterministic inputs for calls that depend on the deployment. Native
identity observations are installed independently through HostPremises. -/
structure Config where
  errorRealm : Option ErrorRealmSnapshot := none
  random : Array RandomDraw := #[]
  now : Array Nat := #[]
  arraySorts : Array ArraySortObservation := #[]
  numericTupleSort : Bool := false

inductive Frame where
  | typedArrayCopy
  | bind (pending : BoundFunctions.Pending)
  | finalizationRegistry (callback : WVal)
  | ownEnumeration (pending : OwnEnumeration.Pending)
  | array (pending : ArrayHostCalls.Pending)
  | setIteration (p : SetMethods.Pending)
  | regexMatch (pending : RegExpMatch.Pending)
  | regexTest (pending : RegExpTest.Pending)
  | apply (pending : ApplyArrayLike.Pending)
  | forward
  | proxyType (target handler : WVal)
  | objectAssign (pending : ObjectAssign.Pending)
  | objectNewTargetPrototype
  | promise (pending : PromiseSetup.Pending)

structure State where
  /-- Ordered calls observed during synchronous startup. -/
  calls : Array String := #[]
  memory : TypedArrays.Memory := { littleEndian := true }
  errorMessages : Array JSString := #[]
  randomConsumed : Nat := 0
  nowConsumed : Nat := 0
  arraySortsConsumed : Nat := 0
  imports : Array JSString := #[]
  boundFunctions : BoundFunctions.State := {}
  promises : PromiseSetup.State := {}
  finalizationRegistries : FinalizationRegistry.State := {}
  proxies : Array (WVal × WVal) := #[]

abbrev Next := HostDispatch.Next State Frame

def request (s : State) (next : Request) (frame : Frame := .forward) : Next :=
  HostDispatch.Next.withFrame s next frame

def typedArrayStep (s : State) (next : Request) (memory : TypedArrays.Memory) : Next :=
  request {s with memory} next (match next with | .numericArray _ => .typedArrayCopy | _ => .forward)

def bindStep (s : State) (next : BoundFunctions.Next) : Next :=
  let (request, pending, boundFunctions) := next
  HostDispatch.continueWith .bind {s with boundFunctions} (request, pending)

def promiseStep (s : State) (next : PromiseSetup.Next) : Next :=
  let (request, pending, promises) := next
  HostDispatch.continueWith .promise {s with promises} (request, pending)

/-- Object.is compares primitive payloads using SameValue and preserves identity
for objects handed to the host. Opaque host values require a separate identity witness. -/
def objectIs : WVal → WVal → Option Bool
  | .prim x, .prim y => (CoreJS.sameValue x.val y.val).toOption
  | .handle x, .handle y => some (x == y)
  | .handle _, .prim _ | .prim _, .handle _ => some false
  | _, _ => none

def deploymentCall (config : Config) (fn : String) (self : Primitive)
    (args : List Primitive) (s : State) : HostResult × State :=
  match fn, self, args with
  -- CoreJS has allocated the pending Promise. Only the request is synchronous.
  | "import()", .undef, [.str specifier] => (.ret .undef, {s with imports := s.imports.push specifier})
  | "%Math.random%", _, [] =>
    match config.random[s.randomConsumed]? with
    | some draw => (.ret (.num (Float.ofBits draw.bits)), {s with randomConsumed := s.randomConsumed + 1, calls := s.calls.push "Math.random"})
    | none => (.unknown "Math.random exhausted the deployment input", s)
  | "Number.prototype.toString", .num n, [.num radix] =>
    if radix == 36 then
      match config.random.find? (fun draw => draw.bits == n.toBits) with
      | some draw => (.ret (.str draw.radix36), s)
      | none => (.unknown "no radix-36 observation for these Number bits", s)
    else (.unknown "unsupported Number.toString radix", s)
  | _, _, _ =>
    ((primitiveCall fn self args).getD (.unknown s!"unimplemented host function {fn}"), s)

/-- The registry of actually modeled function identities, independent of lookup
premises. A recognized identity can still refuse an unsupported receiver,
argument shape, or operation. -/
def callable (name : String) : Bool :=
  ArrayHostCalls.recognizes name || name == "Array.prototype.sort" ||
    name == "%String.fromCharCode%" || name == Function.prototypeApplyHandle ||
    name == Function.prototypeBindHandle || name == Object.assignHandle || name == Object.isHandle ||
    name == RegExpTest.identity || PromiseSetup.isResolver name ||
    [Promise.identity, Promise.resolve, Promise.reject, Promise.prototypeThen, Promise.prototypeCatch].contains name ||
    (numericCall name []).isSome || name == "Set.prototype.forEach" ||
    (OwnEnumeration.kindFor name).isSome || (NativeCalls.request? name (.prim .undef) []).isSome ||
    HostPremises.mapIteratorFunctions.contains name

def errorConstructor (config : Config) (name : String) : Option HostValue := do
  guard config.errorRealm.isSome
  (NativeErrorKind.all.find? (·.name == name)).map fun k => .identity k.identity

def hostRef (config : Config) : HostRef → State → Option (HostValue × State)
  | .property owner key, s =>
    ((s.finalizationRegistries.ref owner key).orElse fun _ => TypedArrays.read s.memory owner key).map (·, s)
  | .binding name, s => (errorConstructor config name).map (·, s)
  | _, _ => none

def integerElement (backing : String) (index : Nat) (s : State) : Float :=
  TypedArrays.element s.memory backing index

def boundIdentities (s : State) : List String :=
  BoundFunctions.identities s.boundFunctions

def hostSet (owner key : String) (value : Primitive) (s : State) : Option (HostResult × State) :=
  (TypedArrays.write owner key value s.memory).map fun (result, memory) => (result, {s with memory})

def hostGetValue (owner key : String) (s : State) : Option (WVal × State) :=
  (if owner == Object.setPrototypeOfHandle && key == "name" then some (.prim (.str "setPrototypeOf"))
   else (BoundFunctions.read s.boundFunctions owner key).orElse fun _ => HostErrors.read s.errorMessages owner key
  ).map (·, s)

def hostObject (name : String) : Option HostObjectIdentity :=
  if callable name || BoundFunctions.isIdentity name || name == Array.prototypeAtHandle ||
      name == IntrinsicName.object || (CollectionKind.ofHostHandle? name).isSome ||
      FinalizationRegistry.isIdentity name || name == IntrinsicName.finalizationRegistry ||
      name.startsWith "callable proxy " || name.startsWith "object proxy " then
    some { identity := name }
  else HostErrors.identity? name

def hostTypeof (name : String) : Option String :=
  if callable name || BoundFunctions.isIdentity name || name.startsWith "callable proxy " ||
      name == "Error.captureStackTrace" || (errorRealmConstructor? name).isSome then some "function"
  else if FinalizationRegistry.isIdentity name || name.startsWith "object proxy " ||
      (HostErrors.identity? name).isSome then some "object"
  else none

open HostDispatch (continueWith)

def start (config : Config) (platformCallable : String → Bool) (msg : Told) (s : State) : Option Next := do
  let .host fn receiver args construct := msg | none
  if let some next := PromiseSetup.start fn receiver args construct s.promises then
    return promiseStep s next
  if let some (next, memory) := TypedArrays.talk msg s.memory then
    return typedArrayStep s next memory
  if let some (next, callback) := FinalizationRegistry.start msg then
    return request s next (.finalizationRegistry callback)
  if let some next := RegExpMatch.start msg then return continueWith .regexMatch s next
  if let some next := RegExpTest.start msg then return continueWith .regexTest s next
  match msg with
  | .host IntrinsicName.object target@(.handle _) _ true =>
    -- A different new target allocates from its prototype without coercing the first argument.
    return request s (.get target (.prim (.str "prototype"))) .objectNewTargetPrototype
  | .host Error.identity _ [.prim (.str message)] false =>
    let (next, messages) := HostErrors.call s.errorMessages message
    return ⟨next, {s with errorMessages := messages}, none⟩
  | .host Function.prototypeBindHandle target args false =>
    return bindStep s (BoundFunctions.start s.boundFunctions target args)
  | .host "%TypedArray%" _ _ _ =>
    return ⟨.throw (.error .type "TypedArray is not directly constructible"), s, none⟩
  | .host Object.isHandle _ args false =>
    match objectIs (args.getD 0 (.prim .undef)) (args.getD 1 (.prim .undef)) with
    | some b => return ⟨.done (.prim (.bool b)), s, none⟩
    | none => return ⟨.unknown "Object.is requires known JavaScript identities", s, none⟩
  | .host "Date.now" _ [] false =>
    match config.now[s.nowConsumed]? with
    | none => return ⟨.unknown "Date.now exhausted the deployment input", s, none⟩
    | some ms => return ⟨.done (.prim (.num (Float.ofNat ms))),
        {s with nowConsumed := s.nowConsumed + 1, calls := s.calls.push "Date.now"}, none⟩
  | .host "encodeURIComponent" _ [.prim (.str input)] false => return ⟨encodeComponent input, s, none⟩
  | .host "String.prototype.toLocaleUpperCase" (.prim (.str text)) [] false =>
    match asciiLocaleUpperCase text with
    | some upper => return ⟨.done (.prim (.str upper)), s, none⟩
    | none => return ⟨.unknown "toLocaleUpperCase requires locale-independent ASCII", s, none⟩
  | .host "String.prototype.toLocaleUpperCase" _ _ _ =>
    return ⟨.unknown "unsupported toLocaleUpperCase receiver or arguments", s, none⟩
  | .host "Proxy" _ [target@(.handle _), handler@(.handle _)] true =>
    return request s (.prim .valueTypeof [target]) (.proxyType target handler)
  | .host Object.assignHandle _ args false =>
    match ObjectAssign.start args with
    | some next => return continueWith .objectAssign s next
    | none => return ⟨.unknown "unimplemented host function %Object.assign%", s, none⟩
  | .host "Set.prototype.forEach" receiver args false => return continueWith .setIteration s (SetMethods.start receiver args)
  | .host "Array.prototype.sort" receiver (compareFn :: _) false =>
    match config.arraySorts[s.arraySortsConsumed]? with
    | some sample =>
      return request {s with arraySortsConsumed := s.arraySortsConsumed + 1}
        (.prim (.replayArraySort sample.property sample.keys sample.order) [receiver, compareFn])
    | none =>
      return request s (.prim (if config.numericTupleSort then .sortNumericTuples else .sortDistinctStringRecords)
        [receiver, compareFn])
  | .host Function.prototypeApplyHandle target args false =>
    let hostCallable := fun name => callable name || platformCallable name ||
      (BoundFunctions.identities s.boundFunctions).contains name
    return continueWith .apply s (ApplyArrayLike.start hostCallable target
      (args.headD (.prim .undef)) (args[1]?.getD (.prim .undef)))
  | .host Collection.mapPrototypeValuesHandle receiver _ false => return request s (.prim .mapValues [receiver])
  | .host Collection.mapIteratorPrototypeNextHandle receiver _ false => return request s (.prim .mapIteratorNext [receiver])
  | .host Iterator.prototypeIteratorHandle receiver _ false => return ⟨.done receiver, s, none⟩
  | .host fn self args false =>
    if let some next := BoundFunctions.call? s.boundFunctions fn args then return request s next
    if BoundFunctions.isIdentity fn then return ⟨.unknown "unknown bound function identity", s, none⟩
    if let some kind := OwnEnumeration.kindFor fn then
      match OwnEnumeration.start kind args with
      | some next => return continueWith .ownEnumeration s next
      | none => return ⟨.unknown s!"{fn} needs a modeled object", s, none⟩
    if let some next := ArrayHostCalls.start fn self args then return continueWith .array s next
    return request s (← NativeCalls.request? fn self args)
  | _ => none

def resume (frame : Frame) (reply : Told) (s : State) : Next :=
  let forwarded := match reply with
    | .value v => .done v
    | .threw v => .throw v
    | _ => .unknown "unexpected host response"
  match frame, reply with
  | .typedArrayCopy, .numbers _ =>
    match TypedArrays.talk reply s.memory with
    | some (next, memory) => typedArrayStep s next memory
    | none => ⟨.unknown "unexpected typed-array snapshot", s, none⟩
  | .typedArrayCopy, .threw _ => ⟨forwarded, {s with memory := {s.memory with pendingCopy := none}}, none⟩
  | .bind p, _ => bindStep s (BoundFunctions.resume s.boundFunctions p reply)
  | .ownEnumeration p, _ => continueWith .ownEnumeration s (OwnEnumeration.resume p reply)
  | .objectAssign p, _ => continueWith .objectAssign s (ObjectAssign.resume p reply)
  | .apply p, _ => continueWith .apply s (ApplyArrayLike.resume p reply)
  | .array p, _ => continueWith .array s (ArrayHostCalls.resume p reply forwarded)
  | .setIteration p, .value _ | .setIteration p, .setEntry _ =>
    continueWith .setIteration s (SetMethods.resume p reply)
  | .promise p, .value v => promiseStep s (PromiseSetup.resume p v s.promises)
  | .promise p, .threw v => promiseStep s (PromiseSetup.threw p v s.promises)
  | .finalizationRegistry callback, .value v =>
    let (next, finalizationRegistries) := FinalizationRegistry.resume callback v s.finalizationRegistries
    ⟨next, {s with finalizationRegistries}, none⟩
  | .regexMatch p, .value v => continueWith .regexMatch s (RegExpMatch.resume p v)
  | .regexTest p, .value v => continueWith .regexTest s (RegExpTest.resume p v)
  | .objectNewTargetPrototype, .value v =>
    match v with
    | .handle _ => request s (.newObject (some v))
    | .prim _ | .wellKnownSymbol _ => request s (.newObject none)
    | .host _ | .error .. => ⟨.unknown "Object constructor has an unmodeled new-target prototype", s, none⟩
  | .proxyType target handler, .value (.prim (.str ty)) =>
    let tag := if ty == "function" then "callable proxy" else "object proxy"
    ⟨.done (.host s!"{tag} {s.proxies.size}"), {s with proxies := s.proxies.push (target, handler)}, none⟩
  | .forward, _ | _, .threw _ => ⟨forwarded, s, none⟩
  | _, _ => ⟨.unknown "unexpected host response", s, none⟩

structure RealmState extends State where
  pending : List Frame := []

/-- The bare ECMAScript host model; Web adds its own start/resume handlers to
the same driver. Neither model supplies the ambient binding premises. -/
@[expose] def world (config : Config := {}) : World where
  σ := RealmState
  init := {}
  errorRealm := config.errorRealm
  hostRef := fun ref s => (hostRef config ref s.toState).map fun (v, js) => (v, {s with toState := js})
  hostSet := fun owner key value s => (hostSet owner key value s.toState).map fun (v, js) => (v, {s with toState := js})
  hostGetValue := fun owner key s => (hostGetValue owner key s.toState).map fun (v, js) => (v, {s with toState := js})
  hostObject := hostObject
  hostTypeof := hostTypeof
  integerElement := fun backing index s => integerElement backing index s.toState
  globalTypeof := fun n s => some (.unknown s!"typeof {n}", s)
  step := fun fn self args s =>
    let (result, js) := deploymentCall config fn self args s.toState
    (result, {s with toState := js})
  talk := HostDispatch.talk
    (fun msg s => (start config (fun _ => false) msg s.toState).map fun next => next.map (fun js => {s with toState := js}) id)
    (fun frame msg s => (resume frame msg s.toState).map (fun js => {s with toState := js}) id)
    (·.pending) (fun s pending => {s with pending})

end CoreJS.ECMAScriptStartup

end

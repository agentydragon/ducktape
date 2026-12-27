module

public import CoreJS.Runtime.ECMAScript.Array.HostCalls
public import CoreJS.Runtime.ECMAScript.BigInt
public import CoreJS.Runtime.ECMAScript.Collections.SetForEach
public import CoreJS.Runtime.ECMAScript.Error.Calls
public import CoreJS.Runtime.ECMAScript.FinalizationRegistry
public import CoreJS.Runtime.ECMAScript.Function.Apply
public import CoreJS.Runtime.ECMAScript.Function.Bind
public import CoreJS.Runtime.ECMAScript.Function.Dynamic
public import CoreJS.Runtime.ECMAScript.NativeCalls
public import CoreJS.Runtime.ECMAScript.Object.Assign
public import CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import CoreJS.Runtime.ECMAScript.Premises
public import CoreJS.Runtime.ECMAScript.PrimitiveCalls
public import CoreJS.Runtime.ECMAScript.Promise.Setup
public import CoreJS.Runtime.ECMAScript.RegExp.Prototype
public import CoreJS.Runtime.ECMAScript.RegExp.Test
public import CoreJS.Runtime.ECMAScript.RegExpMatch
public import CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import CoreJS.Runtime.HostCall.Dispatch
public import Lean.Data.Json
public import Std.Data.HashMap.Lemmas

public section

namespace CoreJS.ECMAScriptStartup

open NativePrimitiveCalls

structure Config where
  errorRealm : Option ErrorRealmSnapshot := none

inductive SortPlan where
  | distinctStringRecords
  | numericTuples
  | permutation (observation : ArraySortObservation)
  | replayExhausted

/-- The embedding supplies implementation-defined choices and external inputs.
Its state is independent of the ECMAScript heap and native continuations. -/
structure Services (Input : Type) where
  initial : Input
  entropy : Input → Option (Float × Input) := fun _ => none
  clock : Input → Option (Float × Input) := fun _ => none
  formatNumber : Float → Nat → Option JSString := fun _ _ => none
  sortPlan : Input → SortPlan × Input := fun input => (.distinctStringRecords, input)

def Services.empty : Services Unit := {initial := ()}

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
  | raiseError
  | proxyType (target handler : WVal)
  | objectAssign (pending : ObjectAssign.Pending)
  | objectNewTargetPrototype
  | promise (pending : PromiseSetup.Pending)

structure State where
  /-- Ordered calls observed during synchronous startup. -/
  calls : Array String := #[]
  /-- Replacements by intrinsic identity and property key, local to this realm. -/
  memberWrites : Std.HashMap (HostIdentity × String) WVal := {}
  memory : TypedArrays.Memory := { littleEndian := true }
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

def step (services : Services Input) (fn : HostIdentity) (self : Primitive)
    (args : List Primitive) (s : State) (input : Input) : HostResult × (State × Input) :=
  match fn, self, args with
  -- CoreJS has allocated the pending Promise. Only the request is synchronous.
  | .embedder "import()", .undef, [.str specifier] => (.ret .undef, {s with imports := s.imports.push specifier}, input)
  | IntrinsicName.mathRandom, _, [] =>
    match services.entropy input with
    | some (n, next) =>
      if 0 ≤ n && n < 1 then (.ret (.num n), {s with calls := s.calls.push "Math.random"}, next)
      else (.unknown "Math.random entropy must be in [0, 1)", s, input)
    | none => (.unknown "Math.random exhausted the deployment input", s, input)
  | IntrinsicName.numberPrototypeToString, .num n, [.num radix] =>
    let r := radix.toUInt64.toNat
    if radix == Float.ofNat r && 2 ≤ r && r ≤ 36 then
      match services.formatNumber n r with
      | some spelling => (.ret (.str spelling), s, input)
      | none => (.unknown "no Number.toString observation for these Number bits and radix", s, input)
    else (.unknown "unsupported Number.toString radix", s, input)
  | _, _, _ =>
    ((primitiveCall fn self args).getD (.unknown s!"unimplemented host function {fn}"), s, input)

inductive Call where
  | object | bind | typedArrayBase | objectIs | encodeURIComponent | localeUpperCase
  | proxy | assign | setForEach | apply | mapValues | mapNext | arrayValues | arrayNext | iterator | dateNow | arraySort

/-- Resolve the calls owned by this dispatcher before inspecting the receiver
or arguments. Other families supply their own identity lookup. -/
def call? : HostIdentity → Option Call
  | IntrinsicName.object => some .object
  | Function.prototypeBindHandle => some .bind
  | (.intrinsic .«%TypedArray%») => some .typedArrayBase
  | Object.isHandle => some .objectIs
  | IntrinsicName.encodeURIComponent => some .encodeURIComponent
  | IntrinsicName.stringPrototypeLocaleUpperCase => some .localeUpperCase
  | (.intrinsic .«%Proxy%») => some .proxy
  | Object.assignHandle => some .assign
  | IntrinsicName.setPrototypeForEach => some .setForEach
  | Function.prototypeApplyHandle => some .apply
  | (.intrinsic .«%Array.prototype.values%») => some .arrayValues
  | (.intrinsic .«%ArrayIteratorPrototype.next%») => some .arrayNext
  | Collection.mapPrototypeValuesHandle => some .mapValues
  | Collection.mapIteratorPrototypeNextHandle => some .mapNext
  | Iterator.prototypeIteratorHandle => some .iterator
  | IntrinsicName.dateNow => some .dateNow
  | IntrinsicName.arrayPrototypeSort => some .arraySort
  | _ => none

def callable (name : HostIdentity) : Bool :=
  (call? name).isSome || name == Error.identity || name == Object.hasOwnHandle ||
    name == IntrinsicName.symbol ||
    name == Symbol.toStringHandle || name == Symbol.valueOfHandle ||
    name == Array.isArrayHandle || ArrayHostCalls.recognizes name ||
    name == IntrinsicName.stringFromCharCode || name == IntrinsicName.mathRandom ||
    name == IntrinsicName.numberPrototypeToString ||
    name == RegExpTest.identity || name == RegExpMatch.execIdentity || name == regexpSplitHandle ||
    PromiseSetup.recognizes name ||
    (numericOperation? name).isSome || (OwnEnumeration.kindFor name).isSome ||
    (NativeCalls.operation? name).isSome

def errorConstructor (config : Config) (name : String) : Option HostValue := do
  guard config.errorRealm.isSome
  (NativeErrorKind.all.find? (·.name == name)).map fun k => .identity k.identity

def hostRef (config : Config) : HostRef → State → Option (HostValue × State)
  | .property owner key, s =>
    -- World.observeRef gives direct answers priority. Defer replaced slots to
    -- hostGetValue so the old native identity cannot mask a handed object.
    if s.memberWrites[(owner, key)]?.isSome then none
    else if HostRef.property owner key == HostPremises.arrayValuesCall.1 then some (HostPremises.arrayValuesCall.2, s)
    else
    let value := (referenceMathMember? owner key).orElse fun _ =>
      (s.finalizationRegistries.ref owner key).orElse fun _ => TypedArrays.read s.memory owner key
    value.map (·, s)
  -- A reference-world binding, independent of the typeof-only host promise.
  | .binding "BigInt", s => some (.identity (.intrinsic .«%BigInt%»), s)
  | .binding name, s => (errorConstructor config name).map (·, s)
  | _, _ => none

@[expose] def integerElement (view : IntegerView) (index : Nat) (s : State) : Option Float :=
  TypedArrays.element s.memory view index

def boundIdentities (s : State) : List HostIdentity :=
  BoundFunctions.identities s.boundFunctions

/-- [OrdinarySetWithOwnDescriptor](https://tc39.es/ecma262/#sec-ordinarysetwithowndescriptor)
and [OrdinaryGet](https://tc39.es/ecma262/#sec-ordinaryget) for the reference
realm's own writable Math methods selected by `referenceMathMember?` (default
[attributes](https://tc39.es/ecma262/#sec-ecmascript-standard-built-in-objects)).
The receiver is the owner. Only the value changes; descriptor redefinition
and deletion are unsupported. Key conversion and RHS evaluation have already
run in the evaluator. No prototype walk, getter, setter or value conversion
can intervene here. Store the value itself, leaving earlier references intact. -/
def hostSet (owner : HostIdentity) (key : String) (value : HostWrite) (s : State) : Option (HostResult × State) := do
  if (referenceMathMember? owner key).isSome then
    return (.ret .undef, {s with memberWrites := s.memberWrites.insert (owner, key) value.value})
  let .prim value := value | none
  (TypedArrays.write owner key value s.memory).map fun (result, memory) => (result, {s with memory})

def hostGetValue (owner : HostIdentity) (key : String) (s : State) : Option (WVal × State) :=
  (s.memberWrites[(owner, key)]?.orElse fun _ =>
   if owner == Object.setPrototypeOfHandle && key == "name" then some (.prim (.str "setPrototypeOf"))
   else BoundFunctions.read s.boundFunctions owner key
  ).map (·, s)

/-- Use the fixed realm catalog only for diagnostic names. Both property
owners and observed values can be receivers. This supplies no observation. -/
def receiverName? (id : HostIdentity) : Option String :=
  HostPremises.ecmascript.refs.findSome? fun (ref, value) => do
    if let .property owner _ := ref then
      if owner == id then return toString owner
    let .identity name := value | none
    guard (name == id)
    return toString name

/-- Every intrinsic with a known type is an ordinary object or function, never [[IsHTMLDDA]]. -/
def hostObject (name : HostIdentity) : Option HostObjectIdentity :=
  if callable name || (intrinsicType? name).isSome || BoundFunctions.isIdentity name || name == (.intrinsic .«%BigInt%») || name == .embedder "Error.captureStackTrace" ||
      name == Array.prototypeAtHandle ||
      name == IntrinsicName.object || name == Symbol.prototypeHandle || (CollectionKind.ofHostHandle? name).isSome ||
      FinalizationRegistry.isIdentity name || name == IntrinsicName.finalizationRegistry ||
      (name matches .proxy true _) || (name matches .proxy false _) then
    some { identity := name }
  else none

def hostTypeof (name : HostIdentity) : Option String :=
  if callable name || BoundFunctions.isIdentity name || (name matches .proxy true _) ||
      name == (.intrinsic .«%BigInt%») || name == .embedder "Error.captureStackTrace" || (errorRealmConstructor? name).isSome then some "function"
  else if name == Symbol.prototypeHandle || FinalizationRegistry.isIdentity name || (name matches .proxy false _) then some "object"
  else none

open HostDispatch (continueWith)

/-- BigInt() on primitive arguments. Object conversion would need a
ToPrimitive call and can run user code. -/
private def bigIntCall (config : Config) (arg : WVal) : Request :=
  match arg with
  | .prim (.bigint i) => .done (.prim (.bigint i))
  | .prim (.bool b) => .done (.prim (.bigint (if b then 1 else 0)))
  | .prim (.num n) =>
    match BigInt.ofNumber? n with
    | some i => .done (.prim (.bigint i))
    | none => .throw (.error .range "BigInt requires an integral Number")
  | .prim (.str text) =>
    match BigInt.ofString? text with
    | some i => .done (.prim (.bigint i))
    | none => .throw (.error .syntax "invalid BigInt string")
  | .prim .undef | .prim .null =>
    -- Only the Node reference realm supplies these engine-specific messages.
    match config.errorRealm with
    | some .node =>
      let text := match arg with
        | .prim .null => "Cannot convert null to a BigInt"
        | _ => "Cannot convert undefined to a BigInt"
      .newError (some .type) (some text)
    | _ => .throw (.error .type "cannot convert to BigInt")
  | .wellKnownSymbol _ => .throw (.error .type "cannot convert to BigInt")
  | _ => .unknown "BigInt requires primitive conversion"

def startNative (config : Config) (platformCallable : HostIdentity → Bool) (msg : Told) (s : State) : Option Next := do
  let .host fn receiver args construct := msg | none
  if fn == Error.identity then return request s (Error.start none receiver args construct)
  if let some kind := NativeErrorKind.all.find? (·.identity == fn) then
    return request s (Error.start (some kind) receiver args construct)
  if fn == (.intrinsic .«%BigInt%») then
    if construct then return ⟨.throw (.error .type "BigInt is not a constructor"), s, none⟩
    return request s (bigIntCall config (args.headD (.prim .undef))) .raiseError
  if let some next := PromiseSetup.start fn receiver args construct s.promises config.errorRealm then
    return promiseStep s next
  if let some (next, memory) := TypedArrays.talk msg s.memory then
    return typedArrayStep s next memory
  if let some (next, callback) := FinalizationRegistry.start msg then
    return request s next (.finalizationRegistry callback)
  if let some next := RegExpMatch.start msg then return continueWith .regexMatch s next
  if let some next := RegExpTest.start msg then return continueWith .regexTest s next
  match call? fn, receiver, args, construct with
  | some .object, target@(.handle _), _, true =>
    -- A different new target allocates from its prototype without coercing the first argument.
    return request s (.get target (.prim (.str "prototype"))) .objectNewTargetPrototype
  | some .bind, target, args, false =>
    return bindStep s (BoundFunctions.start s.boundFunctions target args)
  | some .typedArrayBase, _, _, _ =>
    return ⟨.throw (.error .type "TypedArray is not directly constructible"), s, none⟩
  | some .objectIs, _, args, false =>
    match objectIs (args.getD 0 (.prim .undef)) (args.getD 1 (.prim .undef)) with
    | some b => return ⟨.done (.prim (.bool b)), s, none⟩
    | none => return ⟨.unknown "Object.is requires known JavaScript identities", s, none⟩
  | some .encodeURIComponent, _, [.prim (.str input)], false => return ⟨encodeComponent input, s, none⟩
  | some .localeUpperCase, (.prim (.str text)), [], false =>
    match asciiLocaleUpperCase text with
    | some upper => return ⟨.done (.prim (.str upper)), s, none⟩
    | none => return ⟨.unknown "toLocaleUpperCase requires locale-independent ASCII", s, none⟩
  | some .localeUpperCase, _, _, _ =>
    return ⟨.unknown "unsupported toLocaleUpperCase receiver or arguments", s, none⟩
  | some .proxy, _, [target@(.handle _), handler@(.handle _)], true =>
    return request s (.prim .valueTypeof [target]) (.proxyType target handler)
  | some .assign, _, args, false =>
    match ObjectAssign.start args with
    | some next => return continueWith .objectAssign s next
    | none => return ⟨.unknown "unimplemented host function %Object.assign%", s, none⟩
  | some .setForEach, receiver, args, false => return continueWith .setIteration s (SetMethods.start receiver args)
  | some .apply, target, args, false =>
    let hostCallable := fun name => callable name || platformCallable name ||
      (BoundFunctions.identities s.boundFunctions).contains name
    return continueWith .apply s (ApplyArrayLike.start hostCallable target
      (args.headD (.prim .undef)) (args[1]?.getD (.prim .undef)))
  | some .arrayValues, receiver, _, false => return request s (.prim .arrayValues [receiver])
  | some .arrayNext, receiver, _, false => return request s (.prim .arrayIteratorNext [receiver])
  | some .mapValues, receiver, _, false => return request s (.prim .mapValues [receiver])
  | some .mapNext, receiver, _, false => return request s (.prim .mapIteratorNext [receiver])
  | some .iterator, receiver, _, false => return ⟨.done receiver, s, none⟩
  | _, self, args, false =>
    if let some next := BoundFunctions.call? s.boundFunctions fn args then return request s next
    if BoundFunctions.isIdentity fn then return ⟨.unknown "unknown bound function identity", s, none⟩
    if let some kind := OwnEnumeration.kindFor fn then
      match OwnEnumeration.start kind args with
      | some next => return continueWith .ownEnumeration s next
      | none => return ⟨.unknown s!"{fn} needs a modeled object", s, none⟩
    if let some next := ArrayHostCalls.start fn self args then return continueWith .array s next
    return request s (← NativeCalls.request? fn self args)
  | _, _, _, _ => none

/-- A direct constructor asks the evaluator for a fresh ordinary object.
The forwarding frame returns its handle without raising it. -/
theorem typeError_message (config : Config) (platform : HostIdentity → Bool) (s : State) (text : JSString) :
    startNative config platform (.host NativeErrorKind.type.identity (.host NativeErrorKind.type.identity)
        [.prim (.str text)] true) s = some ⟨.newError (some .type) (some text), s, some .forward⟩ := by
  rfl

/-- Exact conversion through native dispatch, without a frame or host effects. -/
theorem bigint_from_string (config : Config) (platform : HostIdentity → Bool) (s : State) (receiver : WVal)
    (text : JSString) (rest : List WVal) (n : Int) (parsed : BigInt.ofString? text = some n) :
    startNative config platform (.host (.intrinsic .«%BigInt%») receiver (.prim (.str text) :: rest) false) s =
      some ⟨.done (.prim (.bigint n)), s, none⟩ := by
  change some (request s (bigIntCall config (.prim (.str text))) .raiseError) = _
  rw [show bigIntCall config (.prim (.str text)) = .done (.prim (.bigint n)) by simp [bigIntCall, parsed]]
  rfl

theorem bigint_not_constructor (config : Config) (platform : HostIdentity → Bool) (s : State) (target : WVal) (args : List WVal) :
    startNative config platform (.host (.intrinsic .«%BigInt%») target args true) s =
      some ⟨.throw (.error .type "BigInt is not a constructor"), s, none⟩ := by
  rfl

theorem bigint_object_refused (config : Config) (platform : HostIdentity → Bool) (s : State) (receiver : WVal)
    (key : Nat) (rest : List WVal) :
    startNative config platform (.host (.intrinsic .«%BigInt%») receiver (.handle key :: rest) false) s =
      some ⟨.unknown "BigInt requires primitive conversion", s, none⟩ := by
  rfl

/-- An alternate new target can supply a different prototype or throw during
lookup. Refusal leaves the native state intact and installs no continuation. -/
theorem error_alternate_target (config : Config) (platform : HostIdentity → Bool) (s : State) (args : List WVal)
    (target : WVal) (other : target ≠ .host Error.identity) :
    startNative config platform (.host Error.identity target args true) s =
      some ⟨.unknown "Error construction requires the intrinsic Error new target", s, none⟩ := by
  change some (request s (Error.start none target args true)) = _
  cases target <;> simp_all [Error.start] <;> rfl

/-- A plain call uses the intrinsic prototype even with an arbitrary receiver. -/
theorem error_call_receiver (config : Config) (platform : HostIdentity → Bool) (s : State) (args : List WVal) (receiver : WVal) :
    startNative config platform (.host Error.identity receiver args false) s =
      startNative config platform (.host Error.identity (.host Error.identity) args true) s := by
  rfl

def start (config : Config) (services : Services Input) (platformCallable : HostIdentity → Bool) (msg : Told)
    (s : State) (input : Input) : Option (HostDispatch.Next (State × Input) Frame) :=
  let startOther := fun (_ : Unit) => (startNative config platformCallable msg s).map (·.map (·, input) id)
  match msg with
  | .host name receiver args construct =>
    match call? name, receiver, args, construct with
    | some .dateNow, _, [], false =>
      some <| match services.clock input with
      | none => ⟨.unknown "Date.now exhausted the deployment input", (s, input), none⟩
      | some (ms, next) => ⟨.done (.prim (.num ms)), ({s with calls := s.calls.push "Date.now"}, next), none⟩
    | some .arraySort, receiver, (compareFn :: _), false =>
      let (plan, next) := services.sortPlan input
      match plan with
      | .permutation observation =>
        some ⟨.arraySortReplay observation receiver compareFn, (s, next), some .forward⟩
      | .replayExhausted =>
        some ⟨.unknown "Array.sort replay observations are exhausted", (s, next), none⟩
      | .distinctStringRecords | .numericTuples =>
        let prim := if plan matches .numericTuples then Prim.sortNumericTuples else Prim.sortDistinctStringRecords
        some ((request s (.prim prim [receiver, compareFn])).map (·, next) id)
    | _, _, _, _ => startOther ()
  | _ => startOther ()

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
    ⟨.done (.host (.proxy (ty == "function") s.proxies.size)), {s with proxies := s.proxies.push (target, handler)}, none⟩
  | .raiseError, .value (.handle k) => ⟨.throw (.handle k), s, none⟩
  | .forward, _ | _, .threw _ => ⟨forwarded, s, none⟩
  | _, _ => ⟨.unknown "unexpected host response", s, none⟩

/-- Failed conversion requests the realm's TypeError. The continuation
raises exactly the handle supplied by the allocator, without a second copy. -/
theorem bigint_null_throws (platform : HostIdentity → Bool) (s : State) (receiver : WVal)
    (rest : List WVal) (k : Nat) :
    startNative { errorRealm := some .node } platform (.host (.intrinsic .«%BigInt%») receiver (.prim .null :: rest) false) s =
      some ⟨.newError (some .type) (some "Cannot convert null to a BigInt"), s, some .raiseError⟩ ∧
    resume .raiseError (.value (.handle k)) s = ⟨.throw (.handle k), s, none⟩ := by
  exact ⟨rfl, rfl⟩

structure RealmState extends State where
  pending : List Frame := []
  functions : Array DynamicFunction.Body := #[]

def bareStart (config : Config) (allowCompilation : Bool) (msg : Told) (s : RealmState) :
    Option (HostDispatch.Next RealmState Frame) := do
  if allowCompilation then
    if let some (answer, functions) := DynamicFunction.start (.embedder "globalThis") msg s.functions then
      return ⟨answer, {s with functions}, none⟩
  -- The generic native dispatcher must never retry an unpermitted or
  -- unrecognized Function constructor request.
  guard (!(msg matches .host IntrinsicName.function ..))
  let next ← start config Services.empty (fun _ => false) msg s.toState ()
  return next.map (fun (js, _) => {s with toState := js}) id

/-- Aliasing or rebinding the callee cannot enable string compilation.
Once dispatch resolves to %Function%, neither a call nor construction gets
an answer from the bare world without permission, even during reentry. -/
theorem function_disabled (config : Config) (receiver : WVal) (args : List WVal) (construct : Bool) (s : RealmState) :
    bareStart config false (.host IntrinsicName.function receiver args construct) s = none := by
  cases construct <;> rfl

/-- The bare ECMAScript host model; Web adds its own start/resume handlers to
the same driver. Neither model supplies the ambient binding premises. -/
@[expose] def world (config : Config := {}) (allowCompilation := false) : World where
  σ := RealmState
  init := {}
  errorRealm := config.errorRealm
  hostRef := fun ref s => (hostRef config ref s.toState).map fun (v, js) => (v, {s with toState := js})
  hostSet := fun owner key value s => (hostSet owner key value s.toState).map fun (v, js) => (v, {s with toState := js})
  hostGetValue := fun owner key s => (hostGetValue owner key s.toState).map fun (v, js) => (v, {s with toState := js})
  hostObject := fun name =>
    if allowCompilation && DynamicFunction.isIdentity name then some { identity := name }
    else hostObject name
  hostTypeof := fun name =>
    if allowCompilation && DynamicFunction.isIdentity name then some "function" else hostTypeof name
  integerElement := fun backing index s => integerElement backing index s.toState
  step := fun fn self args s =>
    let (result, js, _) := step Services.empty fn self args s.toState ()
    (result, {s with toState := js})
  talk := HostDispatch.talk receiverName?
    (bareStart config allowCompilation)
    (fun frame msg s => (resume frame msg s.toState).map (fun js => {s with toState := js}) id)
    (·.pending) (fun s pending => {s with pending})

/-- The actual reference world observes the latest write even if a direct
native answer was available before it, without advancing the state again. -/
theorem observe_member_write (config : Config) (compile : Bool) (s : RealmState)
    (owner : HostIdentity) (key : String) (value : HostWrite) (supported : (referenceMathMember? owner key).isSome) :
    ∃ next, (world config compile).hostSet owner key value s = some (.ret .undef, next) ∧
      (world config compile).observeRef (.property owner key) next = some (.inr value.value, next) := by
  simp [World.observeRef, world, hostSet, supported, hostRef, hostGetValue]

end CoreJS.ECMAScriptStartup

end

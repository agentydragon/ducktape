module

public import EsmSplit.CoreJS.Number
public import EsmSplit.CoreJS.Realm
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Sort
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup.ArraySort
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Concat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.Operations
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Instance
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Definition
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Integrity
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Reflection
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Operations
public import EsmSplit.CoreJS.Runtime.ECMAScript.String.Operations
public import EsmSplit.CoreJS.Runtime.ECMAScript.String.Replace
public import EsmSplit.CoreJS.Runtime.ECMAScript.Symbol
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import EsmSplit.CoreJS.Runtime.Host.Properties
public import EsmSplit.CoreJS.Runtime.Object.Access
public import EsmSplit.CoreJS.Runtime.Object.ForIn
public import EsmSplit.CoreJS.Runtime.Operators
public import EsmSplit.CoreJS.State

@[expose] public section

/-! Runtime dispatch for primitive operations and recognized host calls and constructors.
The intrinsic families and shared object operations implement the dispatched behavior. -/

namespace CoreJS

variable {W : World}

/-- An ordinary [Object(value)](https://tc39.es/ecma262/#sec-object-value)
call on an object returns it unchanged via [ToObject](https://tc39.es/ecma262/#sec-toobject).
All arguments have already run. No conversion hooks, getters, proxy traps or
prototype lookups occur, so every live heap object qualifies, whatever its
kind. Construction has a separate dispatcher. -/
def objectIdentityEligible (s : State W) : Val → Bool
  | .host name => intrinsicType? name == some .function
  | .obj a => (s.objAt a).isSome
  | _ => false

def objectIdentity (arg : Val) : M W Val := fun s =>
  if objectIdentityEligible s arg then .ok arg s
  else .unknown (.model "Object requires a supported object identity") s

/-- Only the internal [[ParameterMap]] slot identifies strict arguments.
Neither an inherited slot nor a copy of all descriptors suffices. -/
def strictArgumentsReceiver (s : State W) : Val → Option Addr
  | .obj a => if (s.objAt a).any (·.strictArguments) then some a else none
  | _ => none

/-- Object.prototype.toString uses a string tag verbatim. It does not
coerce other values. An opaque result can have an unknown type. -/
def argumentsTagResult : Val → M W Val
  | .str tag => pure (.str (("[object " : JSString) ++ tag ++ ("]" : JSString)))
  | .host name => lift (inspectsHost name)
  | _ => pure (.str "[object Arguments]")

/-- [Object.prototype.toString](https://tc39.es/ecma262/#sec-object.prototype.tostring)
reads @@toStringTag *after* determining the builtin tag. A getter can
call back into the evaluator, mutate the receiver, throw or stop. -/
def withArgumentsTag (call : Call W) (callee this : Val) (fallback : M W Val) : M W Val :=
  if callee == .host Object.prototypeToStringHandle then
    (fun s => .ok (strictArgumentsReceiver s this) s : M W (Option Addr)) >>= fun
      | some a => getFrom call a this (.symbol (.wellKnown .toStringTag)) >>= argumentsTagResult
      | none => fallback
  else fallback

/-- [Object.prototype.toString](https://tc39.es/ecma262/#sec-object.prototype.tostring)
first computes a builtin tag, then reads @@toStringTag. Require independent
evidence of the Function tag on the same receiver, and check that the
current lookup cannot reach a descriptor or proxy. -/
def callableToStringEligible (s : State W) (this : Val) (args : List Val) : Bool :=
  match this, args with
  | .host name, [] =>
    (W.hostObject name).any (·.builtinFunctionTag) && functionTag? s name == some false
  | _, _ => false

def callableToString (this : Val) (args : List Val) : M W Val := fun s =>
  if callableToStringEligible s this args then .ok (.str "[object Function]") s
  else .unknown (.model "Object.prototype.toString needs a verified builtin tag and absent @@toStringTag") s

def hostCallRemaining (name : String) (this : Val) (args : List Val)
    (prepared : Option (Bool × JSString)) : M W Val :=
  if let some (text, search, replacement) := StringReplace.args? name this args then
    StringReplace.run text search replacement
  else if let some key := name.dropPrefix? "get TypedArray.prototype." then
    integerViewGetter key.toString this
  else if regexpWordReplaceCall name this args then
    match args with
    | search :: _ :: _ => regexpWordReplace search prepared
    | _ => unknown "RegExp replacement needs a search value and replacement string"
  else
    match worldArgs name this args with
    | none => unknown s!"host function {name} is called"
    | some (this, args) =>
      worldAnswer (.call name this args) fromWorld

/-- A call of the host function `name`: CoreJS handles the modeled intrinsics and dispatches other supported
functions to the world's step. -/
def hostCallWith (name : String) (this : Val) (args : List Val)
    (prepared : Option (Bool × JSString)) : M W Val :=
  if name == IntrinsicName.throwTypeError then Error.raiseType "strict arguments callee"
  else if name == IntrinsicName.symbol then symbolCreate (args.headD .undef)
  else if name == IntrinsicName.symbolFor then symbolFor (args.headD .undef)
  else if name == IntrinsicName.symbolKeyFor then symbolKeyFor (args.headD .undef)
  -- The evaluator has already evaluated every argument. Only an absent
  -- first argument defaults to the empty string; explicit undefined does not.
  else if name == (IntrinsicIdentity.constructor "String").handle then do
    let text ← lift (stringCallText (args.headD (.str "")))
    pure (.str text)
  else if name == IntrinsicName.array then constructArray args
  else if name == Array.isArrayHandle then arrayIsArray (args.headD .undef)
  else if name == IntrinsicName.regExp then constructRegExp args
  else if name == IntrinsicName.object then objectIdentity (args.headD .undef)
  else if name == Object.prototypeToStringHandle then callableToString this args
  else if name == Object.createHandle then objectCreate args
  else if name == Object.freezeHandle then objectFreeze (args.headD .undef)
  else if let some call := IntegrityCall.ofIntrinsic? name then integrityCall call (args.headD .undef)
  else if let some kind := OwnKeyKind.ofIntrinsic? name then reflectedOwnKeys kind (args.headD .undef)
  else hostCallRemaining name this args prepared

def hostCall (name : String) (this : Val) (args : List Val) : M W Val := fun s =>
  hostCallWith name this args (regexpWordReplacement? s name this args) s

/-- Does `hostCall` answer this call itself? A call of any other host value is a conversation with the world
(`Told.host`). -/
def hostAnswers (state : State W) (name : String) (this : Val) (args : List Val)
    (prepared : Option (Bool × JSString) := regexpWordReplacement? state name this args) : Bool :=
  name == IntrinsicName.throwTypeError || name == IntrinsicName.symbol ||
    name == IntrinsicName.symbolFor || name == IntrinsicName.symbolKeyFor ||
    name == (IntrinsicIdentity.constructor "String").handle || name == IntrinsicName.array ||
    (name == Array.isArrayHandle && !(args.headD .undef matches .host _)) ||
    name == IntrinsicName.regExp ||
    name == Object.createHandle ||
    (name == Object.freezeHandle && !(args.headD .undef matches .host _ | .error ..)) ||
    ((IntegrityCall.ofIntrinsic? name).isSome && !(args.headD .undef matches .host _ | .error ..)) ||
    ((OwnKeyKind.ofIntrinsic? name).isSome && !(args.headD .undef matches .host _ | .error ..)) ||
    (StringReplace.args? name this args).isSome ||
    name.startsWith "get TypedArray.prototype." ||
    prepared.isSome ||
    (if name == IntrinsicName.object then objectIdentityEligible state (args.headD .undef)
     else if name == Object.prototypeToStringHandle then callableToStringEligible state this args
     else (worldArgs name this args).isSome)

/-- [Map](https://tc39.es/ecma262/#sec-map-iterable) and
[Set](https://tc39.es/ecma262/#sec-set-iterable) via a derived constructor's
`super()`. Only their resolved constructor links enter this path. With no
arguments, no adder or iterator is read. OrdinaryCreateFromConstructor
first reads the original new target's prototype (including any getter and
abrupt completion), then allocates fresh empty internal slots. Stop if
GetPrototypeFromConstructor would need a realm fallback. -/
def constructCollectionParent (call : Call W) (name : String) (newTarget : Val) (args : List Val) :
    M W Val := do
  if args.isEmpty then
    let proto ← getProp call newTarget (.str "prototype")
    let .obj parent := proto | unknown "collection subclass requires an object prototype"
    let kind := if name == CollectionKind.map.identity then CollectionKind.map else .set
    return .obj (← alloc { collectionObject kind with proto := some parent })
  else unknown "collection subclass arguments are not modeled"

/-- Construct the intrinsic Array or a supported collection as its own new
target. `%Array%.prototype` and the collection constructors' `prototype`
properties are fixed; a different new target goes to the world. -/
def constructHost (other : M W Val) (name : String) (newTarget : Val) (args : List Val) : M W Val :=
  if name == IntrinsicName.array && newTarget == .host IntrinsicName.array then
    constructArray args
  else if name == IntrinsicName.regExp && newTarget == .host IntrinsicName.regExp then
    constructRegExp args
  else if name == "Proxy" && newTarget == .host "Proxy" then
    constructProxy args
  else
    match CollectionKind.ofHostHandle? name, newTarget, args with
    | some k, .host target, [] =>
      if target == name then do
        let a ← alloc (collectionObject k)
        pure (.obj a)
      else other
    | some .set, .host target, iterable :: _ =>
      if target == name then constructPrimitiveSet iterable else other
    | some .map, .host target, iterable :: _ =>
      if target == name then constructMap iterable else other
    | some .weakSet, .host target, iterable :: _ =>
      if target == name then constructWeakSet iterable else other
    | some .weakMap, .host target, iterable :: _ =>
      if target == name then constructEmptyWeakMap iterable else other
    | _, _, _ => other

/-- How `console.log` writes a primitive. An object is written by the host. -/
def logArg : Val → Except Abort String
  | .bigint n => pure (toString n ++ "n")
  | .num n => pure (if Num.isNegZero n then "-0" else Num.toString n)
  | .symbol _ => .error (.unknown "console.log writes a symbol")
  | .obj _ | .error .. => .error (.unknown "console.log writes an object")
  | v => do
    match (← toStr v).toString? with
    | some text => pure text
    | none => .error (.unknown "console.log writes an isolated UTF-16 surrogate")

/-- Add `reaction` to a pending slot; a settled slot is unchanged. -/
def PromiseSlot.react (reaction : PromiseReaction) : PromiseSlot → PromiseSlot
  | .pending reactions => .pending (reactions ++ [reaction])
  | slot => slot

/-- FulfillPromise or RejectPromise (§ 27.2.1.4, § 27.2.1.7) of a promise that `pending` says is pending with
`reactions`: record the result, then TriggerPromiseReactions (§ 27.2.1.8) enqueues one job for each reaction. -/
def settlePending (promise : Addr) (reactions : List PromiseReaction) (reject : Bool) (value : Val) : M W Unit := do
  modifyObj promise (Obj.mapPromise fun _ => if reject then .rejected value else .fulfilled value)
  enqueueJobs (reactions.map (·.job (if reject then .reject else .fulfill) value))

/-- A `then` handler (§ 27.2.5.4 steps 3–4): kept when callable, else empty. -/
def promiseHandler (v : Val) : M W (Option Val) := do
  let type ← lift (unop (← getState) .typeof v)
  pure (if type = .str "function" then some v else none)

/-- PerformPromiseThen (§ 27.2.5.4.1) with handlers already checked. A pending promise keeps the reaction; a
settled one enqueues its job now. -/
def performPromiseThen (promise : Addr) (reaction : PromiseReaction) : M W Unit := do
  match (← getNonProxyObj promise).promise with
  | some (.pending _) => modifyObj promise (Obj.mapPromise (PromiseSlot.react reaction))
  | some (.fulfilled value) => enqueueJobs [reaction.job .fulfill value]
  | some (.rejected reason) => enqueueJobs [reaction.job .reject reason]
  | none => unknown "PerformPromiseThen requires a modeled Promise"

def requireIteratorObject (message : String) : Val → M W Addr
  | .obj a => pure a
  | .host _ | .error .. => unknown "iterator protocol needs a modeled object"
  | _ => throwErr .type message

def prim (call : Call W) (p : Prim) (args : List Val) : M W Val := do
  let arg (i : Nat) : Val := args.getD i .undef
  match p with
  | .bigint n => pure (.bigint n)
  | .regExpGet getter =>
    readRegExp call getter (arg 0)
  | .valueTypeof => lift (unop (← getState) .typeof (arg 0))
  | .isConcatSpreadable => concatSpreadable call (arg 0)
  | .globalTypeof name =>
    observeGlobalTypeof name
  | .globalObject => pure (.obj globalObject)
  | .globalRef name =>
    readObservedRef (.binding name)
  | .importMeta key =>
    readHostRef (.importMeta key)
  | .wellKnownSymbol sym =>
    let value ← readHostRef (.property "Symbol" sym.member)
    if value == .host sym.description then
      pure (.symbol (.wellKnown sym))
    else
      unknown s!"ambient {sym.description} has an unsupported identity"
  | .iteratorSymbol => pure (.symbol (.wellKnown .iterator))
  | .iteratorObject => .obj <$> requireIteratorObject "iterator protocol value is not an object" (arg 0)
  | .freshSymbol =>
    match ← readHostRef (.binding "Symbol") with
    | .host IntrinsicName.symbol =>
      match args with
      | [] | [.str _] => allocSymbol
      | _ =>
        unknown "unsupported Symbol description"
    | _ =>
      unknown "ambient Symbol has an unsupported identity"
  | .opaqueAmbientRef name =>
    unknown s!"ambient binding {name} is reached"
  | .opaqueConstructorRef name =>
    unknown s!"ambient constructor {name} is reached"
  | .opaqueAmbientMemberRef receiver member =>
    unknown s!"ambient member {receiver}.{member} is reached"
  | .instanceOf =>
    instanceOf call (arg 0) (arg 1)
  | .privateSlot op =>
    privateSlot call op (arg 0) (arg 1) (arg 2) (arg 3)
  | .callWithReceiver =>
    call (arg 0) (arg 1) (args.drop 2)
  | .stringSplit => stringSplit call (arg 0) (arg 1) (arg 2)
  | .checkArrayFrom =>
    let .host IntrinsicName.array ←
      readHostRef (.binding "Array") | unknown "Array.from requires the intrinsic Array constructor"
    let .host "%Array.from%" ←
      readHostRef
          (.property IntrinsicName.array "from") | unknown "Array.from requires the intrinsic method"
    pure .undef
  | .templateIterable =>
    let v := arg 0
    let .obj a := v | unknown "Array.from source needs a modeled iterable"
    let o ← getNonProxyObj a
    if !(o.array && o.testIntegrity .frozen) then
      unknown "Array.from source is not a template array"
    else
      match ← lookupProp a (.symbol (.wellKnown .iterator)) with
      | some (.data (.host "Array.prototype.values") ..) =>
        pure v
      | _ =>
        unknown "template Array.from requires the intrinsic array iterator"
  | .templateArray cooked =>
    let values := if cooked then args.drop 1 else args
    let raw := if cooked then args.head? else none
    return .obj (← alloc (templateArrayObject values raw))
  | .sortNumericTuples => ECMAScriptStartup.ArraySort.numericTuples (arg 0) (arg 1)
  | .sortDistinctStringRecords => ECMAScriptStartup.ArraySort.distinctStringRecords (arg 0) (arg 1)
  | .replayArraySort property keys order =>
    ECMAScriptStartup.ArraySort.replay property keys order (arg 0) (arg 1)
  | .sparseArray holes =>
    .obj <$> alloc (sparseArrayObject holes args)
  | .mapValues => mapValues (arg 0)
  | .mapIteratorNext => valueIteratorNext .map (arg 0)
  | .arrayValues => arrayValues (arg 0)
  | .arrayIteratorNext => valueIteratorNext .array (arg 0)
  | .allocatePromise => .obj <$> alloc (Promise.pendingObject promiseProto)
  | .isPromise => do
    match arg 0 with
    | .obj promise => pure (.bool (← getNonProxyObj promise).promise.isSome)
    | .host _ => unknown "Promise brand of opaque host value"
    | _ => pure (.bool false)
  | .settlePromise reject => do
    let .obj promise := arg 0 | unknown "settlement requires a modeled Promise"
    let value := arg 1
    let obj ← getNonProxyObj promise
    match obj.promise with
    | some (.pending reactions) =>
      if reject then
        settlePending promise reactions true value
        pure .undef
      else
        match value with
        | .obj a =>
          if args.length = 3 then
            match ← promiseHandler (arg 2) with
            | some then_ => enqueueJobs [.resolveThenable promise (.obj a) then_]
            | none => settlePending promise reactions false value
            pure .undef
          else unknown "Promise resolution requires an observed then"
        | .host _ | .error .. => unknown "Promise resolution requires thenable semantics"
        | _ =>
          settlePending promise reactions false value
          pure .undef
    | some _ => pure .undef
    | none => unknown "settlement requires a modeled Promise"
  | .await _ => unknown "await outside the top level of an async function body"
  | .awaitValue => unknown "await outside a top-level await statement needs a machine that suspends"
  | .performPromiseThen => do
    let .obj promise := arg 0 | unknown "PerformPromiseThen requires a modeled Promise"
    let onFulfilled ← promiseHandler (arg 1)
    let onRejected ← promiseHandler (arg 2)
    performPromiseThen promise
      { capability := some { promise := arg 3, resolve := arg 4, reject := arg 5 }, onFulfilled, onRejected }
    pure .undef
  | .dynamicImport target => do
    -- EvaluateImportCall creates the Promise capability before HostLoadImportedModule.
    let promise ← alloc (Promise.pendingObject promiseProto)
    let _ ← requestImport target
    pure (.obj promise)
  | .unresolvedImport importer specifier =>
    unknown (match importer with
      | some path => s!"unresolved dynamic import {specifier} from {path}"
      | none => s!"browser rejects bare dynamic import {specifier} with an empty import map")
  | .forInKeys =>
    forInKeys (arg 0)
  | .checkForInKeys =>
    checkForInKeys (arg 0) (arg 1)
  | .log =>
    match args with
    | .str format :: _ :: _ =>
      if format.units.contains '%'.toNat.toUInt16 then
        unknown "console.log with a format string"
      else
        pure ()
    | _ =>
      pure ()
    let line ← lift (args.mapM logArg)
    modifyState fun s => { s with out := s.out.push (" ".intercalate line) }
    pure .undef
  | .defineProperties => objectDefineProperties call args
  | .create => objectCreate args
  | .getPrototypeOf =>
    match arg 0 with
    | .undef | .null =>
      throwErr .type "cannot convert undefined or null to object"
    | .obj a =>
      do
        pure
            (match (← getNonProxyObj a).proto with
            | some p => prototypeValue p
            | none => .null)
    | _ =>
      unknown "the prototype of a primitive or a host value"
  | .getOwnPropertyDescriptor => getOwnPropertyDescriptor (arg 0) (arg 1)
  | .hasOwnProperty => hasOwnProperty (arg 0) (arg 1)
  | .setPrototypeOf =>
    do
      match arg 0 with
      | .undef | .null =>
        throwErr .type "Object.setPrototypeOf called on null or undefined"
      | _ =>
        pure ()
      let parent ←
        match arg 1 with
        | .null =>
          pure none
        | v =>
          some <$> requireObj "object prototype" v
      match arg 0 with
      | .obj a => setModeledPrototype a parent
      | .host name =>
        unknown s!"host value {name} is inspected"
      | .error .. =>
        unknown "an engine error is inspected"
      | v =>
        pure v
  | .defineProperty => defineProperty call false args
  | .reflectDefineProperty => defineProperty call true args

end CoreJS

end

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

def hostCallRemaining (name : String) (this : Val) (args : List Val) : M W Val :=
  if let some key := name.dropPrefix? "get TypedArray.prototype." then
    integerViewGetter key.toString this
  else if name == "Set.prototype.add" then setAdd this (args.headD .undef)
  else if name == "Set.prototype.has" then setHas this (args.headD .undef)
  else if name == "get Set.prototype.size" then setSize this
  else if name == "Map.prototype.has" then mapHas this (args.headD .undef)
  else if name == "Map.prototype.get" then mapGet this (args.headD .undef)
  else if name == "Map.prototype.set" then mapSet this (args.headD .undef) (args[1]?.getD .undef)
  else if regexpWordReplaceCall name this args then
    match args with
    | search :: replacement :: _ => regexpWordReplace this search replacement
    | _ => unknown "RegExp replacement needs a search value and replacement string"
  else
    match worldArgs name this args with
    | none => unknown s!"host function {name} is called"
    | some (this, args) => fun s =>
      let (result, state) := W.step name this args s.world.state
      fromWorld { s with world := { s.world with state } } result

/-- A call of the host function `name`: CoreJS handles the modeled intrinsics and dispatches other supported
functions to the world's step. -/
def hostCall (name : String) (this : Val) (args : List Val) : M W Val :=
  if name == IntrinsicName.throwTypeError then throwErr .type "strict arguments callee"
  else if name == IntrinsicName.symbol then symbolCreate (args.headD .undef)
  else if name == IntrinsicName.symbolFor then symbolFor (args.headD .undef)
  else if name == IntrinsicName.symbolKeyFor then symbolKeyFor (args.headD .undef)
  else if name == IntrinsicName.array then constructArray args
  else if name == Array.isArrayHandle then arrayIsArray (args.headD .undef)
  else if name == IntrinsicName.regExp then constructRegExp args
  else if name == Object.createHandle then objectCreate args
  else if name == Object.freezeHandle then objectFreeze (args.headD .undef)
  else if let some kind := OwnKeyKind.ofIntrinsic? name then reflectedOwnKeys kind (args.headD .undef)
  else hostCallRemaining name this args

/-- The intrinsics `hostCall` answers before its table (`hostCallRemaining`). Their modeled result is the call's
result in every state; lemmas about initializers depend on that. An unmodeled case of any other intrinsic goes
to the world (`hostInvoke`). -/
def hostCallExact (name : String) : Bool :=
  name == IntrinsicName.throwTypeError || name == IntrinsicName.symbol ||
    name == IntrinsicName.symbolFor || name == IntrinsicName.symbolKeyFor ||
    name == IntrinsicName.array || name == Array.isArrayHandle ||
    name == IntrinsicName.regExp || name == Object.createHandle ||
    name == Object.freezeHandle || (OwnKeyKind.ofIntrinsic? name).isSome

/-- Does `hostCall` answer this call itself? A call of any other host value is a conversation with the world
(`Told.host`). -/
def hostAnswers (state : State W) (name : String) (this : Val) (args : List Val) : Bool :=
  name == IntrinsicName.throwTypeError || name == IntrinsicName.symbol ||
    name == IntrinsicName.symbolFor || name == IntrinsicName.symbolKeyFor ||
    name == IntrinsicName.array ||
    (name == Array.isArrayHandle && !(args.headD .undef matches .host _)) ||
    name == IntrinsicName.regExp ||
    name == Object.createHandle ||
    (name == Object.freezeHandle && !(args.headD .undef matches .host _ | .error ..)) ||
    ((OwnKeyKind.ofIntrinsic? name).isSome && !(args.headD .undef matches .host _ | .error ..)) ||
    (name == "Set.prototype.add" && !(this matches .host _) && (args.headD .undef).primitive?.isSome) ||
    (["Set.prototype.has", "get Set.prototype.size", "Map.prototype.has", "Map.prototype.get", "Map.prototype.set"].contains name &&
      !(this matches .host _)) ||
    name.startsWith "get TypedArray.prototype." ||
    regexpWordReplaceEligible state name this args ||
    (worldArgs name this args).isSome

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
      if target == name then constructPrimitiveMap iterable else other
    | some .weakMap, .host target, iterable :: _ =>
      if target == name then constructEmptyWeakMap iterable else other
    | _, _, _ => other

/-- How `console.log` writes a primitive. An object is written by the host. -/
def logArg : Val → Except Abort String
  | .num n => pure (if Num.isNegZero n then "-0" else Num.toString n)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => .error (.unknown "console.log writes a symbol")
  | .obj _ | .error .. => .error (.unknown "console.log writes an object")
  | v => do
    match (← toStr v).toString? with
    | some text => pure text
    | none => .error (.unknown "console.log writes an isolated UTF-16 surrogate")

def prim (call : Call W) (p : Prim) (args : List Val) : M W Val := do
  let arg (i : Nat) : Val := args.getD i .undef
  match p with
  | .regExpGet getter =>
    readRegExp call getter (arg 0)
  | .valueTypeof => lift (unop (← getState) .typeof (arg 0))
  | .isConcatSpreadable => concatSpreadable call (arg 0)
  | .globalTypeof name =>
    observeGlobalTypeof name
  | .globalRef name =>
    readObservedRef (.binding name)
  | .importMeta key =>
    readHostRef (.importMeta key)
  | .wellKnownSymbol sym =>
    let value ← readHostRef (.property "Symbol" sym.member)
    if value == .host sym.description then
      pure (.wellKnownSymbol sym)
    else
      unknown s!"ambient {sym.description} has an unsupported identity"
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
    if !(o.array && o.frozen) then
      unknown "Array.from source is not a template array"
    else
      match ← lookupProp a (.wellKnownSymbol .iterator) with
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
  | .mapIteratorNext => mapIteratorNext (arg 0)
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
    | some .pending =>
      if reject then
        modifyObj promise (fun o => { o with promise := some (.rejected value) })
        pure .undef
      else
        match value with
        | .obj _ | .host _ | .error .. => unknown "Promise resolution requires thenable semantics"
        | _ =>
          modifyObj promise (fun o => { o with promise := some (.fulfilled value) })
          pure .undef
    | some _ => pure .undef
    | none => unknown "settlement requires a modeled Promise"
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
  | .defineProperty =>
    do
      let a ← requireObj "Object.defineProperty target" (arg 0)
      let k ← toKey (arg 1)
      defineOwn a k (← toDesc call (arg 2))
      pure (arg 0)

end CoreJS

end

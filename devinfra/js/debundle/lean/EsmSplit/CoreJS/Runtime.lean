module

public import EsmSplit.CoreJS.Number
public import EsmSplit.CoreJS.Realm
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Integrity
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Reflection
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Operations
public import EsmSplit.CoreJS.Runtime.Object.ForIn
public import EsmSplit.CoreJS.Runtime.ECMAScript.Symbol
public import EsmSplit.CoreJS.Runtime.Host.Properties
public import EsmSplit.CoreJS.Runtime.Operators
public import EsmSplit.CoreJS.State

@[expose] public section

/-! CoreJS operations on values, objects, and the host. Operations that invoke
JavaScript take the evaluator's call function. -/

namespace CoreJS

variable {W : World}

/-- An empty intrinsic collection has no own properties. Maps and Sets
carry their entries in private slots. Weak collection brands remain opaque. -/
def collectionObject (k : CollectionKind) : Obj :=
  { proto := some (collectionProto k), props := [],
    setData := if k == .set then some [] else none,
    mapData := if k == .map then some [] else none }

def canonicalCollectionKey : Primitive → Primitive
  | .num n => .num (if n == 0 then 0 else n)
  | key => key

def readPrimitiveSet : Val → M W (List Primitive)
  | .obj address => do
    let some entries := (← getObj address).setData | throwErr .type "incompatible Set receiver"
    pure entries
  | .host name => unknown s!"cannot determine the Set brand of host value {name}"
  | _ => throwErr .type "incompatible Set receiver"

def setAdd (receiver value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let entries ← readPrimitiveSet (.obj address)
    match value.primitive? with
    | some key =>
      if entries.any (·.sameValueZero key) then
        pure (.obj address)
      else
        writeObj address fun o => {o with setData := some (entries ++ [canonicalCollectionKey key])}
        pure (.obj address)
    | none => unknown "Set.add requires a represented primitive key"
  | .host name => unknown s!"cannot determine the Set brand of host value {name}"
  | _ => throwErr .type "incompatible Set receiver"

def setHas (receiver value : Val) : M W Val := do
  let entries ← readPrimitiveSet receiver
  let some key := value.primitive? | unknown "Set.has requires a represented primitive key"
  pure (.bool (entries.any (·.sameValueZero key)))

def setSize (receiver : Val) : M W Val := do
  let entries ← readPrimitiveSet receiver
  pure (.num (Float.ofNat entries.length))

def readMap : Val → M W (List (Primitive × Val))
  | .obj address => do
    let some entries := (← getObj address).mapData | throwErr .type "incompatible Map receiver"
    pure entries
  | .host name => unknown s!"cannot determine the Map brand of host value {name}"
  | _ => throwErr .type "incompatible Map receiver"

def mapHas (receiver key : Val) : M W Val := do
  let entries ← readMap receiver
  let some key := key.primitive? | unknown "Map.has requires a represented primitive key"
  pure (.bool (entries.any (fun entry => key.sameValueZero entry.1)))

/-- `Map.prototype.values` uses [CreateMapIterator](https://tc39.es/ecma262/#sec-createmapiterator)
with the value iteration kind. This model does not yet create key or entry iterators. -/
def mapValues (receiver : Val) : M W Val := do
  let _ ← readMap receiver
  let .obj source := receiver | unknown "Map.values requires a modeled receiver"
  let iterator ← alloc { proto := some mapIteratorProto, props := [], mapValueCursor := some ⟨some source, 0⟩ }
  pure (.obj iterator)

def iteratorResult (value : Val) (done : Bool) : M W Val := do
  let result ← alloc { proto := some objectProto, props := [
    ("value", .data value true true true), ("done", .data (.bool done) true true true)] }
  pure (.obj result)

/-- Resume the modeled [Map Iterator](https://tc39.es/ecma262/#sec-%mapiteratorprototype%.next).
The model represents the iterator's suspended execution with a cursor. -/
def mapIteratorNext (receiver : Val) : M W Val := do
  let .obj a := receiver | throwErr .type "incompatible Map iterator receiver"
  let obj ← getObj a
  let some cursor := obj.mapValueCursor | throwErr .type "incompatible Map iterator receiver"
  let some source := cursor.source | iteratorResult .undef true
  let entries ← readMap (.obj source)
  match entries[cursor.index]? with
  | some (_, value) =>
    modifyObj a (fun o => {o with mapValueCursor := some {cursor with index := cursor.index + 1} })
    iteratorResult value false
  | none =>
    modifyObj a (fun o => {o with mapValueCursor := some {cursor with source := none} })
    iteratorResult .undef true

def mapGet (receiver key : Val) : M W Val := do
  let entries ← readMap receiver
  let some key := key.primitive? | unknown "Map.get requires a represented primitive key"
  return match entries.find? (fun entry => key.sameValueZero entry.1) with
    | some (_, value) => value
    | none => .undef

/-- Map insertion replaces the value of an existing SameValueZero key in place. -/
def insertMapEntry (key : Primitive) (value : α) : List (Primitive × α) → List (Primitive × α)
  | [] => [(canonicalCollectionKey key, value)]
  | (oldKey, oldValue) :: rest =>
    if key.sameValueZero oldKey then (oldKey, value) :: rest
    else (oldKey, oldValue) :: insertMapEntry key value rest

def mapSet (receiver key value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let entries ← readMap (.obj address)
    match key.primitive? with
    | some k =>
      writeObj address fun o => {o with mapData := some (insertMapEntry k value entries)}
      pure (.obj address)
    | none => unknown "Map.set requires a represented primitive key"
  | .host name => unknown s!"cannot determine the Map brand of host value {name}"
  | _ => throwErr .type "incompatible Map receiver"

/-- Create a fresh ordinary object with the supplied prototype. -/
def objectCreate (args : List Val) : M W Val := do
  let parent ←
    match args.getD 0 .undef with
    | .null => pure none
    | v => some <$> requireObj "object prototype" v
  if (args.getD 1 .undef) matches .undef then
    .obj <$> alloc { proto := parent, props := [] }
  else
    unknown "Object.create with properties"

/-- Dispatch collection methods, RegExp replacement, and calls to a primitive world step. -/
def integerViewBrand : Val → M W (Option IntegerView)
  | .obj a => (·.integerView) <$> getObj a
  | .host name => unknown s!"cannot determine the typed array brand of {name}"
  | _ => pure none

def integerViewGetter (key : String) (receiver : Val) : M W Val := do
  let view ← integerViewBrand receiver
  if key == "[Symbol.toStringTag]" then
    return view.map (fun v => .str v.kind.name) |>.getD .undef
  let some view := view | throwErr .type "typed array getter requires a typed array"
  fun s =>
    match W.hostRef (.property view.backing key) s.world.state with
    | some (value, state) => .ok value.val { s with world := { s.world with state } }
    | none => unknown s!"unsupported typed array metadata {key}" s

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
  else if name == IntrinsicName.arrayIsArray then arrayIsArray (args.headD .undef)
  else if name == IntrinsicName.regExp then constructRegExp args
  else if name == IntrinsicName.objectCreate then objectCreate args
  else if name == IntrinsicName.objectFreeze then objectFreeze (args.headD .undef)
  else if let some kind := OwnKeyKind.ofIntrinsic? name then reflectedOwnKeys kind (args.headD .undef)
  else hostCallRemaining name this args

/-- Does `hostCall` answer this call itself? A call of any other host value is a conversation with the world
(`Told.host`). -/
def hostAnswers (state : State W) (name : String) (this : Val) (args : List Val) : Bool :=
  name == IntrinsicName.throwTypeError || name == IntrinsicName.symbol ||
    name == IntrinsicName.symbolFor || name == IntrinsicName.symbolKeyFor ||
    name == IntrinsicName.array ||
    (name == IntrinsicName.arrayIsArray && !(args.headD .undef matches .host _)) ||
    name == IntrinsicName.regExp ||
    name == IntrinsicName.objectCreate ||
    (name == IntrinsicName.objectFreeze && !(args.headD .undef matches .host _ | .error ..)) ||
    ((OwnKeyKind.ofIntrinsic? name).isSome && !(args.headD .undef matches .host _ | .error ..)) ||
    (name == "Set.prototype.add" && !(this matches .host _) && (args.headD .undef).primitive?.isSome) ||
    (["Set.prototype.has", "get Set.prototype.size", "Map.prototype.has", "Map.prototype.get", "Map.prototype.set"].contains name &&
      !(this matches .host _)) ||
    name.startsWith "get TypedArray.prototype." ||
    regexpWordReplaceEligible state name this args ||
    (worldArgs name this args).isSome

def checkArrayIteratorNext : M W Unit := do
  let proto ← getObj arrayIteratorProto
  match proto.props.lookup (.str "next") with
  | some (.data (.host "ArrayIterator.prototype.next") ..) =>
    pure ()
  | _ =>
    unknown "array iterator next differs from the modeled intrinsic"

def denseArrayIndices (bound : Nat) (why : String) (o : Obj) : Except Abort (List Nat) := do
  let reason := Abort.unknown why
  unless o.array do throw reason
  let some (.data (.num size) ..) := o.props.lookup (.str "length") | throw reason
  let length := size.toUInt64.toNat
  unless size == Float.ofNat length && length ≤ bound do throw reason
  pure (List.range length)

/-- Read a snapshot of own array elements under the native iterator guards.
The readers here inspect values without changing the array. Holes and
index accessors require the full iterator protocol. -/
def readDenseArrayWith (read : Val → M W α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) := do
  let .obj address := v | unknown "expected a modeled Array"
  let iterator ← lookupProp address (.wellKnownSymbol .iterator)
  if iterator matches some (.data (.host "Array.prototype.values") ..) then
    checkArrayIteratorNext
    let obj ← getObj address
    let indices ← lift (denseArrayIndices bound why obj)
    indices.mapM fun i =>
      match obj.props.lookup (.str (toString i)) with
      | some (.data value ..) => read value
      | _ => unknown why
  else
    unknown "expected the intrinsic Array iterator"

def readDenseArray (convert : Val → Option α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) :=
  readDenseArrayWith (fun item =>
    match convert item with
    | some value => pure value
    | none => unknown why) bound why v

/-- A nullish input skips the adder lookup. Otherwise validate it before reading the iterable. -/
def guardCollectionInput (kind : CollectionKind) (method : String) (iterable : Val)
    (empty : α) (read : M W α) : M W α := do
  if isNullish iterable then return empty
  let prototype ← getObj (collectionProto kind)
  let expected := s!"{kind.global}.prototype.{method}"
  let intrinsic := match prototype.props.lookup (.str method) with
    | some (.data (.host name) ..) => name == expected
    | _ => false
  if intrinsic then read else unknown s!"{kind.global} constructor requires the intrinsic {expected}"

/-- With a non-nullish iterable, the intrinsic Set constructor checks
`add` before acquiring the iterator. The snapshot is valid only when each
insertion uses the native implementation. -/
def primitiveSetEntries (iterable : Val) : M W (List Primitive) :=
  guardCollectionInput .set "add" iterable [] do
    let values ← readDenseArray Val.primitive? 4096 "Set requires a small dense array of primitive data" iterable
    let reversed := values.foldl (init := []) fun (entries : List Primitive) value =>
      if entries.any (·.sameValueZero value) then entries
      else canonicalCollectionKey value :: entries
    pure reversed.reverse

def constructPrimitiveSet (iterable : Val) : M W Val := do
  let entries ← primitiveSetEntries iterable
  .obj <$> alloc { collectionObject .set with setData := some entries }

def readPrimitiveMapPair (entry : Val) : M W (Primitive × Val) := do
  let pair ← readDenseArrayWith pure 2 "Map entries require dense pairs" entry
  match pair with
  | [key, value] =>
    let some primitive := Val.primitive? key | unknown "Map entries require primitive keys"
    pure (primitive, value)
  | _ => unknown "Map entry is not a pair"

def primitiveMapEntries (iterable : Val) : M W (List (Primitive × Val)) :=
  guardCollectionInput .map "set" iterable [] do
    let entries ← readDenseArrayWith readPrimitiveMapPair 4096
      "Map requires a small dense array of pair entries" iterable
    pure (entries.foldl (init := []) fun map (key, value) => insertMapEntry key value map)

def constructPrimitiveMap (iterable : Val) : M W Val := do
  let entries ← primitiveMapEntries iterable
  .obj <$> alloc { collectionObject .map with mapData := some entries }

def checkEmptyWeakMapInput (iterable : Val) : M W Unit :=
  guardCollectionInput .weakMap "set" iterable () do
    discard (readDenseArray Val.primitive? 0 "WeakMap requires an empty Array iterable" iterable)

def constructEmptyWeakMap (iterable : Val) : M W Val := do
  checkEmptyWeakMapInput iterable
  .obj <$> alloc (collectionObject .weakMap)

def proxyObject (target handler : Addr) (callable : Bool) : Obj :=
  { proto := none, props := [], proxy := some ⟨target, handler, callable⟩ }

/-- Allocate a proxy for two modeled ordinary objects. The handler is not
consulted until a proxy operation needs one of its methods. -/
def constructProxy (args : List Val) : M W Val := do
  match args.headD .undef, args[1]?.getD .undef with
  | .obj target, .obj handler =>
    let object ← getObj target
    let _ ← getObj handler
    .obj <$> alloc (proxyObject target handler object.code.isSome)
  | .host _, _ | _, .host _ | .error .., _ | _, .error .. =>
    unknown "Proxy requires modeled target and handler objects"
  | _, _ => throwErr .type "Proxy target and handler must be objects"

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

/-- A member of a primitive prototype, or else what `Object.prototype` has. -/
abbrev protoPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (owner : String) (names : List String) (base : Val) :
    PropertyKey → m Val
  | .str k =>
    if names.contains k then pure (.host (IntrinsicName.prototypeMethod owner k))
    else getFromWith sync call objectProto base (.str k)
  | .wellKnownSymbol sym =>
    if sym == .iterator && owner == "String.prototype" then
      sync (unknown "String.prototype[Symbol.iterator] is a host method")
    else getFromWith sync call objectProto base (.wellKnownSymbol sym)
  | .symbol identity => getFromWith sync call objectProto base (.symbol identity)
  | .registeredSymbol key => getFromWith sync call objectProto base (.registeredSymbol key)

def protoProp (call : Call W) (owner : String) (names : List String) (base : Val)
    (key : PropertyKey) : M W Val :=
  protoPropWith (fun x => x) call owner names base key

/-- `base[key]` in the caller's effect. Only the actual accessor invocation
can re-enter the evaluator; its result flows out with that effect intact. -/
abbrev getPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (base key : Val) : m Val := do
  match base with
  | .undef | .null =>
    sync (throwErr .type "cannot read properties of undefined or null")
  | .obj a =>
    getFromWith sync call a base (← sync (toKey key))
  | .str s =>
    let k ← sync (toKey key)
    match stringOwn s k with
    | some v =>
      sync (lift v)
    | none =>
      protoPropWith sync call "String.prototype" stringProtoNames base k
  | .num _ =>
    protoPropWith sync call "Number.prototype" numberProtoNames base (← sync (toKey key))
  | .bool _ =>
    protoPropWith sync call "Boolean.prototype" booleanProtoNames base (← sync (toKey key))
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    sync (unknown "a property of a symbol primitive")
  | .error .. =>
    sync (unknown "a property of an engine error")
  | .host name =>
    match ← sync (toKey key) with
    | .str k =>
      sync (hostMember name k)
    | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
      sync (unknown s!"a symbol property of host value {name}")

/-- State-only instantiation for existing callers. -/
def getProp (call : Call W) (base key : Val) : M W Val :=
  getPropWith (fun x => x) call base key

/-- Accept only the comparator form used by the pinned locale selector. Its
body is pure and always returns a nonzero result, so the engine's measured
permutation is needed to preserve that engine's behavior. -/
def sortComparatorKey (fn : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort requires a pure two-parameter string-key comparator"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.cond (.binary .gt (.get (.var a) (.str first)) (.get (.var b) (.str second)))
        (.num positive) (.unary .neg (.num negative)))]) _ _) := fn.code | throw refusal
  unless left != right && left == a && right == b && first == second && positive == 1 && negative == 1 do
    throw refusal
  let some property := first.toString? | throw refusal
  pure property

/-- Snapshot own string data keys only. Accessors, inherited indices, and
non-object values can run code or change the sort inputs. -/
def arraySortKey (array : Obj) (property : String) (index : Nat) : M W JSString := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let obj ← getObj address
    match obj.props.lookup (.str property) with
    | some (.data (.str key) ..) => pure key
    | _ => unknown "Array.sort requires each comparison key to be an own string data property"
  | _ => unknown "Array.sort requires a dense array of modeled objects in own data properties"

def checkArraySortOrder (observedKeys : List (List Nat)) (order : List Nat) (keys : List JSString) :
    Except Abort Unit := do
  let units := keys.map fun key => key.units.map UInt16.toNat
  unless units == observedKeys do
    throw (.unknown "Array.sort input keys differ from the host observation")
  unless units.Nodup do
    throw (.unknown "Array.sort comparison keys are repeated")
  let invalid := Abort.unknown "Array.sort observation is not an ascending UTF-16 permutation"
  let some output := order.mapM (keys[·]?) | throw invalid
  let ascending := (output.zip (output.drop 1)).all fun (left, right) => compare left right == .lt
  unless output.length == keys.length && ascending do throw invalid

def writeArraySortItem (receiver : Val) (snapshot : Obj) (source destination : Nat) : M W Unit :=
  match snapshot.props.lookup (.str (toString source)) with
  | some (.data value ..) => setOnReceiver receiver (.str (toString destination)) value
  | _ => unknown "Array.sort observation names a missing data property"

/-- Replay a witnessed order only after checking the exact comparator, dense
array, own string keys, and the native engine's ascending UTF-16 permutation.
Indexed writes run in order and use strict OrdinarySet semantics. -/
def replayArraySort (property : String) (observedKeys : List (List Nat)) (order : List Nat)
    (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array receiver"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (sortComparatorKey (← getObj compareFn))
  if key != property then
    unknown "Array.sort property differs from the host observation"
  else
    let snapshot ← getObj target
    let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
      "Array.sort requires an ordinary array length" snapshot)
    let keys ← indices.mapM (arraySortKey snapshot key)
    lift (checkArraySortOrder observedKeys order keys)
    let _ ← order.zipIdx.mapM fun (source, destination) => writeArraySortItem receiver snapshot source destination
    pure receiver

/-- A pure arithmetic comparator over own numeric tuple fields. -/
def numericTupleComparator (obj : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort needs a pure numeric tuple comparator or a deployment observation"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.binary .sub (.get (.var a) (.num first)) (.get (.var b) (.num second)))]) _ _) :=
    obj.code | throw refusal
  let index := first.toUInt64.toNat
  unless left != right && left == a && right == b && first == second &&
      first == Float.ofNat index && index < 4294967295 do throw refusal
  pure (toString index)

def arrayNumericSortKey (array : Obj) (property : String) (index : Nat) : M W Float := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let entry ← getObj address
    if entry.proxy.isSome then unknown "Array.sort requires ordinary tuples"
    else
      match entry.props.lookup (.str property) with
      | some (.data (.num key) ..) =>
        if key.isNaN || key.isInf then unknown "Array.sort requires finite numeric keys"
        else pure key
      | _ => unknown "Array.sort requires own numeric tuple keys"
  | _ => unknown "Array.sort requires dense modeled tuples"

def sortNumericTuples (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (numericTupleComparator (← getObj compareFn))
  let snapshot ← getObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arrayNumericSortKey snapshot key)
  let order := keys.zipIdx.mergeSort (fun (a, _) (b, _) => a <= b)
  let _ ← order.zipIdx.mapM fun ((_, source), destination) => writeArraySortItem receiver snapshot source destination
  pure receiver

/-- `base[key] = v` in strict code. A setter runs with `base` as `this`. -/
def setProp (call : Call W) (base key v : Val) : M W Unit := do
  match base with
  | .undef | .null =>
    throwErr .type "cannot set properties of undefined or null"
  | .obj a =>
    let k ← toKey key
    let o ← getObj a
    match o.integerView, integerIndex k with
    | some view, some index =>
      let n ← lift (toNumber v)
      if let some i := index.filter (· < view.length) then
        discard (writeHostProperty view.backing (toString i) (.num n))
    | _, _ => setFrom call a base k v
  | .str s =>
    let k ← toKey key
    if (stringOwn s k).isSome then
      throwErr .type s!"cannot assign to read only property {k}"
    else
      unknown "a property is set on a primitive"
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    unknown "a property is set on a primitive"
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    match ← toKey key with
    | .str key => setHostProperty name key v
    | _ => unknown s!"a symbol property of host value {name} is written"

/-- `key in base`. -/
def hasProp (key base : Val) : M W Val := do
  match base with
  | .obj a =>
    pure (.bool (← lookupProp a (← toKey key)).isSome)
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    match ← toKey key with
    | .str k => observeHostIn name k
    | _ => unknown s!"a symbol property of host value {name}"
  | _ =>
    throwErr .type "cannot use 'in' to search in a primitive"

/-- `ToPropertyDescriptor`: the fields are read in the specified order, and reading one may run a getter. -/
def toDesc (call : Call W) (v : Val) : M W Desc := do
  let a ← requireObj "property description" v
  let field (k : String) : M W (Option Val) := do
    if (← lookupProp a k).isSome then
      some <$> getProp call v (.str k)
    else
      pure none
  let flag (k : String) : M W (Option Bool) := do
    match ← field k with
    | some x =>
      some <$> lift (toBoolean x W.hostObject)
    | none =>
      pure none
  let callable (k : String) : M W (Option Val) := do
    match ← field k with
    | some (.host name) =>
      unknown s!"host value {name} is inspected"
    | some .undef =>
      pure (some .undef)
    | some f =>
      if isCallable (← getState) f then
        pure (some f)
      else
        throwErr .type s!"{k}ter must be a function"
    | none =>
      pure none
  let enumerable ← flag "enumerable"
  let configurable ← flag "configurable"
  let value ← field "value"
  let writable ← flag "writable"
  let get ← callable "get"
  let set ← callable "set"
  if (get.isSome || set.isSome) && (value.isSome || writable.isSome) then
    throwErr .type "a property descriptor has both accessors and a value"
  else
    pure { value, writable, get, set, enumerable, configurable }

/-- How `console.log` writes a primitive. An object is written by the host. -/
def logArg : Val → Except Abort String
  | .num n => pure (if Num.isNegZero n then "-0" else Num.toString n)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => .error (.unknown "console.log writes a symbol")
  | .obj _ | .error .. => .error (.unknown "console.log writes an object")
  | v => do
    match (← toStr v).toString? with
    | some text => pure text
    | none => .error (.unknown "console.log writes an isolated UTF-16 surrogate")

/-- OrdinaryHasInstance, after the callable check. A primitive left operand
returns false before looking up the constructor's prototype. -/
def ordinaryInstance (call : Call W) (value ctor : Val) : M W Val := do
  match value with
  | .obj a =>
    let proto ← getProp call ctor (.str "prototype")
    let target ← requireObj "constructor prototype" proto
    let o ← getObj a
    return .bool (← chainContains target o.proto)
  | .error .. | .host _ =>
    unknown "instanceof on an unmodeled object"
  | _ =>
    pure (.bool false)

/-- InstanceofOperator reads @@hasInstance before testing callability. A
custom method receives the RHS as its receiver and the LHS as its argument. -/
def instanceOf (call : Call W) (value ctor : Val) : M W Val := do
  let _ ← requireObj "right-hand side of instanceof" ctor
  let method ← getProp call ctor (.wellKnownSymbol .hasInstance)
  if method == .host "Function.prototype[Symbol.hasInstance]" then
    if
        ←
          (do
              pure (isCallable (← getState) ctor) : M W Bool) then
      ordinaryInstance call value ctor
    else
      pure (.bool false)
  else if method == .null || method == .undef then
    if
        ←
          (do
              pure (isCallable (← getState) ctor) : M W Bool) then
      ordinaryInstance call value ctor
    else
      throwErr .type "right-hand side of instanceof is not callable"
  else
    let result ← call method ctor [value]
    return .bool (← lift (toBoolean result W.hostObject))

/-- The generic flags getter performs observable property reads in ECMAScript order. -/
def regexpFlagOrder : List (String × String) :=
  [("hasIndices", "d"), ("global", "g"), ("ignoreCase", "i"), ("multiline", "m"), ("dotAll", "s"),
    ("unicode", "u"), ("unicodeSets", "v"), ("sticky", "y")]

def regexpFlags (call : Call W) (receiver : Val) : List (String × String) → M W JSString
  | [] => pure ""
  | (key, letter) :: rest => do
    let enabled ← lift (toBoolean (← getProp call receiver (.str key)) W.hostObject)
    let tail ← regexpFlags call receiver rest
    return if enabled then (letter : JSString) ++ tail else tail

/-- %RegExp.prototype% has no matcher slots. Its accessors have special results. -/
def regexpSlot (a : Addr) (data : Option RegExpData) (letter : Option Char) : M W Val :=
  match data, letter with
  | some rx, some c => pure (.bool (rx.flags.contains c))
  | some rx, none => pure (.str rx.pattern)
  | none, _ =>
    if a == regexpProto then pure (if letter.isNone then .str "(?:)" else .undef)
    else throwErr .type "RegExp getter called on an incompatible receiver"

def readRegExp (call : Call W) (getter : RegExpGetter) (receiver : Val) : M W Val := do
  let a ← requireObj "RegExp getter receiver" receiver
  match getter with
  | .source =>
    regexpSlot a (← getObj a).regexp none
  | .flag c =>
    regexpSlot a (← getObj a).regexp (some c)
  | .flags =>
    .str <$> regexpFlags call receiver regexpFlagOrder

/-- Each private name owns a fresh, unreachable null-prototype table. Keys encode
heap receiver identity; the associated descriptor distinguishes writable fields
from methods and accessors. An accessor holds `undefined` for a missing half.
JavaScript reflection only sees the receiver's public properties. -/
def privateSlot (call : Call W) (op : PrivateOp) (table receiver value setter : Val) : M W Val := do
  let table ← requireObj "private name table" table
  let key := PropertyKey.symbol (← requireObj "private member receiver" receiver)
  let present ← lookupProp table key
  match op, present with
  | .get, some (.data v ..) =>
    pure v
  | .get, some (.accessor .undef ..) =>
    throwErr .type "private accessor was defined without a getter"
  | .get, some (.accessor getter ..) =>
    call getter receiver []
  | .set, some (.data _ true ..) =>
    defineOwn table key { value := some value }
    pure value
  | .set, some (.data _ false ..) =>
    throwErr .type "cannot assign to a private method"
  | .set, some (.accessor _ .undef ..) =>
    throwErr .type "private accessor was defined without a setter"
  | .set, some (.accessor _ set ..) => do
    let _ ← call set receiver [value]
    pure value
  | .addField, none | .addMethod, none =>
    defineOwn table key { value := some value, writable := some (op == .addField) }
    pure value
  | .addAccessor, none =>
    defineOwn table key { get := some value, set := some setter }
    pure .undef
  | .addField, some _ | .addMethod, some _ | .addAccessor, some _ =>
    throwErr .type "duplicate private element"
  | .has, present =>
    pure (.bool present.isSome)
  | _, _ =>
    throwErr .type "receiver does not have this private element"

def propertyKeyValue : PropertyKey → Val
  | .str name => .str name
  | .wellKnownSymbol sym => .wellKnownSymbol sym
  | .symbol identity => .symbol identity
  | .registeredSymbol key => .registeredSymbol key

/-- Collect every enumerable own property descriptor before changing the target.
The own-key list is a snapshot; each property's enumerability and value are read
when its key is reached. -/
def collectDefineProperties (call : Call W) (source : Val) : List PropertyKey → M W (List (PropertyKey × Desc))
  | [] => pure []
  | key :: rest => do
    match ← definePropertiesOwnProperty source key with
    | some own =>
      if own.enumerable then do
        let descriptor ← getProp call source (propertyKeyValue key)
        let descriptor ← toDesc call descriptor
        return (key, descriptor) :: (← collectDefineProperties call source rest)
      else
        collectDefineProperties call source rest
    | none => collectDefineProperties call source rest

def defineCollectedProperties (target : Addr) : List (PropertyKey × Desc) → M W Unit
  | [] => pure ()
  | (key, descriptor) :: rest => do
    defineOwn target key descriptor
    defineCollectedProperties target rest

/-- Object.defineProperties converts the full descriptor map before defining
any property. A later definition may throw after earlier definitions have stuck. -/
def objectDefineProperties (call : Call W) (args : List Val) : M W Val := do
  let target ← requireObj "Object.defineProperties target" (args.getD 0 .undef)
  let source := args.getD 1 .undef
  let keys ← definePropertiesKeys source
  let descriptors ← collectDefineProperties call source keys
  defineCollectedProperties target descriptors
  pure (args.getD 0 .undef)

def stringSplitLimit : Val → M W Nat
  | .undef => pure (2 ^ 32 - 1)
  | .num value => pure (Num.toUint32 value)
  | _ => unknown "String.prototype.split limit requires a Number or undefined"

/-- The host selects this primitive for the intrinsic method, with no own
String.prototype[Symbol.split]. The inherited lookup can still reach a getter
or a hook installed on the modeled Object.prototype. Read and call the hook
before inspecting the limit; the hook receives its original value. -/
def stringSplit (call : Call W) (receiver separator limit : Val) : M W Val := do
  match receiver, separator with
  | .str text, .str delim =>
    let method ← getProp call separator (.wellKnownSymbol .split)
    if method = .undef ∨ method = .null then
      let max ← stringSplitLimit limit
      let parts := ((text.split delim).take max).map Val.str
      .obj <$> alloc (sparseArrayObject [] parts)
    else
      call method separator [receiver, limit]
  | _, _ => unknown "String.prototype.split requires primitive string receiver and separator"

/-- IsConcatSpreadable reads the hook before falling back to the array brand.
The heap models ordinary objects. Opaque objects may be Proxies or have unmodeled prototypes. -/
def concatSpreadable (call : Call W) : Val → M W Val
  | .obj a => do
    let hook ← getProp call (.obj a) (.wellKnownSymbol .isConcatSpreadable)
    if hook == .undef then arrayIsArray (.obj a)
    else return .bool (← lift (toBoolean hook W.hostObject))
  | .host _ | .error .. => unknown "unrepresented object in Array.concat spreadability"
  | _ => pure (.bool false)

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
    let o ← getObj a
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
  | .sortNumericTuples => sortNumericTuples (arg 0) (arg 1)
  | .replayArraySort property keys order => replayArraySort property keys order (arg 0) (arg 1)
  | .sparseArray holes =>
    .obj <$> alloc (sparseArrayObject holes args)
  | .mapValues => mapValues (arg 0)
  | .mapIteratorNext => mapIteratorNext (arg 0)
  | .allocatePromise => .obj <$> alloc (Promise.pendingObject promiseProto)
  | .isPromise => do
    match arg 0 with
    | .obj promise => pure (.bool (← getObj promise).promise.isSome)
    | .host _ => unknown "Promise brand of opaque host value"
    | _ => pure (.bool false)
  | .settlePromise reject => do
    let .obj promise := arg 0 | unknown "settlement requires a modeled Promise"
    let value := arg 1
    let obj ← getObj promise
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
            (match (← getObj a).proto with
            | some p => prototypeValue p
            | none => .null)
    | _ =>
      unknown "the prototype of a primitive or a host value"
  | .getOwnPropertyDescriptor => getOwnPropertyDescriptor (arg 0) (arg 1)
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

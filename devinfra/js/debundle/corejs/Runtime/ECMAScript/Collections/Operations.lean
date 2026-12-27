module

public import CoreJS.Runtime.ECMAScript.Error.Calls
public import CoreJS.Runtime.ECMAScript.Array.Snapshot
public import CoreJS.Runtime.ECMAScript.String.Iterator

@[expose] public section

/-! Modeled Map and Set operations and collection construction. -/

namespace CoreJS

variable {W : World}

/-- An empty intrinsic collection has no own properties. Maps and Sets
carry their entries in private slots. WeakMap entries remain opaque. -/
def collectionObject (k : CollectionKind) : Obj :=
  { proto := some (collectionProto k), props := [],
    kind := match k with
      | .set => .set []
      | .map => .map []
      | .weakSet => .weakSet []
      | .weakMap => .ordinary }

def canonicalCollectionKey : Primitive → Primitive
  | .num n => .num (if n == 0 then 0 else n)
  | key => key

/-- [Set.prototype.add](https://tc39.es/ecma262/#sec-set.prototype.add)
and [Map.prototype.set](https://tc39.es/ecma262/#sec-map.prototype.set)
canonicalize -0 before storing it. Object keys are never coerced. -/
def SetKey.ofVal? : Val → Option SetKey
  | .obj address => some (.obj address)
  | value => value.primitive?.map fun key => .prim (canonicalCollectionKey key)

def SetKey.sameValueZero : SetKey → SetKey → Bool
  | .prim a, .prim b => a.sameValueZero b
  | .obj a, .obj b => a == b
  | _, _ => false

theorem SetKey.object_identity (a b : Addr) :
    SetKey.sameValueZero (.obj a) (.obj b) = true ↔ a = b := by
  simp [SetKey.sameValueZero]

/-- A diagnostic's kind and message cannot stand in for a JS object identity. -/
theorem SetKey.engineError_unrepresented (kind : ErrorKind) (message : String) :
    SetKey.ofVal? (.error kind message) = none := rfl

def readSet : Val → M W (List SetKey)
  | .obj address => do
    let some entries := (← getNonProxyObj address).setData | Error.raiseType "incompatible Set receiver"
    pure entries
  | .host name => unknown s!"cannot determine the Set brand of host value {name}"
  | _ => Error.raiseType "incompatible Set receiver"

def setAdd (receiver value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let entries ← readSet (.obj address)
    match SetKey.ofVal? value with
    | some key =>
      if entries.any (·.sameValueZero key) then
        pure (.obj address)
      else
        writeObj address fun o => {o with kind := .set (entries ++ [key])}
        pure (.obj address)
    | none => unknown "Set.add requires a represented key"
  | .host name => unknown s!"cannot determine the Set brand of host value {name}"
  | _ => Error.raiseType "incompatible Set receiver"

def setHas (receiver value : Val) : M W Val := do
  let entries ← readSet receiver
  let some key := SetKey.ofVal? value | unknown "Set.has requires a represented key"
  pure (.bool (entries.any (·.sameValueZero key)))

def setSize (receiver : Val) : M W Val := do
  let entries ← readSet receiver
  pure (.num (Float.ofNat entries.length))

def readMap : Val → M W (List (SetKey × Val))
  | .obj address => do
    let some entries := (← getNonProxyObj address).mapData | Error.raiseType "incompatible Map receiver"
    pure entries
  | .host name => unknown s!"cannot determine the Map brand of host value {name}"
  | _ => Error.raiseType "incompatible Map receiver"

def mapHas (receiver key : Val) : M W Val := do
  let entries ← readMap receiver
  let some key := SetKey.ofVal? key | unknown "Map.has requires a represented key"
  pure (.bool (entries.any (fun entry => key.sameValueZero entry.1)))

/-- `Map.prototype.values` uses [CreateMapIterator](https://tc39.es/ecma262/#sec-createmapiterator)
with the value iteration kind. This model does not yet create key or entry iterators. -/
def mapValues (receiver : Val) : M W Val := do
  let _ ← readMap receiver
  let .obj source := receiver | unknown "Map.values requires a modeled receiver"
  let iterator ← alloc { proto := some mapIteratorProto, props := [], kind := .mapValueCursor ⟨.map, some source, 0⟩ }
  pure (.obj iterator)

def iteratorResult (value : Val) (done : Bool) : M W Val := do
  let result ← alloc { proto := some objectProto, props := [
    ("value", .data value true true true), ("done", .data (.bool done) true true true)] }
  pure (.obj result)

/-- [Array.prototype.values](https://tc39.es/ecma262/#sec-array.prototype.values)
applies [ToObject](https://tc39.es/ecma262/#sec-toobject) to its receiver.
Both saved calls and implicit iteration model only existing heap objects.
Boxing a primitive is unsupported, not a catchable type error. -/
def arrayValuesSource : Val → M W Addr
  | .obj source => pure source
  | _ => unknown "Array.prototype.values requires a modeled receiver"

/-- CreateArrayIterator for a saved Array.prototype.values. The source is
live: reading or snapshotting elements here would miss later mutations. -/
def arrayValues (receiver : Val) : M W Val := do
  let source ← arrayValuesSource receiver
  let iterator ← alloc { proto := some arrayIteratorProto, props := [], kind := .mapValueCursor ⟨.array, some source, 0⟩ }
  pure (.obj iterator)

/-- Only answer array steps with an own length and an own data element.
A hole can read a prototype getter, and an accessor can reenter the iterator. -/
def valueAtCursor (brand : ValueIteratorBrand) (source : Addr) (index : Nat) : M W (Option Val) := do
  match brand with
  | .map =>
    let entries ← readMap (.obj source)
    return entries[index]?.map Prod.snd
  | .array =>
    let obj ← getNonProxyObj source
    let some (.data (.num length) ..) := obj.props.lookup (.str "length")
      | unknown "Array iterator needs a numeric length"
    if !obj.array then return ← unknown "Array iterator needs an array"
    if !(Float.ofNat (index + 1) ≤ length) then return none
    let some (.data value ..) := obj.props.lookup (.str (toString index))
      | unknown "Array iterator needs an own data element"
    return some value

/-- Resume a value iterator. Exhaustion permanently drops the source. -/
def valueIteratorNext (brand : ValueIteratorBrand) (receiver : Val) : M W Val := do
  let .obj a := receiver | Error.raiseType "incompatible iterator receiver"
  let obj ← getNonProxyObj a
  let some cursor := obj.mapValueCursor | Error.raiseType "incompatible iterator receiver"
  if cursor.brand ≠ brand then return ← Error.raiseType "incompatible iterator receiver"
  let some source := cursor.source | iteratorResult .undef true
  match ← valueAtCursor brand source cursor.index with
  | some value =>
    modifyObj a (Obj.withMapValueCursor {cursor with index := cursor.index + 1})
    iteratorResult value false
  | none =>
    modifyObj a (Obj.withMapValueCursor {cursor with source := none})
    iteratorResult .undef true

def mapGet (receiver key : Val) : M W Val := do
  let entries ← readMap receiver
  let some key := SetKey.ofVal? key | unknown "Map.get requires a represented key"
  return match entries.find? (fun entry => key.sameValueZero entry.1) with
    | some (_, value) => value
    | none => .undef

/-- Map insertion replaces the value of an existing SameValueZero key in place. -/
def insertMapEntry (key : SetKey) (value : α) : List (SetKey × α) → List (SetKey × α)
  | [] => [(key, value)]
  | (oldKey, oldValue) :: rest =>
    if key.sameValueZero oldKey then (oldKey, value) :: rest
    else (oldKey, oldValue) :: insertMapEntry key value rest

def mapSet (receiver key value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let entries ← readMap (.obj address)
    match SetKey.ofVal? key with
    | some k =>
      writeObj address fun o => {o with kind := .map (insertMapEntry k value entries)}
      pure (.obj address)
    | none => unknown "Map.set requires a represented key"
  | .host name => unknown s!"cannot determine the Map brand of host value {name}"
  | _ => Error.raiseType "incompatible Map receiver"

/-- Weak keys can be compared with a supplied address, never retrieved.
Only modeled object keys can be inserted by the supported constructor. -/
def weakSetHas (receiver value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let some keys := (← getNonProxyObj address).weakSetData | Error.raiseType "incompatible WeakSet receiver"
    match value with
    | .obj key => pure (.bool (keys.contains key))
    | .host _ | .error .. => unknown "WeakSet.has requires a represented key"
    | _ => pure (.bool false)
  | .host _ => unknown "cannot determine the WeakSet brand of a host value"
  | _ => Error.raiseType "incompatible WeakSet receiver"

/-- [WeakSet.prototype.add](https://tc39.es/ecma262/#sec-weakset.prototype.add) checks the brand,
then [CanBeHeldWeakly](https://tc39.es/ecma262/#sec-canbeheldweakly). Symbols that can be held
weakly are not modeled keys. -/
def weakSetAdd (receiver value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let some keys := (← getNonProxyObj address).weakSetData | Error.raiseType "incompatible WeakSet receiver"
    match value with
    | .obj key =>
      if keys.contains key then pure receiver
      else do
        writeObj address fun o => {o with kind := .weakSet (keys ++ [key])}
        pure receiver
    | .symbol (.registered _) => Error.raiseType "invalid value used in weak set"
    | .host _ | .error .. | .symbol _ => unknown "WeakSet.add requires a represented key"
    | _ => Error.raiseType "invalid value used in weak set"
  | .host _ => unknown "cannot determine the WeakSet brand of a host value"
  | _ => Error.raiseType "incompatible WeakSet receiver"

/-- Synchronous methods of the modeled collections, identified by the function
value read from the heap, independent of the property used to reach it. -/
inductive CollectionCall where
  | setAdd | setHas | setSize | mapHas | mapGet | mapSet | weakSetHas | weakSetAdd

/-- Opaque host receivers and unrepresented Set additions go to the world.
The operations themselves check collection brands and supported keys. -/
def CollectionCall.local? (name : HostIdentity) (receiver : Val) (args : List Val) : Option CollectionCall := do
  if receiver matches .host _ then none
  else
    match name with
    | (.intrinsic ⟨"%Set.prototype.add%"⟩) =>
      guard (SetKey.ofVal? (args.headD .undef)).isSome
      return .setAdd
    | (.intrinsic ⟨"%Set.prototype.has%"⟩) => return .setHas
    | .intrinsic ⟨"get %Set.prototype.size%"⟩ => return .setSize
    | (.intrinsic ⟨"%Map.prototype.has%"⟩) => return .mapHas
    | (.intrinsic ⟨"%Map.prototype.get%"⟩) => return .mapGet
    | (.intrinsic ⟨"%Map.prototype.set%"⟩) => return .mapSet
    | (.intrinsic ⟨"%WeakSet.prototype.has%"⟩) => return .weakSetHas
    | (.intrinsic ⟨"%WeakSet.prototype.add%"⟩) => return .weakSetAdd
    | _ => none

def CollectionCall.run (op : CollectionCall) (receiver : Val) (args : List Val) : M W Val :=
  match op with
  | .setAdd => CoreJS.setAdd receiver (args.headD .undef)
  | .setHas => CoreJS.setHas receiver (args.headD .undef)
  | .setSize => CoreJS.setSize receiver
  | .mapHas => CoreJS.mapHas receiver (args.headD .undef)
  | .mapGet => CoreJS.mapGet receiver (args.headD .undef)
  | .mapSet => CoreJS.mapSet receiver (args.headD .undef) (args[1]?.getD .undef)
  | .weakSetHas => CoreJS.weakSetHas receiver (args.headD .undef)
  | .weakSetAdd => CoreJS.weakSetAdd receiver (args.headD .undef)

/-- A nullish input skips the adder lookup. Otherwise validate it before reading the iterable. -/
def guardCollectionInput (kind : CollectionKind) (method : String) (iterable : Val)
    (empty : α) (read : M W α) : M W α := do
  if isNullish iterable then return empty
  let prototype ← getNonProxyObj (collectionProto kind)
  let path := s!"{kind.global}.prototype.{method}"
  let intrinsic := match prototype.props.lookup (.str method) with
    | some (.data (.host name) ..) => name == IntrinsicName.ofPath path
    | _ => false
  if intrinsic then read else unknown s!"{kind.global} constructor requires the intrinsic {path}"

/-- The native Set adder always accepts a string. Map and weak collections
can reject it and require [IteratorClose](https://tc39.es/ecma262/#sec-iteratorclose). -/
def primitiveSetInput (iterable : Val) : M W (List Primitive) := do
  if let .str text := iterable then
    return (← readStringIterator text).map Primitive.str
  readDenseArray Val.primitive? (UInt32.size - 1) "Set requires a dense array of primitive data" iterable

/-- With a non-nullish iterable, the [Set constructor](https://tc39.es/ecma262/#sec-set-iterable) checks
`add` before acquiring the iterator. The snapshot is valid only when each
insertion uses the native implementation. -/
def primitiveSetEntries (iterable : Val) : M W (List Primitive) :=
  guardCollectionInput .set "add" iterable [] do
    let values ← primitiveSetInput iterable
    let reversed := values.foldl (init := []) fun (entries : List Primitive) value =>
      if entries.any (·.sameValueZero value) then entries
      else canonicalCollectionKey value :: entries
    pure reversed.reverse

def constructPrimitiveSet (iterable : Val) : M W Val := do
  let entries ← primitiveSetEntries iterable
  .obj <$> alloc { collectionObject .set with kind := .set (entries.map SetKey.prim) }

/-! [AddEntriesFromIterable](https://tc39.es/ecma262/#sec-add-entries-from-iterable)
reads each entry with `Get(entry, "0")` and then `Get(entry, "1")`. The supported
path resolves data properties (including inherited ones) and missing properties;
an accessor or proxy stops as unknown because this constructor has no effectful
`Call` available for invoking a getter. Non-object entries also stop as unknown:
their TypeError path performs `IteratorClose`, whose `return` lookup is not modeled. -/
def readMapEntryProperty (address : Addr) (key : String) : M W Val := do
  match ← lookupProp address (.str key) with
  | none => pure .undef
  | some (.data value ..) => pure value
  | some (.accessor ..) => unknown "Map entry Get requires an effectful accessor call"
  | some (.named ..) => unknown "Map entry Get reaches a named binding"
  | some .unobserved => unknown "unobserved own property"

def readMapPair (entry : Val) : M W (SetKey × Val) := do
  let address ← match entry with
    | .obj address => pure address
    | .host _ | .error .. => unknown "Map entry object identity is unsupported"
    | _ => unknown "Map entry rejection may invoke the outer iterator's return method"
  let key ← readMapEntryProperty address "0"
  let value ← readMapEntryProperty address "1"
  let some represented := SetKey.ofVal? key | unknown "Map entries require represented keys"
  pure (represented, value)

def mapEntries (iterable : Val) : M W (List (SetKey × Val)) :=
  guardCollectionInput .map "set" iterable [] do
    let entries ← readDenseArrayWith readMapPair (UInt32.size - 1)
      "Map requires a dense array of pair entries" iterable
    pure (entries.foldl (init := []) fun map (key, value) => insertMapEntry key value map)

def constructMap (iterable : Val) : M W Val := do
  let entries ← mapEntries iterable
  .obj <$> alloc { collectionObject .map with kind := .map entries }

/-- The native adder cannot run user code on supported keys. Other keys
may require IteratorClose or unmodeled host/symbol identity. The bound is
the maximum ECMAScript Array length. -/
def weakSetKeys (iterable : Val) : M W (List Addr) :=
  guardCollectionInput .weakSet "add" iterable [] do
    readDenseArray (fun | .obj a => some a | _ => none) (UInt32.size - 1)
      "WeakSet requires a dense array of modeled object keys" iterable

/-- The only observation is membership, so repeated addresses need no
deduplication pass. No operation returns an address from this slot. -/
def constructWeakSet (iterable : Val) : M W Val := do
  let keys ← weakSetKeys iterable
  .obj <$> alloc { collectionObject .weakSet with kind := .weakSet keys }

def checkEmptyWeakMapInput (iterable : Val) : M W Unit :=
  guardCollectionInput .weakMap "set" iterable () do
    discard (readDenseArray Val.primitive? 0 "WeakMap requires an empty Array iterable" iterable)

def constructEmptyWeakMap (iterable : Val) : M W Val := do
  checkEmptyWeakMapInput iterable
  .obj <$> alloc (collectionObject .weakMap)

end CoreJS

end

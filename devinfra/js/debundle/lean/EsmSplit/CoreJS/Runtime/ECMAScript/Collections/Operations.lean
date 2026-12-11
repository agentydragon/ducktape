module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Snapshot

@[expose] public section

/-! Modeled Map and Set operations and collection construction. -/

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
    let some entries := (← getNonProxyObj address).setData | throwErr .type "incompatible Set receiver"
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
    let some entries := (← getNonProxyObj address).mapData | throwErr .type "incompatible Map receiver"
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
  let obj ← getNonProxyObj a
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

/-- A nullish input skips the adder lookup. Otherwise validate it before reading the iterable. -/
def guardCollectionInput (kind : CollectionKind) (method : String) (iterable : Val)
    (empty : α) (read : M W α) : M W α := do
  if isNullish iterable then return empty
  let prototype ← getNonProxyObj (collectionProto kind)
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

end CoreJS

end

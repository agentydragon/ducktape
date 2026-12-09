module

public import EsmSplit.CoreJS.Number
public import EsmSplit.CoreJS.Realm
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Operations
public import EsmSplit.CoreJS.Runtime.ECMAScript.Symbol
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

/-- SetIntegrityLevel(frozen) retains the value or accessor functions and the
enumerable flag of each own property. -/
def Property.freeze : Property → Property
  | .data v _ enumerable _ => .data v false enumerable false
  | .accessor g s enumerable _ => .accessor g s enumerable false
  | .named name _ enumerable _ => .named name false enumerable false

def Obj.freeze (o : Obj) : Obj :=
  {o with frozen := true, props := o.props.map fun (key, p) => (key, p.freeze)}

theorem Obj.withWrite_freeze (o : Obj) : Obj.withWrite Obj.freeze o = o.freeze := by
  have same (p : Property) : p.freeze.enumerable = p.enumerable := by cases p <;> rfl
  have shape : o.freeze.forInShape = o.forInShape := by
    simp [Obj.freeze, Obj.forInShape, List.map_map, Function.comp_def, same]
  unfold Obj.withWrite
  cases h : o.forInRevision with
  | none => rfl
  | some revision =>
    have proto : o.freeze.proto = o.proto := rfl
    simp only [proto, shape, bne_self_eq_false, Bool.false_or, Bool.false_eq_true, ↓reduceIte]
    cases o
    simp_all [Obj.freeze]

/-- Ordinary modeled objects keep their address. A primitive is already
frozen. Opaque objects may be proxies and stay on the host-call route. -/
def objectFreeze (arg : Val) : M W Val := do
  match arg with
  | .obj a =>
    if ((← getObj a).integerView.any (·.length != 0)) then
      unknown "freezing a nonempty typed array"
    writeObj a Obj.freeze
    pure arg
  | .host _ | .error .. => unknown "Object.freeze requires the opaque object's internal methods"
  | _ => pure arg

/-- The object a value is, for a standard function that takes one. -/
def requireObj (what : String) : Val → M W Addr
  | .obj a => pure a
  | .error .. => unknown "an engine error is inspected"
  | .host name => unknown s!"host value {name} is inspected"
  | _ => throwErr .type s!"{what} is not an object"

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

/-- An ECMAScript array-index property name: canonical decimal spelling, excluding `2^32 - 1`. -/
def arrayIndex? (key : String) : Option Nat := do
  let index ← key.toNat?
  if index < 4294967295 ∧ toString index = key then
    some index
  else
    none

/-- Own keys in order: array indices numerically, other strings in insertion order, then symbols. -/
def ownPropertyKeys (props : List (PropertyKey × Property)) : List PropertyKey :=
  let indexed : List (Nat × PropertyKey) :=
    props.filterMap fun (key, _) => (key.string? >>= arrayIndex?).map (·, key)
  (indexed.mergeSort fun a b => decide (a.1 ≤ b.1)).map (·.2) ++
    props.filterMap
      (fun (key, _) =>
        if key.string?.any (fun name => (arrayIndex? name).isNone) then some key else none) ++
    props.filterMap fun (key, _) => if key.string?.isNone then some key else none

def Obj.orderedOwnKeys (o : Obj) : List PropertyKey :=
  let ordinary := ownPropertyKeys o.props
  match o.integerView with
  | some view => (List.range view.length).map (fun i => .str (toString i)) ++ ordinary
  | none => ordinary

inductive OwnKeyKind where
  | all | names | symbols

def OwnKeyKind.ofIntrinsic? : String → Option OwnKeyKind
  | IntrinsicName.reflectOwnKeys => some .all
  | IntrinsicName.objectGetOwnPropertyNames => some .names
  | IntrinsicName.objectGetOwnPropertySymbols => some .symbols
  | _ => none

def OwnKeyKind.value (kind : OwnKeyKind) (key : PropertyKey) : Option Val :=
  match key with
  | .str name => if kind matches .symbols then none else some (.str name)
  | symbol => if kind matches .names then none else symbol.symbolValue?

def OwnKeyKind.values (kind : OwnKeyKind) (object : Obj) : List Val :=
  -- For the symbol suffix, indexes do not affect the answer. In particular,
  -- no synthetic typed-array indexes need to be materialized.
  let keys := if kind matches .symbols then object.props.map Prod.fst else object.orderedOwnKeys
  keys.filterMap kind.value

/-- Reflect.ownKeys requires an object. The two Object methods instead box
primitives, of which only strings have own keys. -/
def reflectedOwnKeys (kind : OwnKeyKind) (target : Val) : M W Val :=
  match target with
  | .obj a => do
    let o ← getObj a
    constructArray (kind.values o)
  | .host _ | .error .. => unknown "own-key reflection requires the opaque object's internal methods"
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | primitive =>
    match kind, primitive with
    | .all, _ => throwErr .type "Reflect.ownKeys requires an object"
    | .names, .str string =>
      constructArray (((List.range string.length).map fun i => .str (toString i)) ++ [.str "length"])
    | _, _ => constructArray []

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

/-! ## Properties -/

def setOwn (props : List (PropertyKey × Property)) (k : PropertyKey) (p : Property) :
    List (PropertyKey × Property) :=
  if props.any (·.1 == k) then props.map fun (k', p') => if k' == k then (k', p) else (k', p')
  else props ++ [(k, p)]

/-- CanonicalNumericIndexString, with `some none` for an invalid integer
index. Such a key never falls through a view to its prototype. -/
def integerIndex (key : PropertyKey) : Option (Option Nat) := do
  let name ← key.string?
  if name == "-0" then return none
  let n := Num.ofString name
  guard (Num.toString n == name)
  if n.isNaN || n.isInf || n < 0 || n > 9007199254740991 then return none
  let i := n.toUInt64.toNat
  return if Float.ofNat i == n then some i else none

/-- A terminal lookup result, including a missing integer-indexed property. -/
def propertyAt (s : State W) (o : Obj) (key : PropertyKey) : Option (Option Property) :=
  match o.props.lookup key with
  | some p => some (some p)
  | none =>
    match o.integerView, integerIndex key with
    | some view, some index =>
      some (index.filter (· < view.length) |>.map fun i =>
        .data (.num (W.integerElement view.backing i s.world.state)) true true true)
    | _, _ => none

def findOnPrototype (s : State W) (test : Addr → Obj → Option α) : Nat → Addr → Option α
  | 0, _ => none
  | steps + 1, a =>
    match s.objAt a with
    | none => none
    | some o =>
      match test a o with
      | some result => some result
      | none => o.proto.bind (findOnPrototype s test steps)

/-- The first property named `k` on `a` and its prototypes. `steps` bounds the walk: a chain has no cycle, so the count of objects is enough. -/
def findProp (s : State W) : Nat → Addr → PropertyKey → Option Property
  | 0, _, _ => none
  | steps + 1, a, k =>
    match s.objAt a with
    | none => none
    | some o =>
      match propertyAt s o k with
      | some p => p
      | none => o.proto.bind fun parent => findProp s steps parent k

def State.objectCount (s : State W) : Nat :=
  s.heap.foldl (· + ·.size) 0

/-- Stop descriptor and presence operations when their lookup encounters a proxy.
An earlier ordinary descriptor, including an absent integer-indexed slot, ends the walk. -/
def proxyLookupStep (s : State W) (k : PropertyKey) (_ : Addr) (o : Obj) : Option (Option ProxySlots) :=
  match o.proxy with
  | some proxy => some (some proxy)
  | none => (propertyAt s o k).map (fun _ => none)

def proxyLookup (s : State W) (a : Addr) (k : PropertyKey) : Option ProxySlots :=
  (findOnPrototype s (proxyLookupStep s k) s.objectCount a).join

def inspectProxyLookup (a : Addr) (key : PropertyKey) : M W (Option ProxySlots) :=
  fun s => .ok (proxyLookup s a key) s

def State.proxyOf (s : State W) (v : Val) : Option ProxySlots :=
  match v with
  | .obj a => (s.objAt a).bind (·.proxy)
  | _ => none

def inspectProxy (value : Val) : M W (Option ProxySlots) :=
  fun s => .ok (s.proxyOf value) s

def hostConstructorLookupStep (s : State W) (key : PropertyKey) (addr : Addr) (object : Obj) : Option Bool :=
  match propertyAt s object key with
  | some _ => some false
  | none =>
    if addr == objectConstructorLink && object.proto == some functionProto then some true else none

/-- A prior own property ends the walk. An unmodeled inherited property
on the host constructor is never mistaken for an absent property. -/
def hostConstructorLookup (s : State W) (a : Addr) (key : PropertyKey) : Bool :=
  (findOnPrototype s (hostConstructorLookupStep s key) s.objectCount a).getD false

def lookupProp (a : Addr) (k : PropertyKey) : M W (Option Property) := fun s =>
  match proxyLookup s a k with
  | some _ => unknown "unsupported Proxy property operation" s
  | none =>
    if hostConstructorLookup s a k then unknown "property lookup reaches the host Object constructor" s
    else .ok (findProp s s.objectCount a k) s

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

/-- Preserve symbol identities. Other supported keys use `ToString`. -/
def toKey (k : Val) : M W PropertyKey :=
  lift
    (match k with
    | .wellKnownSymbol sym => .ok (.wellKnownSymbol sym)
    | .symbol identity => .ok (.symbol identity)
    | .registeredSymbol key => .ok (.registeredSymbol key)
    | k => do
      match (← toStr k).toString? with
      | some name => .ok (.str name)
      | none => .error (.unknown "a property key contains an isolated UTF-16 surrogate"))

/-- The fields a property descriptor may have. -/
structure Desc where
  value : Option Val := none
  writable : Option Bool := none
  get : Option Val := none
  set : Option Val := none
  enumerable : Option Bool := none
  configurable : Option Bool := none

/-- `ValidateAndApplyPropertyDescriptor` on an extensible object: the property after the definition, or `none` if it is refused. -/
def applyDesc (current : Option Property) (d : Desc) : Except Abort (Option Property) := do
  let isAccessor := d.get.isSome || d.set.isSome
  let isData := d.value.isSome || d.writable.isSome
  let differs (wanted : Option Val) (have_ : Val) : Except Abort Bool :=
    match wanted with
    | some v => (!·) <$> sameValue v have_
    | none => pure false
  match current with
  | none =>
    pure <|
        some <|
        if isAccessor then
          .accessor (d.get.getD .undef) (d.set.getD .undef) (d.enumerable.getD false)
            (d.configurable.getD false)
        else
          .data (d.value.getD .undef) (d.writable.getD false) (d.enumerable.getD false)
            (d.configurable.getD false)
  | some cur =>
    let e := d.enumerable.getD cur.enumerable
    let c := d.configurable.getD cur.configurable
    if !cur.configurable && (d.configurable == some true || e != cur.enumerable) then
      pure none
    else
      match cur with
      | .data v w _ _ =>
        if isAccessor then
          pure
              (if cur.configurable then some (.accessor (d.get.getD .undef) (d.set.getD .undef) e c)
              else none)
        else
          let changed := some (.data (d.value.getD v) (d.writable.getD w) e c)
          if cur.configurable || w then
            pure changed
          else if d.writable == some true then
            pure none
          else if ← differs d.value v then
            pure none
          else
            pure changed
      | .accessor g st _ _ =>
        if isData then
          pure
              (if cur.configurable then
                some (.data (d.value.getD .undef) (d.writable.getD false) e c)
              else none)
        else
          let changed := some (.accessor (d.get.getD g) (d.set.getD st) e c)
          if cur.configurable then
            pure changed
          else if ← differs d.get g then
            pure none
          else if ← differs d.set st then
            pure none
          else
            pure changed
      | .named key w _ _ =>
        if isAccessor then
          pure
              (if cur.configurable then some (.accessor (d.get.getD .undef) (d.set.getD .undef) e c)
              else none)
        else if !cur.configurable && !w && d.writable == some true then
          pure none
        else if !cur.configurable && !w && d.value.isSome then
          throw (.unknown "a value is compared with a fixed display name")
        else
          pure <|
              some <|
              match d.value with
              | some v => .data v (d.writable.getD w) e c
              | none => .named key (d.writable.getD w) e c

/-- An existing index can be redefined in place. A new index below length
fills a hole without changing length. An index at or above a writable length
grows it to index + 1 without creating properties for the skipped indices. -/
def arrayIndexWrite (o : Obj) (k : PropertyKey) : Option (Option Nat) := do
  let i ← k.string? >>= arrayIndex?
  let .data (.num n) writable false false ← o.props.lookup (.str "length") | none
  let len := (Num.truncInt n).toNat
  if n != Float.ofNat len || len > 4294967295 then
    none
  else if i < len then
    some none
  else if writable && (o.props.lookup k).isNone then
    some (some (i + 1))
  else
    none

/-- Only a successful index write beyond the previous last element grows length. -/
def defineOwnProps (growth : Option Nat) (o : Obj) (k : PropertyKey) (p : Property) :
    List (PropertyKey × Property) :=
  let props := setOwn o.props k p
  match growth with
  | some len => setOwn props (.str "length") (.data (.num (Float.ofNat len)) true false false)
  | none => props

/-- Only an array-index write can grow the length. Ordinary named and symbol
properties use the same descriptor rules as other objects. -/
def ownIndexWrite (o : Obj) (k : PropertyKey) : Option (Option Nat) :=
  if o.integerView.isSome && (integerIndex k).isSome then none
  else if o.array && !o.frozen && (k.string?.bind arrayIndex?).isSome then arrayIndexWrite o k
  else some none

/-- `DefinePropertyOrThrow` on the object at `a`. -/
def defineOwn (a : Addr) (k : PropertyKey) (d : Desc) : M W Unit := do
  let original ← getObj a
  if original.frozen && (original.props.lookup k).isNone then
    throwErr .type "cannot add property to a frozen object"
  else if original.array && k == .str "length" && d.value.isSome then
    unknown "array length value is changed"
  else
    if (ownIndexWrite original k).isNone then
      unknown "unsupported array or typed-array property definition"
    else
      match ← lift (applyDesc (original.props.lookup k) d) with
      | some p =>
        writeObj a fun o =>
            { o with props := defineOwnProps ((ownIndexWrite original k).getD none) o k p }
      | none =>
        throwErr .type s!"cannot redefine property: {k}"

/-- `CreateDataPropertyOrThrow`. -/
def createData (a : Addr) (k : PropertyKey) (v : Val) : M W Unit :=
  defineOwn a k
    { value := some v, writable := some true, enumerable := some true, configurable := some true }

/-- What a call does: the callee, `this`, the arguments. The operations below take it as a parameter. -/
abbrev Call (W : World) :=
  Val → Val → List Val → M W Val

/-- String own properties are `length` and canonical indices into its UTF-16 code units.
An indexed property exists even when its value is an isolated surrogate. -/
def stringOwn (s : JSString) : PropertyKey → Option (Except Abort Val)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => none
  | .str k =>
    if k == "length" then some (.ok (.num (Float.ofNat s.length)))
    else do
      let i ← k.toNat?.filter (toString · == k)
      return .ok (.str (← s.unitAt? i))

/-- Look up the property once; an inherited getter receives the original base. -/
abbrev getOrdinaryFromWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (a : Addr) (base : Val) (k : PropertyKey) : m Val := do
  match ← sync (lookupProp a k) with
  | none =>
    pure .undef
  | some (.data v ..) =>
    pure v
  | some (.accessor .undef ..) =>
    pure .undef
  | some (.accessor getter ..) =>
    call getter base []
  | some (.named key ..) =>
    return .str ((← sync getState).display.render key)

def PropertyKey.val : PropertyKey → Val
  | .str name => .str name
  | .wellKnownSymbol sym => .wellKnownSymbol sym
  | .symbol address => .symbol address
  | .registeredSymbol name => .registeredSymbol name

def checkProxyGetInvariant (found : Option Property) (result : Val) : Except Abort Bool :=
  match found with
  | some (.data value false _ false) => sameValue result value
  | some (.named _ false _ false) => .error (.unknown "unsupported Proxy get trap for a fixed name")
  | some (.accessor .undef _ _ false) => .ok (result == .undef)
  | _ => .ok true

/-- A trap cannot misreport a non-configurable property with a fixed value.
Read the descriptor after the trap has run. -/
def proxyCheckGet (target : Addr) (key : PropertyKey) (result : Val) : M W Val := do
  let object ← getObj target
  if object.integerView.isSome then
    unknown "unsupported Proxy get trap for an integer-indexed target"
  else
    let allowed ← lift (checkProxyGetInvariant (object.props.lookup key) result)
    if allowed then pure result else throwErr .type "Proxy get violates target property invariants"

/-- At the first proxy in a property walk, use the trap's handler as its
receiver and keep the original receiver when forwarding the property read. -/
abbrev getFromWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (a : Addr) (receiver : Val) (key : PropertyKey) : m Val := do
  match ← sync (inspectProxyLookup a key) with
  | none => getOrdinaryFromWith sync call a receiver key
  | some proxy =>
    let trap ← getOrdinaryFromWith sync call proxy.handler (.obj proxy.handler) (.str "get")
    match trap with
    | .null | .undef => getOrdinaryFromWith sync call proxy.target receiver key
    | _ =>
      let result ← call trap (.obj proxy.handler) [.obj proxy.target, key.val, receiver]
      sync (proxyCheckGet proxy.target key result)

/-- Forward an ordinary call when the handler has no apply trap. Other apply
handlers stay outside this model. Descriptor lookup never invokes an accessor
that the model cannot execute. -/
def proxyCallTarget (callee : Val) : M W Val := do
  match ← inspectProxy callee with
  | none => pure callee
  | some proxy =>
    if !proxy.callable then throwErr .type "not a function"
    else
      match ← lookupProp proxy.handler (.str "apply") with
      | none | some (.data .undef ..) | some (.data .null ..) |
        some (.accessor .undef ..) => pure (.obj proxy.target)
      | _ => unknown "unsupported Proxy apply trap"

/-- State-only instantiation of the shared read rule. -/
def getFrom (call : Call W) (a : Addr) (base : Val) (k : PropertyKey) : M W Val :=
  getFromWith (fun x => x) call a base k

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

/-- The world's name for a value. An object the world has not been handed before goes on the end of its list. -/
def toW (v : Val) : M W WVal :=
  match v with
  | .obj a => fun s =>
    match s.world.handed.findIdx? (· == a) with
    | some k => .ok (.handle k) s
    | none =>
      .ok (.handle s.world.handed.size)
        { s with world := { s.world with handed := s.world.handed.push a } }
  | .error kind msg => pure (.error kind msg)
  | .host name => pure (.host name)
  | .undef => pure (.prim .undef)
  | .null => pure (.prim .null)
  | .bool b => pure (.prim (.bool b))
  | .num n => pure (.prim (.num n))
  | .str x => pure (.prim (.str x))
  | .wellKnownSymbol sym => unknown s!"{sym.description} crosses the opaque host boundary"
  | .symbol _ => unknown "a fresh symbol crosses the opaque host boundary"
  | .registeredSymbol _ => unknown "a registered symbol crosses the opaque host boundary"

/-- The value the world names. -/
def fromW : WVal → M W Val
  | .prim p => pure p.val
  | .wellKnownSymbol sym => pure (.wellKnownSymbol sym)
  | .handle k => fun s =>
    match s.world.handed[k]? with
    | some a => .ok (.obj a) s
    | none => .unknown (.model "the world names an object it was not handed") s
  | .error kind msg => pure (.error kind msg)
  | .host name => pure (.host name)

/-- A direct observation takes precedence. Only a property read can fall
back to a represented value from the world. -/
def World.observeRef (w : World) (ref : HostRef) (state : w.σ) :
    Option ((HostValue ⊕ WVal) × w.σ) :=
  match w.hostRef ref state with
  | some (value, next) => some (.inl value, next)
  | none =>
    match ref with
    | .property owner key => (w.hostGetValue owner key state).map fun (value, next) => (.inr value, next)
    | _ => none

def readHostRef (ref : HostRef) : M W Val := fun s =>
  match W.observeRef ref s.world.state with
  | some (.inl value, state) => .ok value.val { s with world := { s.world with state } }
  | some (.inr value, state) => fromW value { s with world := { s.world with state } }
  | none => .unknown (.unansweredHostRef ref) s

/-- Addresses of the modeled realm constructors, keyed by observed identity. -/
def errorRealmConstructor? : String → Option {a : Addr // a.region = 0}
  | Error.identity => some ⟨chromiumErrorConstructor, rfl⟩
  | DOMException.identity => some ⟨domExceptionConstructor, rfl⟩
  | name => (NativeErrorKind.all.find? (·.identity == name)).map fun k => ⟨nativeErrorConstructor k, rfl⟩

def errorRealmAddr? : Val → Option Addr
  | .host name => (errorRealmConstructor? name).map Subtype.val
  | _ => none

theorem errorRealmAddr?_region {v a} (found : errorRealmAddr? v = some a) : a.region = 0 := by
  cases v <;> try cases found
  case host name =>
    obtain ⟨entry, _, rfl⟩ := Option.map_eq_some_iff.mp found
    exact entry.property

def IntegerViewKind.ofIntrinsicName? : String → Option IntegerViewKind
  | "%Uint8Array%" => some .uint8
  | "%Uint16Array%" => some .uint16
  | "%Int32Array%" => some .int32
  | "%Uint32Array%" => some .uint32
  | _ => none

def integerViewRealmAddr? : Val → Option Addr
  | .host name => (IntegerViewKind.ofIntrinsicName? name).map integerViewConstructor
  | _ => none

def modeledRealmAddr? (value : Val) : Option Addr :=
  if value == .host IntrinsicName.functionPrototypeToString then some functionToString
  else (integerViewRealmAddr? value).orElse fun _ => errorRealmAddr? value

/-- Global bindings and host properties can both name the same realm object.
Raw observations are also used to check host premises and keep their original form. -/
def readObservedRef (ref : HostRef) : M W Val := do
  let value ← readHostRef ref
  if value == .host IntrinsicName.functionPrototypeToString then return .obj functionToString
  return (integerViewRealmAddr? value).elim
    (if W.errorRealm.isSome then (errorRealmAddr? value).elim value .obj else value) .obj

/-- A world observation for `key in host`, available only for explicitly classified identities.
`in` tests presence through the prototype chain without reading a property value. -/
def observeHostIn (name key : String) : M W Val := fun s =>
  if W.hostInObject name then
    match W.hostIn name key s.world.state with
    | some (present, state) => .ok (.bool present) { s with world := { s.world with state } }
    | none => unknown s!"unsupported host in {key} in {name}" s
  else
    unknown s!"unclassified host in {key} in {name}" s

/-- Properties whose observation returns a host value directly. Reads of
modeled intrinsic prototypes validate the handle and return a heap object. -/
def observedHostProperty (owner key : String) : Bool :=
  owner == "window" || owner.startsWith "window." || (owner == IntrinsicName.array && key != "prototype") ||
    (owner == IntrinsicName.object &&
      (key == "defineProperties" || key == "defineProperty" || key == "freeze" || key == "getOwnPropertyDescriptors")) ||
    (owner == IntrinsicName.symbol && (key == "for" || key == "keyFor")) ||
    ((hostNamespaces.lookup (if owner == IntrinsicName.math then "Math" else owner)).getD []).contains key

/-- A well-known symbol read from the intrinsic `Symbol`. One in every realm needs no host
observation. The host answers whether its intrinsic has a newer one. -/
def symbolMember (k : String) : M W Val :=
  match WellKnownSymbol.ofMember? k with
  | some sym =>
    if sym.inEveryRealm then pure (.wellKnownSymbol sym)
    else do
      if (← readHostRef (.property IntrinsicName.symbol k)) == .host sym.description then
        pure (.wellKnownSymbol sym)
      else unknown s!"ambient {sym.description} has an unsupported identity"
  | none => unknown "a property of host value %Symbol%"

/-- Non-writable, non-configurable intrinsic data properties defined by
ECMAScript. Their values are fixed once the intrinsic identity is known. -/
def intrinsicConstant? (owner key : String) : Option HostValue :=
  match owner, key with
  | IntrinsicName.math, "PI" => some (.number 0x400921fb54442d18)
  | "Number", "EPSILON" => some (.number 0x3cb0000000000000)
  | "Number", "MAX_SAFE_INTEGER" => some (.number 0x433fffffffffffff)
  | "Number", "MIN_SAFE_INTEGER" => some (.number 0xc33fffffffffffff)
  | "Number", "MAX_VALUE" => some (.number 0x7fefffffffffffff)
  | "Number", "MIN_VALUE" => some (.number 0x0000000000000001)
  | "Number", "NaN" => some (.number Num.nan.toBits)
  | "Number", "NEGATIVE_INFINITY" => some (.number 0xfff0000000000000)
  | "Number", "POSITIVE_INFINITY" => some (.number 0x7ff0000000000000)
  | _, _ => none

/-- Check that a method observation still agrees with the modeled
Function.prototype after any heap writes. -/
def inheritedFunctionMethodIntact (key name : String) : M W Bool := do
  return match (← getObj functionProto).props.lookup (.str key) with
  | some (.data (.host current) ..) => current == name
  | _ => false

def readInheritedHostMethod (owner key : String) : M W Val := do
  let name := s!"Function.prototype.{key}"
  let observed ← readObservedRef (.property owner key)
  if observed == .host name then
    if ← inheritedFunctionMethodIntact key name then pure observed
    else unknown s!"cannot verify {owner}.{key} after Function.prototype.{key} changed"
  else pure observed

/-- Resolve the observed inherited method only while the heap still has it. -/
def readObjectToString : M W Val := do
  let observed ← readObservedRef (.property IntrinsicName.object "toString")
  if observed == .obj functionToString then
    let current := (← getObj functionProto).props.lookup (.str "toString")
    let intact := current.any fun
      | .data value .. => value == observed
      | _ => false
    if intact then pure observed
    else unknown "cannot verify Object.toString after Function.prototype.toString changed"
  else pure observed

/-- Resolve a constructor's observed prototype to its heap object, which
participates in ordinary prototype reads and writes. -/
def readIntrinsicPrototype (constructor : String) (prototype : Addr) : M W Val := do
  let owner := IntrinsicName.ofPath constructor
  if (← readHostRef (.property owner "prototype")) == .host (IntrinsicName.ofPath s!"{constructor}.prototype") then
    pure (.obj prototype)
  else
    unknown s!"ambient {constructor}.prototype has an unsupported identity"

/-- A member of a global of the host: a function the world answers for, a well-known symbol,
an ECMAScript constant of an intrinsic (`intrinsicConstant?`), or else what the world observes. -/
def hostMember (name k : String) : M W Val :=
  if observedHostProperty name k then readObservedRef (.property name k)
  else
    if name == IntrinsicName.symbol then symbolMember k
    else
      match intrinsicConstant? name k with
      | some value => pure value.val
      | none =>
        if name == IntrinsicName.object && k == "prototype" then
          readIntrinsicPrototype "Object" objectProto
        else if name == IntrinsicName.array && k == "prototype" then
          readIntrinsicPrototype "Array" arrayProto
        else if name == IntrinsicName.function && k == "prototype" then
          readIntrinsicPrototype "Function" functionProto
        else if name == Error.identity && k == "prototype" then
          readIntrinsicPrototype "Error" errorProto
        else if name == IntrinsicName.object && k == "toString" then
          readObjectToString
        else if (k == "apply" && (name == "%Object.assign%" || name == "%String.fromCharCode%")) ||
            (k == "bind" && name == IntrinsicName.objectSetPrototypeOf) then
          readInheritedHostMethod name k
        else readObservedRef (.property name k)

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

/-- The receiver's half of OrdinarySet once the lookup found no setter and no read-only property.
An own writable data property keeps its attributes; a missing one becomes a new own property. -/
def setOnReceiver (receiver : Val) (k : PropertyKey) (v : Val) : M W Unit := do
  match receiver with
  | .obj r =>
    match (← getObj r).props.lookup k with
    | some (.accessor ..) =>
      throwErr .type s!"cannot set property {k}, which is an accessor of the receiver"
    | some (.data _ false ..) | some (.named _ false ..) =>
      throwErr .type s!"cannot assign to read only property {k}"
    | some _ =>
      defineOwn r k { value := some v }
    | none =>
      defineOwn r k
        { value := some v, writable := some true, enumerable := some true,
          configurable := some true }
  | _ =>
    unknown "a property is set on a primitive receiver"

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

/-- OrdinarySet in strict code: look `k` up from `a`. An inherited setter runs with `receiver`
as `this`; otherwise `receiver` gets the property. A plain assignment passes `a` itself. -/
def setFrom (call : Call W) (a : Addr) (receiver : Val) (k : PropertyKey) (v : Val) :
    M W Unit := do
  match ← lookupProp a k with
  | some (.accessor _ .undef ..) =>
    throwErr .type s!"cannot set property {k}, which has only a getter"
  | some (.accessor _ setter ..) =>
    discard (call setter receiver [v])
  | some (.data _ false ..) | some (.named _ false ..) =>
    throwErr .type s!"cannot assign to read only property {k}"
  | _ =>
    setOnReceiver receiver k v

def writeHostProperty (owner key : String) (value : Primitive) : M W Val := fun s =>
  match W.hostSet owner key value s.world.state with
  | some (result, state) => fromWorld { s with world := { s.world with state } } result
  | none => .unknown (.model s!"a property of host value {owner} is written") s

def writeHostHandle (owner key : String) (handle : Nat) (callable : Bool) : M W Val := fun s =>
  match W.hostSetHandle owner key handle callable s.world.state with
  | some (result, state) => fromWorld { s with world := { s.world with state } } result
  | none => unknown s!"an object is written to a property of host value {owner}" s

def setHostProperty (owner key : String) (value : Val) : M W Unit := do
  match value with
  | .obj addr =>
    let callable := (← getObj addr).code.isSome
    match ← toW (.obj addr) with
    | .handle handle => discard (writeHostHandle owner key handle callable)
    | _ => unknown "a modeled object crosses the host property boundary without a handle"
  | value =>
    match value.primitive? with
    | some primitive => discard (writeHostProperty owner key primitive)
    | none => unknown "a nonprimitive value is written to a host property"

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

/-- `delete base[key]` in strict code. -/
def deleteProp (base key : Val) : M W Val := do
  match base with
  | .undef | .null =>
    throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    let o ← getObj a
    if o.integerView.isSome && (integerIndex k).isSome then
      unknown "deleting an integer-indexed property of a typed array"
    else match o.props.lookup k with
    | none =>
      pure (.bool true)
    | some p =>
      if p.configurable then
        writeObj a fun o => { o with props := o.props.filter (·.1 != k) }
        pure (.bool true)
      else
        throwErr .type s!"cannot delete property {k}"
  | .str s =>
    let k ← toKey key
    if (stringOwn s k).isSome then
      throwErr .type s!"cannot delete property {k}"
    else
      pure (.bool true)
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    unknown "a property of a primitive is deleted"
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    unknown s!"a property of host value {name}"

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

inductive PrototypeHit where
  | target | proxy

def prototypeHit (target current : Addr) (object : Obj) : Option PrototypeHit :=
  if object.proxy.isSome then some .proxy
  else if current == target then some .target
  else none

def walkPrototype (target : Addr) (parent : Option Addr) : M W Bool := fun s =>
  match parent.bind (findOnPrototype s (prototypeHit target) s.objectCount) with
  | some .proxy => unknown "unsupported Proxy prototype operation" s
  | some .target => .ok true s
  | none => .ok false s

/-- Test the prototype chain, starting at the instance's parent. -/
def chainContains (target : Addr) (parent : Option Addr) : M W Bool := do
  let _ ← getObj target
  walkPrototype target parent

def setModeledPrototype (target : Addr) (parent : Option Addr) : M W Val := do
  let object ← getObj target
  if object.proto == parent then
    pure (.obj target)
  else if object.frozen then
    throwErr .type "cannot change the prototype of a frozen object"
  else if ← walkPrototype target parent then
    throwErr .type "cyclic __proto__ value"
  else
    writeObj target fun o => { o with proto := parent }
    pure (.obj target)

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

/-- ECMAScript [[OwnPropertyKeys]] for objects represented by CoreJS. -/
def ownKeys : Val → M W (List PropertyKey)
  | .obj a => do
    pure (← getObj a).orderedOwnKeys
  | _ => unknown "the own keys of a value that is not an object of the program"

def ordinaryForIn (o : Obj) : Bool :=
  !o.array && o.code.isNone && o.regexp.isNone && o.integerView.isNone

/-- The own string keys in order, with enumerability retained for inherited shadowing. -/
structure ForInLevel where
  keys : List (String × Bool)
  revision : Nat

def startForInWatch (watch : Bool) (addr : Addr) (o : Obj) : M W Unit :=
  if watch && o.forInRevision.isNone then
    modifyObj addr fun o => { o with forInRevision := some 0 }
  else pure ()

def forInLevels (watch : Bool) : Nat → Addr → M W (List ForInLevel)
  | 0, _ => unknown "for-in prototype chain exceeds the supported depth"
  | n + 1, a => do
    let obj ← getObj a
    if !ordinaryForIn obj then
      unknown "for-in requires an ordinary object and prototype chain"
    else
      startForInWatch watch a obj
      let keys := if watch then
        (ownPropertyKeys obj.props).filterMap fun k => do
          let name ← k.string?
          let property ← obj.props.lookup k
          return (name, property.enumerable)
        else []
      let tail ← match obj.proto with
        | some parent => forInLevels watch n parent
        | none => pure []
      pure (⟨keys, obj.forInRevision.getD 0⟩ :: tail)

def enumerableNames (levels : List ForInLevel) : List String :=
  Id.run do
    let mut visited := []
    let mut names := []
    for level in levels do
      for (name, enumerable) in level.keys do
        unless visited.contains name do
          visited := name :: visited
          if enumerable then
            names := name :: names
    return names.reverse

/-- A private table for the generated loop. Its numeric entries and length are own data. -/
def forInKeyTable (levels : List ForInLevel) : Obj :=
  let names := enumerableNames levels
  { proto := none,
    props :=
      ("length", .data (.num (Float.ofNat names.length)) false false false) ::
        names.zipIdx.map
          (fun (name, index) => (toString index, .data (.str name) false false false)),
    forInSnapshot := levels.map (·.revision) }

def forInBaseLevels (watch : Bool) : Val → M W (List ForInLevel)
  | .undef | .null => pure []
  | .obj addr => forInLevels watch 32 addr
  | _ => unknown "for-in requires a modeled ordinary object"

def forInKeys (base : Val) : M W Val := do
  let levels ← forInBaseLevels true base
  .obj <$> alloc (forInKeyTable levels)

/-- A `for-in` snapshot is valid until an enumerated object changes its key shape or
prototype (ECMA-262, EnumerateObjectProperties). A loop body can run arbitrary code, but the next enumeration decision
stops after any such change, including a change the body subsequently reverses. -/
def checkForInKeys (base table : Val) : M W Val := do
  let table ← requireObj "for-in key table" table
  let saved := (← getObj table).forInSnapshot
  let levels ← forInBaseLevels false base
  if saved == levels.map (·.revision) then pure .undef
  else unknown "for-in enumeration changed before the next key"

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

/-- `FromPropertyDescriptor` creates writable, enumerable and configurable fields on a
fresh ordinary object. `shown` is the current name when the property is display-dependent. -/
def Property.descriptorObject (p : Property) (shown : Val) : Obj :=
  let fields := match p with
    | .data v writable .. => [("value", v), ("writable", .bool writable)]
    | .accessor getter setter .. => [("get", getter), ("set", setter)]
    | .named _ writable .. => [("value", shown), ("writable", .bool writable)]
  let fields := fields ++ [("enumerable", .bool p.enumerable), ("configurable", .bool p.configurable)]
  { proto := some objectProto, props := fields.map fun (k, v) => (.str k, .data v true true true) }

/-- Read the display-dependent value, if the property has one. -/
def Property.descriptorDisplay : Property → M W Val
  | .named key .. => do return .str ((← getState).display.render key)
  | _ => pure .undef

def fromPropertyDescriptor : Option Property → M W Val
  | none => pure .undef
  | some p => do
    let shown ← p.descriptorDisplay
    let addr ← alloc (p.descriptorObject shown)
    pure (.obj addr)

def readOwnProperty (a : Addr) (k : PropertyKey) : M W (Option Property) := do
  let o ← getObj a
  return (propertyAt (← getState) o k).join

def definePropertiesKeys (source : Val) : M W (List PropertyKey) :=
  match source with
  | .obj _ => ownKeys source
  | .str text => pure ((List.range text.length).map (fun i => .str (toString i)) ++ [.str "length"])
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure []
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

def definePropertiesOwnProperty (source : Val) (key : PropertyKey) : M W (Option Property) :=
  match source with
  | .obj a => readOwnProperty a key
  | .str text => do
    match stringOwn text key with
    | some value =>
      let value ← lift value
      pure (some (.data value false (key != .str "length") false))
    | none => pure none
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure none
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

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

/-- String boxing exposes UTF-16 code units and a non-enumerable length. -/
def readStringOwnProperty (s : JSString) (k : PropertyKey) : M W (Option Property) := do
  match stringOwn s k with
  | some v => return some (.data (← lift v) false (k != .str "length") false)
  | none => return none

/-- An own descriptor read consults no prototype and calls no getter. Host objects and
engine errors have no modeled property records. -/
def getOwnPropertyDescriptor (receiver key : Val) : M W Val := do
  match receiver with
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    fromPropertyDescriptor (← readOwnProperty a k)
  | .str s =>
    let k ← toKey key
    fromPropertyDescriptor (← readStringOwnProperty s k)
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ =>
    let _ ← toKey key
    pure .undef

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

/-- The binding at position `i` of what the code was handed. A name that the program does not declare is the host's,
and the world holds it itself. -/
def opaqueCell (cells : List (Option Addr)) (i : Nat) : M W Addr :=
  match cells[i]? with
  | some (some a) => pure a
  | some none => unknown "the world asks for the binding of a name the program does not declare"
  | none => unknown "the world names a binding the code was not handed"

def readCell (a : Addr) : M W Val := do
  match (← getState).cellAt a with
  | some { value := some v, .. } =>
    pure v
  | _ =>
    throwErr .reference "cannot access a binding before initialization"

def writeCell (a : Addr) (v : Val) : M W Unit := do
  match (← getState).cellAt a with
  | some { value := some _, mutable := true } =>
    setCell a v
  | some { value := some _, mutable := false } =>
    throwErr .type "assignment to constant variable"
  | _ =>
    throwErr .reference "cannot access a binding before initialization"

/-- Copy own descriptions to result entries in the order of the key snapshot. -/
def ownDescriptorEntries (read : PropertyKey → M W (Option Property)) :
    List PropertyKey → M W (List (PropertyKey × Property))
  | [] => pure []
  | key :: rest => do
    match ← read key with
    | none => ownDescriptorEntries read rest
    | some property =>
      let descriptor ← fromPropertyDescriptor (some property)
      return (key, .data descriptor true true true) :: (← ownDescriptorEntries read rest)

/-- Read the descriptors of own properties, including the virtual properties of boxed strings. -/
def ownDescriptors : Val → M W (List (PropertyKey × Property))
  | receiver@(.obj a) => do
    ownDescriptorEntries (readOwnProperty a) (← ownKeys receiver)
  | .str s =>
    let keys := (List.range s.length).map (fun i => PropertyKey.str (toString i)) ++ [.str "length"]
    ownDescriptorEntries (readStringOwnProperty s) keys
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ => pure []

/-- Enumerate own descriptors without reading their values through getters or prototypes.
The result entries are data properties, even for the key `__proto__`. -/
def getOwnPropertyDescriptors (receiver : Val) : M W Val := do
  let props ← ownDescriptors receiver
  Val.obj <$> alloc { proto := some objectProto, props }

/-- Copy enumerable own properties in key order. A getter can delete or redefine later keys,
so each own descriptor is read when its turn arrives. -/
def copySpreadKeys (call : Call W) (target source : Addr) : List PropertyKey → M W Unit
  | [] => pure ()
  | key :: rest => do
    if (← readOwnProperty source key).any Property.enumerable then
      createData target key (← getFrom call source (.obj source) key)
    copySpreadKeys call target source rest

/-- CopyDataProperties for spread and static-key object rest. Filter the key snapshot before
reading any descriptors or getters. Symbols never equal an excluded string. -/
def copySpread (call : Call W) (target : Addr) (excluded : List Name) : Val → M W Unit
  | .obj source => do
    let keys ← ownKeys (.obj source)
    copySpreadKeys call target source (keys.filter fun k => !k.string?.any excluded.contains)
  | .undef | .null | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure ()
  | .str s => do
    for (unit, i) in s.units.zipIdx.filter (fun item => !excluded.contains (toString item.2)) do
      createData target (toString i) (.str (JSString.ofUnits [unit]))
  | .host name => unknown s!"object spread inspects host value {name}"
  | .error .. => unknown "object spread inspects an engine error"

end CoreJS

end

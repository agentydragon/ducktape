module

public import CoreJS.Runtime.Operators

@[expose] public section

/-! Property descriptors and prototype walks shared by syntax and intrinsics.
The primitive state operations here can also be used during host requests. -/

namespace CoreJS

variable {W : World}

/-- The object a value is, for a standard function that takes one. -/
def requireObj (what : String) : Val → M W Addr
  | .obj a => pure a
  | .error .. => unknown "an engine error is inspected"
  | .host name => unknown s!"host value {name} is inspected"
  | _ => throwErr .type s!"{what} is not an object"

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

/-- [IsValidIntegerIndex](https://tc39.es/ecma262/#sec-isvalidintegerindex)
for a modeled fixed-length view, after `integerIndex` has classified a
canonical numeric key. Storage availability is checked separately. -/
def IntegerView.validIntegerIndex? (view : IntegerView) (index : Option Nat) : Option Nat :=
  index.filter (· < view.length)

/-- A terminal prototype-walk result. A missing backing store is not a
JavaScript property miss: the world could not supply the value. -/
inductive PropertyResult where
  | known (descriptor : Option Property)
  | missingBacking
  | unobserved

/-- [TypedArray [[GetOwnProperty]]](https://tc39.es/ecma262/#sec-typedarray-getownproperty).
Invalid indices terminate the walk without asking for bytes. An in-bounds
index requires evidence for that particular view in the current world. -/
def propertyAt (s : State W) (o : Obj) (key : PropertyKey) : Option PropertyResult :=
  match o.props.lookup key with
  | some .unobserved => some .unobserved
  | some p => some (.known (some p))
  | none =>
    match o.integerView, integerIndex key with
    | some view, some index =>
      match view.validIntegerIndex? index with
      | none => some (.known none)
      | some i =>
        match W.integerElement view i s.world.state with
        | none => some .missingBacking
        | some value => some (.known (some (.data (.num value) true true true)))
    | _, _ => none

/-- One prototype search for both execution and read tracking. Inspection
decides how to handle a missing object and may record the address. Exhaustion
is separate from reaching the end of the chain: a bounded observer cannot
infer absence when its own budget runs out. -/
@[specialize] def findOnPrototypeWith (inspect : Addr → (Obj → β) → β) (test : Addr → Obj → Option α)
    (finish : Option α → β) (exhausted : β) : Nat → Addr → β
  | 0, _ => exhausted
  | steps + 1, a => inspect a fun o =>
    match test a o with
    | some result => finish (some result)
    | none =>
      match o.proto with
      | none => finish none
      | some b => findOnPrototypeWith inspect test finish exhausted steps b

def findOnPrototype (s : State W) (test : Addr → Obj → Option α) : Nat → Addr → Option α :=
  findOnPrototypeWith (fun a k => (s.objAt a).bind k) test id none

theorem findOnPrototype_zero (s : State W) (test : Addr → Obj → Option α) (a : Addr) :
    findOnPrototype s test 0 a = none := rfl

/-- The concrete instance satisfies the original evaluator equation at
every fuel bound, including missing objects and null prototypes. -/
theorem findOnPrototype_succ (s : State W) (test : Addr → Obj → Option α) (steps : Nat) (a : Addr) :
    findOnPrototype s test (steps + 1) a =
      match s.objAt a with
      | none => none
      | some o =>
        match test a o with
        | some result => some result
        | none => o.proto.bind (findOnPrototype s test steps) := by
  rw [findOnPrototype, findOnPrototypeWith]
  cases s.objAt a with
  | none => rfl
  | some o =>
    simp only [Option.bind_some]
    cases test a o <;> cases o.proto <;> rfl

/-- The first property named `k` on `a` and its prototypes. `steps` bounds the walk: a chain has no cycle, so the count of objects is enough. -/
def findProp (s : State W) (steps : Nat) (a : Addr) (key : PropertyKey) : PropertyResult :=
  (findOnPrototype s (fun _ o => propertyAt s o key) steps a).getD (.known none)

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

def hostConstructorLookupStep (s : State W) (key : PropertyKey) (addr : Addr) (object : Obj) : Option Bool :=
  match propertyAt s object key with
  | some _ => some false
  | none =>
    if (addr == objectConstructorLink || addr == domExceptionConstructorLink || addr == errorConstructorLink ||
        addr == mapConstructorLink || addr == setConstructorLink) &&
        object.proto == some functionProto then some true else none

/-- A prior own property ends the walk. An unmodeled inherited property
on the host constructor is never mistaken for an absent property. -/
def hostConstructorLookup (s : State W) (a : Addr) (key : PropertyKey) : Bool :=
  (findOnPrototype s (hostConstructorLookupStep s key) s.objectCount a).getD false

def lookupProp (a : Addr) (k : PropertyKey) : M W (Option Property) := fun s =>
  match proxyLookup s a k with
  | some _ => unknown "unsupported Proxy property operation" s
  | none =>
    if hostConstructorLookup s a k then unknown "property lookup reaches a host constructor" s
    else match findProp s s.objectCount a k with
      | .known p => .ok p s
      | .unobserved => unknown "unobserved own property" s
      | .missingBacking => worldUnknown "missing typed-array backing" s

/-- Forward one internal method when GetMethod can be resolved without a
callback. An accessor with a getter or an active trap needs full dispatch. -/
def defaultProxyTarget (a : Addr) (method : String) : M W Addr := do
  match ← inspectProxy (.obj a) with
  | none => pure a
  | some proxy =>
    match ← lookupProp proxy.handler (.str method) with
    | none | some (.data .undef ..) | some (.data .null ..) | some (.accessor .undef ..) =>
      pure proxy.target
    | _ => unknown s!"unsupported Proxy {method} trap"

/-- Preserve symbol identities. Other supported keys use `ToString`. A well-known symbol that some modeled
operation would ignore (`SymbolId.keyable`) stops. -/
def toKey (k : Val) : M W PropertyKey :=
  lift
    (match k with
    | .symbol id =>
      if id.keyable then .ok (.symbol id)
      else .error (.unknown "a well-known symbol no modeled operation honors, as a property key")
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
    if !cur.configurable && cur != .unobserved && (d.configurable == some true || e != cur.enumerable) then
      pure none
    else
      match cur with
      | .unobserved => throw (.unknown "defining an unobserved own property")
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
  else if o.array && o.extensible && (k.string?.bind arrayIndex?).isSome then arrayIndexWrite o k
  else some none

/-- [TypedArray [[DefineOwnProperty]]](https://tc39.es/ecma262/#sec-typedarray-defineownproperty)
handles indexed elements independently of extensibility. They live outside
`props`, so an ordinary property miss alone cannot establish an addition. -/
def Obj.hasOwnIntegerIndex (o : Obj) (k : PropertyKey) : Bool :=
  o.integerView.any fun view => ((integerIndex k).bind view.validIntegerIndex?).isSome

/-- Ordinary [[DefineOwnProperty]] with partial array support. A refusal is
separate from an abrupt completion. An existing typed-array element reaches
the unsupported definition guard even on a non-extensible view. -/
def defineOwnWith {α : Type} (a : Addr) (k : PropertyKey) (d : Desc)
    (reject : String → M W α) (commit : (Obj → Obj) → M W α) : M W α := do
  let original ← getNonProxyObj a
  if !original.extensible && (original.props.lookup k).isNone && !original.hasOwnIntegerIndex k then
    reject "cannot add property to a non-extensible object"
  else if original.array && k == .str "length" && d.value.isSome then
    unknown "array length value is changed"
  else
    if (ownIndexWrite original k).isNone then
      unknown "unsupported array or typed-array property definition"
    else
      match ← lift (applyDesc (original.props.lookup k) d) with
      | some p =>
        commit fun o =>
            { o with props := defineOwnProps ((ownIndexWrite original k).getD none) o k p }
      | none =>
        reject s!"cannot redefine property: {k}"

/-- Internal writes retain their existing opaque rejection. -/
def defineOwn (a : Addr) (k : PropertyKey) (d : Desc) : M W Unit :=
  defineOwnWith a k d (throwErr .type) (writeObj a)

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
  | .symbol _ => none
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
  | some .unobserved => sync (unknown "unobserved own property")
  | some (.named key ..) =>
    return .str ((← sync getState).display.render key)

def PropertyKey.val : PropertyKey → Val
  | .str name => .str name
  | .symbol id => .symbol id

/-- [GetIterator](https://tc39.es/ecma262/#sec-getiterator) and
[GetIteratorFromMethod](https://tc39.es/ecma262/#sec-getiteratorfrommethod)
may run user code. A snapshot requires the original method in a live own
data property, including for the cached `next` method. -/
def checkOwnDataMethod (proto : Addr) (key : PropertyKey) (expected : Addr) (why : String) : M W Unit := do
  let obj ← getNonProxyObj proto
  if let some (.data (.obj method) ..) := obj.props.lookup key then
    if method == expected then return ()
  unknown why

/-- Low-level own descriptor read. Also used after an effectful Proxy
lookup has already selected the target; never dispatch a second time. -/
def readOwnProperty (a : Addr) (k : PropertyKey) : M W (Option Property) := do
  let o ← getNonProxyObj a
  fun s =>
    match propertyAt s o k with
    | none => .ok none s
    | some (.known p) => .ok p s
    | some .unobserved => unknown "unobserved own property" s
    | some .missingBacking => worldUnknown "missing typed-array backing" s

/-- Synchronous [[GetOwnProperty]] for an already converted key. Forward
one default Proxy method; effectful lookup and active traps stop here. -/
def getOwnProperty (a : Addr) (k : PropertyKey) : M W (Option Property) := do
  let target ← defaultProxyTarget a "getOwnPropertyDescriptor"
  readOwnProperty target k

/-- Read the display-dependent value, if the property has one. -/
def Property.descriptorDisplay : Property → M W Val
  | .named key .. => do return .str ((← getState).display.render key)
  | _ => pure .undef

def checkProxyGetInvariant (found : Property) (shown result : Val) : Except Abort Bool :=
  match found with
  | .data value false _ false => sameValue result value
  | .named _ false _ false => sameValue result shown
  | .accessor .undef _ _ false => .ok (result == .undef)
  | _ => .ok true

/-- ECMA-262 Proxy [[Get]] reads the target's own descriptor after calling the
trap. For modeled targets this includes integer-indexed descriptors and the
current display spelling of a fixed function name. Reading the descriptor
does not call the target's getter. -/
def proxyCheckGet (target : Addr) (key : PropertyKey) (result : Val) : M W Val := do
  let some desc ← readOwnProperty target key | return result
  let shown ← desc.descriptorDisplay
  let allowed ← lift (checkProxyGetInvariant desc shown result)
  if allowed then pure result else throwErr .type "Proxy get violates target property invariants"

/-- A Proxy target's [[GetOwnProperty]] looks up its trap after the outer
get returns. Lookup may mutate the underlying descriptor or throw. Only
the default method forwards to an ordinary own-descriptor read. -/
def proxyCheckGetWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (read : Addr → Val → PropertyKey → m Val) (target : Addr) (key : PropertyKey) (result : Val) :
    m Val := do
  match ← sync (inspectProxy (.obj target)) with
  | none => sync (proxyCheckGet target key result)
  | some inner =>
    match ← read inner.handler (.obj inner.handler) (.str "getOwnPropertyDescriptor") with
    | .null | .undef => sync (proxyCheckGet inner.target key result)
    | _ => sync (unknown "unsupported Proxy getOwnPropertyDescriptor trap")

/-- One Proxy dispatch. Both GetMethod and forwarding use the supplied
read operation, with different receivers. -/
def getFromStep {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (read : Addr → Val → PropertyKey → m Val)
    (a : Addr) (receiver : Val) (key : PropertyKey) : m Val := do
  match ← sync (inspectProxyLookup a key) with
  | none => getOrdinaryFromWith sync call a receiver key
  | some proxy =>
    let trap ← read proxy.handler (.obj proxy.handler) (.str "get")
    match trap with
    | .null | .undef => read proxy.target receiver key
    | _ =>
      let result ← call trap (.obj proxy.handler) [.obj proxy.target, key.val, receiver]
      proxyCheckGetWith sync read proxy.target key result

/-- Bound nested Proxy dispatches independently of ordinary prototype walks.
At depth zero ordinary lookup still rejects any Proxy it encounters. -/
def getFromWithFuel {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) : Nat → Addr → Val → PropertyKey → m Val
  | 0 => fun a receiver key => do
    match ← sync (inspectProxyLookup a key) with
    | none => getOrdinaryFromWith sync call a receiver key
    | some _ => sync (unknown "Proxy get dispatch limit exceeded")
  | depth + 1 => getFromStep sync call (getFromWithFuel sync call depth)

/-- Limit the depth of Proxy dispatch on each path, as for Proxy `[[Set]]`. -/
def proxyGetDispatchLimit : Nat := 32

abbrev getFromWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) : Addr → Val → PropertyKey → m Val :=
  getFromWithFuel sync call proxyGetDispatchLimit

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

theorem getFrom_of_noProxy (call : Call W) {a : Addr} (base : Val) {key : PropertyKey} {s : State W}
    (noProxy : proxyLookup s a key = none) :
    getFrom call a base key s = getOrdinaryFromWith (fun x => x) call a base key s := by
  rw [getFrom, getFromWith, proxyGetDispatchLimit, getFromWithFuel, getFromStep]
  simp only [M.bind_apply, inspectProxyLookup, noProxy]

/-- The Boolean normal completion of `[[Set]]`, retaining the reason used by strict
assignment diagnostics. A setter's abrupt completion stays in the evaluator monad. -/
inductive SetOutcome where
  | applied
  | rejected (reason : String)

def SetOutcome.toBool : SetOutcome → Bool
  | .applied => true
  | .rejected _ => false

def SetOutcome.requireSuccess : SetOutcome → M W Unit
  | .applied => pure ()
  | .rejected reason => throwErr .type reason

/-- [OrdinaryDefineOwnProperty](https://tc39.es/ecma262/#sec-ordinarydefineownproperty)
for a set. Preserve a normal refusal for Reflect.set and let strict assignment
turn it into a TypeError. Validate against the object at definition time. -/
def defineOwnForSet (a : Addr) (k : PropertyKey) (d : Desc) : M W SetOutcome :=
  defineOwnWith a k d (fun reason => pure (.rejected reason)) fun update => do
    writeObj a update
    return .applied

/-- The writable-data branch of
[OrdinarySetWithOwnDescriptor](https://tc39.es/ecma262/#sec-ordinarysetwithowndescriptor)
after the receiver's own lookup. Choose the value-only update or
[CreateDataProperty](https://tc39.es/ecma262/#sec-createdataproperty) descriptor
before invoking the receiver's possibly effectful `[[DefineOwnProperty]]`. -/
def ordinarySetWithOwnDescriptorReceiver (existing : Option Property) (k : PropertyKey) (v : Val)
    (define : Desc → M W SetOutcome) : M W SetOutcome :=
  match existing with
  | some (.accessor ..) =>
    pure (.rejected s!"cannot set property {k}, which is an accessor of the receiver")
  | some (.data _ false ..) | some (.named _ false ..) =>
    pure (.rejected s!"cannot assign to read only property {k}")
  | some .unobserved => unknown "defining an unobserved own property"
  | some _ => define { value := some v }
  | none =>
    define { value := some v, writable := some true, enumerable := some true, configurable := some true }

def setOnReceiverOutcome (receiver : Val) (k : PropertyKey) (v : Val) : M W SetOutcome := do
  match receiver with
  | .obj r =>
    let obj ← getNonProxyObj r
    ordinarySetWithOwnDescriptorReceiver (obj.props.lookup k) k v (defineOwnForSet r k)
  | .host _ | .error .. => unknown "property assignment inspects an opaque receiver"
  | _ => return .rejected "cannot create a property on a primitive receiver"

def setOnReceiver (receiver : Val) (k : PropertyKey) (v : Val) : M W Unit := do
  (← setOnReceiverOutcome receiver k v).requireSuccess

/-- After a completed descriptor lookup reports a miss, an integer-indexed
object on the path explains the miss for a canonical numeric key. For any
other key, an ordinary miss can proceed directly to receiver creation. -/
def missingIntegerIndexOwner (s : State W) (a : Addr) (k : PropertyKey) : Option Addr :=
  if (integerIndex k).isSome then
    findOnPrototype s (fun addr o => if o.integerView.isSome then some addr else none) s.objectCount a
  else none

def inspectMissingIntegerIndex (a : Addr) (k : PropertyKey) : M W (Option Addr) :=
  fun s => .ok (missingIntegerIndexOwner s a k) s

/-- OrdinarySet and OrdinarySetWithOwnDescriptor on an ordinary property path.
The first inherited descriptor determines whether to call a setter with the
original receiver or define an own data property on that receiver. -/
def ordinarySetOutcome (call : Call W) (a : Addr) (receiver : Val) (k : PropertyKey) (v : Val) :
    M W SetOutcome := do
  match ← lookupProp a k with
  | some (.accessor _ .undef ..) =>
    return .rejected s!"cannot set property {k}, which has only a getter"
  | some (.accessor _ setter ..) =>
    let _ ← call setter receiver [v]
    return .applied
  | some (.data _ false ..) | some (.named _ false ..) =>
    return .rejected s!"cannot assign to read only property {k}"
  | none =>
    match ← inspectMissingIntegerIndex a k with
    | none => setOnReceiverOutcome receiver k v
    | some owner =>
      -- TypedArray [[Set]] returns true without creating a receiver property
      -- for an invalid index. Only the view itself converts the incoming value.
      if receiver == .obj owner then
        let _ ← lift (toNumber v)
        return .applied
      else return .applied
  | some _ => setOnReceiverOutcome receiver k v

def setFromResult (call : Call W) (a : Addr) (receiver : Val) (k : PropertyKey) (v : Val) :
    M W Bool := do
  return (← ordinarySetOutcome call a receiver k v).toBool

def checkProxySetInvariant (found : Property) (shown value : Val) : Except Abort Bool :=
  match found with
  | .data current false _ false => sameValue value current
  | .named _ false _ false => sameValue value shown
  | .accessor _ .undef _ false => .ok false
  | _ => .ok true

/-- ECMA-262 Proxy `[[Set]]` checks the target's own descriptor after a truthy
trap result. A non-configurable, non-writable data property must keep its value;
a non-configurable accessor must have a setter. A successful trap need not
create an absent property, even on a frozen target. -/
def proxyCheckSet (target : Addr) (key : PropertyKey) (value : Val) : M W Unit := do
  match ← readOwnProperty target key with
  | none => pure ()
  | some desc =>
    let shown ← desc.descriptorDisplay
    let allowed ← lift (checkProxySetInvariant desc shown value)
    if !allowed then throwErr .type "Proxy set violates target property invariants"

/-- A Proxy receiver with default descriptor traps. Looking up the
[Proxy [[DefineOwnProperty]]](https://tc39.es/ecma262/#sec-proxy-object-internal-methods-and-internal-slots-defineownproperty-p-desc)
trap may mutate the target or throw. Forward the chosen descriptor unchanged
when the trap is absent. Custom descriptor traps and integer-indexed definitions
through a Proxy remain unsupported. -/
def setOnReceiverWithOutcome (call : Call W) (receiver : Val) (key : PropertyKey) (value : Val) :
    M W SetOutcome := do
  match receiver with
  | .obj _ =>
    match ← inspectProxy receiver with
    | none => setOnReceiverOutcome receiver key value
    | some proxy =>
      let ownTrap ← getFrom call proxy.handler (.obj proxy.handler) (.str "getOwnPropertyDescriptor")
      match ownTrap with
      | .null | .undef =>
        let existing ← readOwnProperty proxy.target key
        ordinarySetWithOwnDescriptorReceiver existing key value fun desc => do
          let defineTrap ← getFrom call proxy.handler (.obj proxy.handler) (.str "defineProperty")
          match defineTrap with
          | .null | .undef =>
            let object ← getNonProxyObj proxy.target
            if object.integerView.isSome && (integerIndex key).isSome then
              unknown "an integer-indexed property is defined through a Proxy receiver"
            else defineOwnForSet proxy.target key desc
          | _ => unknown "unsupported Proxy defineProperty trap"
      | _ => unknown "unsupported Proxy getOwnPropertyDescriptor trap"
  | _ => setOnReceiverOutcome receiver key value

def setOnReceiverWith (call : Call W) (receiver : Val) (key : PropertyKey) (value : Val) :
    M W Unit := do
  (← setOnReceiverWithOutcome call receiver key value).requireSuccess

/-- OrdinarySet for a receiver whose own-property operations may dispatch to a
Proxy. An inherited setter still receives the original receiver. Missing typed-array
indices keep the existing integer-indexed no-op behavior. -/
def ordinarySetWithOutcome (call : Call W) (a : Addr) (receiver : Val) (key : PropertyKey)
    (value : Val) : M W SetOutcome := do
  match ← lookupProp a key with
  | some (.accessor _ .undef ..) =>
    return .rejected s!"cannot set property {key}, which has only a getter"
  | some (.accessor _ setter ..) =>
    let _ ← call setter receiver [value]
    return .applied
  | some (.data _ false ..) | some (.named _ false ..) =>
    return .rejected s!"cannot assign to read only property {key}"
  | none =>
    match ← inspectMissingIntegerIndex a key with
    | none => setOnReceiverWithOutcome call receiver key value
    | some owner =>
      if receiver == .obj owner then
        let _ ← lift (toNumber value)
      return .applied
  | some _ => setOnReceiverWithOutcome call receiver key value

def ordinarySetWith (call : Call W) (a : Addr) (receiver : Val) (key : PropertyKey)
    (value : Val) : M W Unit := do
  (← ordinarySetWithOutcome call a receiver key value).requireSuccess

/- The bound counts nested Proxy `[[Set]]` dispatches only. Ordinary prototype
walks retain their heap-sized bound. -/
def proxySetDispatchLimit : Nat := 32

/-- Dispatch modeled Proxy `[[Set]]` traps and preserve their Boolean result.
Forwarding preserves the original receiver and recursively dispatches through
Proxy targets or prototype links. Callers choose whether a rejected result is
returned as `false` or raised as a strict-assignment TypeError. -/
def setFromWithOutcomeFuel (fuel : Nat) (call : Call W) (a : Addr) (receiver : Val)
    (key : PropertyKey) (value : Val) : M W SetOutcome := do
  match ← inspectProxyLookup a key with
  | none =>
    match ← inspectProxy receiver with
    | none => ordinarySetOutcome call a receiver key value
    | some _ => ordinarySetWithOutcome call a receiver key value
  | some proxy =>
    match fuel with
    | 0 => unknown "Proxy set dispatch limit exceeded"
    | fuel + 1 =>
      let trap ← getFrom call proxy.handler (.obj proxy.handler) (.str "set")
      match trap with
      | .null | .undef => setFromWithOutcomeFuel fuel call proxy.target receiver key value
      | _ =>
        let result ← call trap (.obj proxy.handler)
          [.obj proxy.target, key.val, value, receiver]
        if ← lift (toBoolean result W.hostObject) then
          proxyCheckSet proxy.target key value
          return .applied
        else
          return .rejected s!"Proxy set trap returned false for property {key}"

def setFromWithFuel (fuel : Nat) (call : Call W) (a : Addr) (receiver : Val)
    (key : PropertyKey) (value : Val) : M W Unit := do
  (← setFromWithOutcomeFuel fuel call a receiver key value).requireSuccess

def setFromWithOutcome (call : Call W) (a : Addr) (receiver : Val)
    (key : PropertyKey) (value : Val) : M W SetOutcome :=
  setFromWithOutcomeFuel proxySetDispatchLimit call a receiver key value

def setFromWithResult (call : Call W) (a : Addr) (receiver : Val)
    (key : PropertyKey) (value : Val) : M W Bool := do
  return (← setFromWithOutcome call a receiver key value).toBool

def setFromWith (call : Call W) (a : Addr) (receiver : Val) (key : PropertyKey) (value : Val) :
    M W Unit :=
  setFromWithFuel proxySetDispatchLimit call a receiver key value

/-- `delete base[key]` in strict code. -/
def deleteProp (base key : Val) : M W Val := do
  match base with
  | .undef | .null =>
    throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    let o ← getNonProxyObj a
    if o.integerView.isSome && (integerIndex k).isSome then
      unknown "deleting an integer-indexed property of a typed array"
    else match o.props.lookup k with
    | none =>
      pure (.bool true)
    | some .unobserved => unknown "deleting an unobserved own property"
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
  | .bigint _ | .num _ | .bool _ | .symbol _ =>
    unknown "a property of a primitive is deleted"
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    unknown s!"a property of host value {name}"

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
  let _ ← getNonProxyObj target
  walkPrototype target parent

def setModeledPrototype (target : Addr) (parent : Option Addr) : M W Val := do
  let object ← getNonProxyObj target
  if object.proto == parent then
    pure (.obj target)
  else if !object.extensible then
    throwErr .type "cannot change the prototype of a non-extensible object"
  else if ← walkPrototype target parent then
    throwErr .type "cyclic __proto__ value"
  else
    writeObj target fun o => { o with proto := parent }
    pure (.obj target)

/-- The initial Set prototype records its members but has no deployment
evidence for their creation order. Reject a key snapshot even through an
alias. A for-in level with no enumerable strings only contributes shadowing,
which does not depend on the order of its keys. -/
def getForKeyOrder (a : Addr) (forInLoop : Bool := false) : M W Obj := do
  let o ← getNonProxyObj a
  if o.hasUnobserved then unknown "unobserved own keys"
  else if a == collectionProto .set &&
      (!forInLoop || o.props.any fun (key, prop) => key.string?.isSome && prop.enumerable) then
    unknown "Set.prototype own-key order is not modeled"
  else pure o

/-- Low-level [[OwnPropertyKeys]] for non-Proxy objects. -/
def ownKeys : Val → M W (List PropertyKey)
  | .obj a => do
    pure (← getForKeyOrder a).orderedOwnKeys
  | _ => unknown "the own keys of a value that is not an object of the program"

/-- Copy enumerable own properties in key order. A getter can delete or redefine later keys,
so each own descriptor is read when its turn arrives. -/
def copySpreadKeys (call : Call W) (target source : Addr) : List PropertyKey → M W Unit
  | [] => pure ()
  | key :: rest => do
    if (← readOwnProperty source key).any Property.enumerable then
      createData target key (← getFrom call source (.obj source) key)
    copySpreadKeys call target source rest

/-- Bound the work requested by an arbitrary array-like result. Never truncate
the list or skip an observable object-to-primitive conversion. -/
def proxyKeyCount (length : Val) : Except Abort Nat := do
  let some primitive := length.primitive?
    | throw (.unknown "unsupported Proxy ownKeys length conversion")
  let count ← toLength primitive
  if count > 1024 then throw (.unknown "Proxy ownKeys result exceeds the modeled key limit")
  return count

/-- CreateListFromArrayLike checks each element before reading the next one.
In particular it never coerces a non-key to a string. -/
def readProxyKeys (call : Call W) (source : Addr) : Nat → Nat → M W (List PropertyKey)
  | 0, _ => pure []
  | remaining + 1, index => do
    let value ← getFrom call source (.obj source) (.str (toString index))
    unless value matches .str _ | .symbol _ do
      throwErr .type "Proxy ownKeys must return only strings and symbols"
    let key ← toKey value
    return key :: (← readProxyKeys call source remaining (index + 1))

/-- The [[OwnPropertyKeys]] invariants (§10.5.11). For ordinary objects and arrays, props includes even
non-enumerable keys such as array length. -/
def checkProxyKeys (target : Obj) (keys : List PropertyKey) : Except Abort (List PropertyKey) := do
  if target.hasUnobserved || target.integerView.isSome || target.code.isSome then
    throw (.unknown "unsupported Proxy ownKeys target")
  for (key, desc) in target.props do
    if (!target.extensible || !desc.configurable) && !keys.contains key then
      throw (.error .type "Proxy ownKeys omitted a required target key")
  if !target.extensible && keys.length != target.props.length then
    throw (.error .type "Proxy ownKeys added a key to a non-extensible target")
  return keys

/-- Proxy [[OwnPropertyKeys]]. Even a duplicate must wait for all array-like
reads. Inspect the target only afterwards: those reads can reenter and freeze it. -/
def activeProxyKeys (call : Call W) (target : Addr) (result : Val) : M W (List PropertyKey) := do
  let source ← requireObj "Proxy ownKeys result" result
  let length ← getFrom call source result (.str "length")
  let count ← lift (proxyKeyCount length)
  let keys ← readProxyKeys call source count 0
  if keys.eraseDups.length != keys.length then
    throwErr .type "Proxy ownKeys returned duplicate keys"
  lift (checkProxyKeys (← getNonProxyObj target) keys)

def proxyOwnKeys (call : Call W) (proxy : ProxySlots) : M W (List PropertyKey) := do
  match ← getFrom call proxy.handler (.obj proxy.handler) (.str "ownKeys") with
  | .undef | .null => ownKeys (.obj proxy.target)
  | trap =>
    let result ← call trap (.obj proxy.handler) [.obj proxy.target]
    activeProxyKeys call proxy.target result

/-- CopyDataProperties for spread and static-key object rest. Filter the key snapshot before
reading any descriptors or getters. Symbols never equal an excluded string. -/
def copySpread (call : Call W) (target : Addr) (excluded : List Name) : Val → M W Unit
  | .obj source => do
    let keys ← ownKeys (.obj source)
    copySpreadKeys call target source (keys.filter fun k => !k.string?.any excluded.contains)
  | .undef | .null | .bigint _ | .num _ | .bool _ | .symbol _ => pure ()
  | .str s => do
    for (unit, i) in s.units.zipIdx.filter (fun item => !excluded.contains (toString item.2)) do
      createData target (toString i) (.str (JSString.ofUnits [unit]))
  | .host name => unknown s!"object spread inspects host value {name}"
  | .error .. => unknown "object spread inspects an engine error"

def proxyObject (target handler : Addr) (callable : Bool) : Obj :=
  { proto := none, props := [], kind := .proxy ⟨target, handler, callable⟩ }

/-- A handler can itself be a Proxy. Check the address without reading any
properties: GetMethod runs only when a trap is needed. -/
def checkProxyHandler (handler : Addr) : M W Unit := fun s =>
  match s.objAt handler with
  | some _ => .ok () s
  | none => .unknown (.model "model: no object at the address") s

/-- Permit one non-callable Proxy target over an ordinary object. Missing
get traps can forward through both layers. A successful outer trap still
needs the inner Proxy's unsupported [[GetOwnProperty]] operation. -/
def proxyTargetCallable (target : Addr) : M W Bool := do
  match ← inspectProxy (.obj target) with
  | none => return (← getNonProxyObj target).code.isSome
  | some inner =>
    if inner.callable then unknown "unsupported callable Proxy target"
    else
      let _ ← getNonProxyObj inner.target
      pure false

def constructProxy (args : List Val) : M W Val := do
  match args.headD .undef, args[1]?.getD .undef with
  | .obj target, .obj handler =>
    let callable ← proxyTargetCallable target
    checkProxyHandler handler
    .obj <$> alloc (proxyObject target handler callable)
  | .host _, _ | _, .host _ | .error .., _ | _, .error .. =>
    unknown "Proxy requires modeled target and handler objects"
  | _, _ => throwErr .type "Proxy target and handler must be objects"

/-- Each private name owns a fresh, unreachable null-prototype table. Keys encode
heap receiver identity; the associated descriptor distinguishes writable fields
from methods and accessors. An accessor holds `undefined` for a missing half.
JavaScript reflection only sees the receiver's public properties. -/
def privateSlot (call : Call W) (op : PrivateOp) (table receiver value setter : Val) : M W Val := do
  let table ← requireObj "private name table" table
  let key := PropertyKey.symbol (.fresh (← requireObj "private member receiver" receiver))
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

end CoreJS

end

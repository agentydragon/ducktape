module

public import CoreJS.Runtime.HostCall.Interaction
public import CoreJS.Runtime.Property.Basic
public import CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import CoreJS.Runtime.ECMAScript.Function.Prototypes
public import CoreJS.Runtime.Web.DOMException
public import CoreJS.Runtime.Web.Realm
public import CoreJS.Runtime.ECMAScript.Array.Prototype
public import CoreJS.Runtime.ECMAScript.Object.Prototype
public import CoreJS.Runtime.ECMAScript.Premises
public import CoreJS.Runtime.ECMAScript.SpecRealm.Table
public import CoreJS.Runtime.ECMAScript.Symbol
public import CoreJS.Runtime.ECMAScript.TypedArrays.Prototypes

@[expose] public section

/-! Property reads on opaque host identities and their links to modeled realm objects. -/

namespace CoreJS

variable {W : World}

def integerViewRealmAddr? : Val → Option Addr
  | .host name => (IntegerViewKind.ofHostHandle? name).map integerViewConstructor
  | _ => none

def modeledRealmAddr? (value : Val) : Option Addr :=
  if value == .host IntrinsicName.functionPrototypeToString then some functionToString
  else (integerViewRealmAddr? value).orElse fun _ => errorRealmAddr? value

/-- Route observed constructor identities to the selected family. Keep
the default Chromium addresses for the web snapshot. -/
def snapshotConstructor (snapshot : Option ErrorRealmSnapshot) (a : Addr) : Addr :=
  let family := fun node =>
    if a == chromiumErrorConstructor then errorFamilyCtor node none
    else match NativeErrorKind.all.find? (fun k => a == nativeErrorConstructor k) with
      | some k => errorFamilyCtor node (some k)
      | none => a
  match snapshot with
  | some .node => family true
  | some .standard => family false
  | _ => a

theorem snapshotConstructor_region (snapshot : Option ErrorRealmSnapshot) (a : Addr)
    (root : a.region = 0) : (snapshotConstructor snapshot a).region = 0 := by
  unfold snapshotConstructor
  cases snapshot with
  | none => exact root
  | some s =>
    cases s <;> simp only <;> repeat' split
    all_goals first | rfl | exact root

/-- Global bindings and host properties can both name the same realm object.
Raw observations are also used to check host premises and keep their original form. -/
def readObservedRef (ref : HostRef) : M W Val := do
  let value ← readHostRef ref
  if value == .host IntrinsicName.functionPrototypeToString then return .obj functionToString
  return (integerViewRealmAddr? value).elim
    (if W.errorRealm.isSome then (errorRealmAddr? value).elim value (fun a => .obj (snapshotConstructor W.errorRealm a)) else value) .obj

/-- A successful evaluator-facing reference read came from a legal world
reply. Value conversion after the read cannot manufacture a reply. -/
theorem readObservedRef_success_has_reply {ref : HostRef} {s : State W} {value : Val} {next : State W}
    (accepted : readObservedRef ref s = .ok value next) :
    ∃ answer state, W.RefReply ref s.world.state answer state := by
  unfold readObservedRef at accepted
  rw [M.bind_apply] at accepted
  cases read : readHostRef ref s with
  | ok _ _ => exact readHostRef_success_has_reply read
  | throw _ _ => simp [read] at accepted
  | unknown _ _ => simp [read] at accepted
  | fuel => simp [read] at accepted
  | violated _ => simp [read] at accepted

/-- Properties whose observation returns a host value directly. Reads of
modeled intrinsic prototypes validate the handle and return a heap object. -/
def observedHostProperty (owner : HostIdentity) (key : String) : Bool :=
  (owner == IntrinsicName.array && key != "prototype") ||
    (owner == IntrinsicName.object &&
      (key == "defineProperties" || key == "defineProperty" || key == "freeze" || key == "getOwnPropertyDescriptors")) ||
    (owner == IntrinsicName.symbol && (key == "for" || key == "keyFor")) ||
    hostNamespaces.any fun (path, keys) => IntrinsicName.ofPath path == owner && keys.contains key

/-- OrdinaryHasProperty on an observed callable. Check the host's own
descriptor and both live prototype objects. No Get of the tag occurs, so
an accessor and a data property holding undefined both count as present. -/
def functionTag? (s : State W) (name : HostIdentity) : Option Bool := do
  let host ← W.hostObject name
  guard (host.identity == name && !host.htmlDda && intrinsicType? name == some .function)
  let own ← host.ownFunctionTag
  let fn ← s.objAt functionProto
  let root ← s.objAt objectProto
  guard (fn.proxy.isNone && fn.proto == some objectProto && root.proxy.isNone && root.proto.isNone)
  let key := PropertyKey.symbol (.wellKnown .toStringTag)
  return own || (fn.props.lookup key).isSome || (root.props.lookup key).isSome

/-- A measured negative function tag makes the ordinary prototype walk for
`Get(@@toStringTag)` side-effect free. The actual read still goes through the
shared `[[Get]]` implementation after this premise is checked. -/
def functionTagAbsent (name : HostIdentity) : M W Bool := fun s =>
  .ok (functionTag? s name == some false) s

def hasHostSymbol (name : HostIdentity) (key : PropertyKey) : M W Val := fun s =>
  match if key == .symbol (.wellKnown .toStringTag) then functionTag? s name else none with
  | some found => .ok (.bool found) s
  | none => .unknown (.model s!"a symbol property of host value {name}") s

/-- A well-known symbol read from the intrinsic `Symbol`. One in every realm needs no host
observation. The host answers whether its intrinsic has a newer one. -/
def symbolMember (k : String) : M W Val :=
  match WellKnownSymbol.ofMember? k with
  | some sym =>
    if sym.inEveryRealm then pure (.symbol (.wellKnown sym))
    else do
      if (← readHostRef (.property IntrinsicName.symbol k)) == .host (.intrinsic (.ofHandle sym.identity)) then
        pure (.symbol (.wellKnown sym))
      else unknown s!"ambient {sym.description} has an unsupported identity"
  | none =>
    -- [Symbol.prototype](https://tc39.es/ecma262/#sec-symbol.prototype)
    -- is non-writable and non-configurable. Its own methods are mutable
    -- and still require separate observations on the returned object.
    if k == "prototype" then pure (.host Symbol.prototypeHandle)
    else unknown "a property of host value %Symbol%"

/-- The supported fixed constants. -/
def intrinsicConstant? (owner : HostIdentity) (key : String) : Option HostValue := do
  let supported : Bool := match owner, key with
    | IntrinsicName.math, "PI"
    | (.intrinsic .«%Number%»), "EPSILON" | (.intrinsic .«%Number%»), "MAX_SAFE_INTEGER" | (.intrinsic .«%Number%»), "MIN_SAFE_INTEGER"
    | (.intrinsic .«%Number%»), "MAX_VALUE" | (.intrinsic .«%Number%»), "MIN_VALUE" | (.intrinsic .«%Number%»), "NaN"
    | (.intrinsic .«%Number%»), "NEGATIVE_INFINITY" | (.intrinsic .«%Number%»), "POSITIVE_INFINITY" => true
    | _, _ => false
  guard supported
  return .number (← SpecRealm.fixedNumber? SpecRealm.objects (toString owner) key)

/-- [Math.PI](https://tc39.es/ecma262/#sec-math.pi) on the intrinsic receiver. -/
def mathPI : HostValue :=
  (intrinsicConstant? IntrinsicName.math "PI").get (by decide +kernel)

/-- Check that a method observation still agrees with the modeled
Function.prototype after any heap writes. -/
def inheritedFunctionMethodIntact (key : String) (expected : Val) : M W Bool := do
  return match (← getNonProxyObj functionProto).props.lookup (.str key) with
  | some (.data current ..) => current == expected
  | _ => false

/-- Conservative [OrdinaryGet](https://tc39.es/ecma262/#sec-ordinaryget) guard.
An observation of the initial method is usable only while the prototype still
has that data property. A different reply is the host's own observation.
Value identity alone does not establish absence of an own property. -/
def readInheritedHostMethod (owner : HostIdentity) (key : String) (expected : Val) : M W Val := do
  let observed ← readObservedRef (.property owner key)
  if observed == expected then
    if ← inheritedFunctionMethodIntact key expected then pure observed
    else
      let display := if owner == IntrinsicName.object then "Object" else toString owner
      unknown s!"cannot verify {display}.{key} after Function.prototype.{key} changed"
  else pure observed

/-- Resolve a constructor's observed prototype to its heap object, which
participates in ordinary prototype reads and writes. -/
def readIntrinsicPrototype (constructor : String) (owner handle : HostIdentity) (prototype : Addr) : M W Val := do
  if (← readHostRef (.property owner "prototype")) == .host handle then
    pure (.obj prototype)
  else
    unknown s!"ambient {constructor}.prototype has an unsupported identity"

/-- After observed properties and Symbol, try intrinsic constants and
prototypes, inherited methods, then the host's own answer. -/
def intrinsicHostMember (name : HostIdentity) (k : String) : M W Val :=
  match intrinsicConstant? name k with
  | some value => pure value.val
  | none =>
    if name == IntrinsicName.object && k == "prototype" then
      readIntrinsicPrototype "Object" IntrinsicName.object Object.prototypeHandle objectProto
    else if name == IntrinsicName.array && k == "prototype" then
      readIntrinsicPrototype "Array" IntrinsicName.array Array.prototypeHandle arrayProto
    else if name == IntrinsicName.function && k == "prototype" then
      readIntrinsicPrototype "Function" IntrinsicName.function Function.prototypeHandle functionProto
    else if name == Error.identity && k == "prototype" then
      readIntrinsicPrototype "Error" Error.identity Error.prototypeHandle errorProto
    else if name == DOMException.identity && k == "prototype" then
      readIntrinsicPrototype "DOMException" DOMException.identity DOMException.prototypeHandle domExceptionHostProto
    else if let some expected := HostPremises.inheritedFunctionMethod? name k then
      readInheritedHostMethod name k expected
    -- [Map.prototype](https://tc39.es/ecma262/#sec-map.prototype) and
    -- [Set.prototype](https://tc39.es/ecma262/#sec-set.prototype) are fixed
    -- data properties. No getter can run here. Reuse the live prototype
    -- objects, including any writes to their methods.
    else if name == CollectionKind.map.identity && k == "prototype" then
      pure (.obj (collectionProto .map))
    else if name == CollectionKind.set.identity && k == "prototype" then
      pure (.obj (collectionProto .set))
    else readObservedRef (.property name k)

/-- A member of a global of the host: a function the world answers for, a well-known symbol,
an ECMAScript constant of an intrinsic (`intrinsicConstant?`), or else what the world observes. -/
def hostMember (name : HostIdentity) (k : String) : M W Val :=
  if observedHostProperty name k then readObservedRef (.property name k)
  else if name == IntrinsicName.symbol then symbolMember k
  else intrinsicHostMember name k

end CoreJS

end

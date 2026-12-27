module

import CoreJS.Runtime.ECMAScript.Premises
import CoreJS.Runtime.ECMAScript.SpecRealm.HeapMap
import CoreJS.Runtime.ECMAScript.SpecRealm.Name

public section

open CoreJS

private def require (condition : Bool) (message : String) : IO Unit :=
  unless condition do
    throw (IO.userError message)

private def checkAddresses : IO Unit := do
  let table := SpecRealm.addresses
  let valid := SpecRealm.HeapMap.check
  require (valid table) "the generated addresses do not correspond to the initial heap"
  -- Even a permutation of in-bounds fresh slots preserves cardinality
  -- and injectivity, but changes which object a reference reaches.
  let a := "%Object%"
  let b := "%ArrayIteratorPrototype.next%"
  let swapped := (table.insert a (SpecRealm.addr b)).insert b (SpecRealm.addr a)
  require (!valid swapped) "accepted a permutation of fresh objects"
  require (!valid (table.insert a objectProto)) "accepted a fresh/reserved collision"
  require (!valid (table.insert "%Function.prototype%" objectProto)) "accepted an alias collision"
  require (!valid (table.erase b)) "accepted a missing function"
  require (!valid (table.insert a { SpecRealm.addr a with region := 1 })) "accepted a wrong region"
  require (!valid (table.insert a ⟨0, builtins.size⟩)) "accepted an out-of-bounds object"

/-- The host names a value or a property holds. -/
private def hostNames (o : Obj) : List HostIdentity :=
  (match o.code with | some (.host name) => [name] | _ => []) ++ o.props.flatMap fun (_, prop) =>
    let values : List Val := match prop with
      | .data v .. => [v]
      | .accessor get set .. => [get, set]
      | .named .. | .unobserved => []
    values.filterMap fun
      | .host name => some name
      | _ => none

/-- Every ECMA-262 name the initial heap and the host premises use is an id of the generated table. -/
private def checkNames : IO Unit := do
  for (o, index) in SpecRealm.objects.zipIdx do
    let id := IntrinsicIdentity.ofHandle o.id
    require (id == .row index && id.handle == o.id && SpecRealm.hostName o.id == .intrinsic id)
      s!"intrinsic catalog differs from the realm at {o.id}"
  require (SpecRealm.hostName "Number.parseInt" == .intrinsic .«%parseInt%» &&
    SpecRealm.hostName "Set.prototype.keys" == .intrinsic .«%Set.prototype.values%» &&
    SpecRealm.hostName "%NoSuchIntrinsic%" == .embedder "%NoSuchIntrinsic%")
    "the recording boundary lost a shared function or promoted a non-intrinsic"
  let premises := HostPremises.ecmascript.refs.flatMap fun (ref, value) =>
    (match ref with | .property owner _ => [owner] | _ => []) ++
      (match value with | .identity name => [name] | _ => [])
  let types := HostPremises.ecmascript.typeofIdentities.map (·.1)
  let world := hostFunctions.map IntrinsicName.ofPath ++ staticFunctionIdentities ++
    qualifiedMembers (fun owner key => HostIdentity.intrinsic (.member owner key)) worldMethodNames
  let symbols := WellKnownSymbol.all.map (·.identity)
  let wrong := (builtins.toList.flatMap hostNames ++ premises ++ types ++ world).filter fun
    | .intrinsic id => !(SpecRealm.isIntrinsic id.handle || symbols.contains id.handle)
    | .embedder name => (SpecRealm.hostName name matches .intrinsic _)
    | _ => true
  require wrong.isEmpty s!"intrinsic names that are not ids of the generated table: {wrong}"

private def checkFixedIds : IO Unit := do
  let ids := IntrinsicId.all
  require (ids.map IntrinsicId.handle == IntrinsicIdentity.names.toList)
    "the closed intrinsic IDs do not enumerate the generated catalog in order"
  require (ids.eraseDups == ids) "the closed intrinsic ID table contains duplicates"
  for id in ids do
    require (IntrinsicId.ofHandle? id.handle == some id)
      s!"the fixed intrinsic lookup did not round-trip {id.handle}"
    require (SpecRealm.addresses.get? id.handle).isSome
      s!"the fixed intrinsic ID has no heap address: {id.handle}"
  let computedPath := s!"{IntegerViewKind.uint8.name}.prototype"
  match SpecRealm.addrPathChecked computedPath with
  | .ok address => do
      require (address == integerViewProto .uint8)
        "the computed typed-array prototype path resolved to the wrong address"
  | .error reason => throw (IO.userError s!"the computed typed-array path failed: {reason}")
  require (match SpecRealm.propertiesPathChecked computedPath with
      | .ok props => props.map Prod.fst ==
          (SpecRealm.propertiesFixed IntrinsicId.«%Uint8Array.prototype%»).map Prod.fst
      | .error _ => false)
    "the computed typed-array property path did not resolve to its generated row"
  require (SpecRealm.materializePathChecked computedPath matches .ok _)
    "the computed typed-array materialization path did not resolve to its generated row"
  require (match SpecRealm.propertiesPathChecked "Array.prototype" with
      | .ok props => props.map Prod.fst ==
          (SpecRealm.propertiesFixed IntrinsicId.«%Array.prototype%»).map Prod.fst
      | .error _ => false)
    "the computed Array.prototype properties did not resolve to its generated row"
  require (match SpecRealm.materializePathChecked "Array.prototype" with
      | .error reason => reason == "spec object %Array.prototype% needs its hand-written object (`aliases`)"
      | .ok _ => false)
    "checked materialization did not explain that Array.prototype needs its hand-written object"
  match SpecRealm.addrPathChecked "MissingIntrinsic" with
  | .error reason =>
      require (reason == "unknown intrinsic path %MissingIntrinsic% in the generated catalog")
        "an unknown computed intrinsic path did not return a useful error"
  | .ok _ => throw (IO.userError "an unknown computed intrinsic path resolved successfully")
  require ((SpecRealm.propertiesPathChecked "MissingIntrinsic" matches .error _) &&
      (SpecRealm.materializePathChecked "MissingIntrinsic" matches .error _))
    "an unknown computed intrinsic path did not fail for property/materialization lookup"

def main : IO Unit := do
  checkAddresses
  checkNames
  checkFixedIds
  let read := fun (writable configurable : Bool) =>
    let prop := SpecRealm.Property.data (.str "x") (.number 0) writable true configurable
    SpecRealm.fixedNumber? [⟨"obj", none, true, .ordinary, [prop]⟩] "obj" "x"
  require (read false false == some 0) "enumerability does not affect a fixed data property"
  require (read true false == none) "a writable property can be assigned"
  require (read false true == none) "a configurable property can be redefined"
  let arrayIterator := builtins[arrayIteratorProto.index]!
  let arrayIteratorNextAddr := SpecRealm.addrFixed IntrinsicId.«%ArrayIteratorPrototype.next%»
  let arrayIteratorNext := builtins[arrayIteratorNextAddr.index]!
  require (arrayIterator.proto == some iteratorProto)
    "%ArrayIteratorPrototype% must use the spec prototype link"
  require (arrayIterator.props.lookup (.str "next") ==
      some (Property.data (.obj arrayIteratorNextAddr) true false true))
    "%ArrayIteratorPrototype%.next must reference its spec intrinsic object"
  require (arrayIterator.props.lookup (.symbol (.wellKnown .toStringTag)) ==
      some (Property.data (.str "Array Iterator") false false true))
    "%ArrayIteratorPrototype% must retain its spec tag descriptor"
  require (arrayIteratorNext.props.lookup (.str "name") ==
      some (Property.data (.str "next") false false true))
    "the saved Array Iterator next function must keep its spec name"
  require (match arrayIteratorNext.code with
      | some (.host (.intrinsic .«%ArrayIteratorPrototype.next%»)) => true
      | _ => false)
    "the spec next function must retain its modeled host behavior"
  -- A fresh object's own keys are its row's, after a built-in function's "length" and "name".
  for o in SpecRealm.fresh do
    let obj := builtins[(SpecRealm.addr o.id).index]!
    let keys := o.properties.map fun
      | SpecRealm.Property.data key .. | .accessor key .. => key.toPropertyKey
    require ((obj.props.map (·.1)).drop (obj.props.length - keys.length) == keys) s!"{o.id} lost a property"
  let object := builtins[(SpecRealm.addrFixed IntrinsicId.«%Object%»).index]!
  require (match object.code with | some (.host name) => name == IntrinsicName.object | _ => false) "%Object% must dispatch on its intrinsic name"
  require (object.props.lookup (.str "prototype") == some (Property.data (.obj objectProto) false false false))
    "%Object%.prototype must be the hand-written %Object.prototype%"
  let string := builtins[(SpecRealm.addrFixed IntrinsicId.«%String%»).index]!
  require (string.props.lookup (.str "prototype") ==
      some (Property.data (.obj SpecRealm.stringPrototype) false false false))
    "string primitives and %String%.prototype must share the same object"
  let global := builtins[globalObject.index]!
  let objectConstructor := SpecRealm.addrFixed IntrinsicId.«%Object%»
  require (global.props.lookup (.str "Object") ==
      some (Property.data (.obj objectConstructor) true false true))
    "the global Object binding must hold %Object%"
  require (global.props.lookup (.str "globalThis") == some (Property.data (.obj globalObject) true false true))
    "globalThis must be the global object"
  for kind in IntegerViewKind.all do
    -- The runtime computes offsets from kind.width, independently of
    -- the two descriptors supplied by the pinned table.
    for slot in [integerViewConstructor kind, integerViewProto kind] do
      let obj := builtins[slot.index]!
      require (obj.props.lookup (.str "BYTES_PER_ELEMENT") ==
          some (.data (.num (Float.ofNat kind.width)) false false false))
        s!"{kind.name} storage width differs from the spec descriptor"
    require (global.props.lookup (.str kind.name) ==
        some (Property.data (.obj (integerViewConstructor kind)) true false true))
      s!"the global {kind.name} binding must use its realm constructor"
  let species := builtins[(SpecRealm.addrFixed IntrinsicId.«%Symbol%»).index]!.props.lookup (.str "species")
  require (species == some (Property.data (.symbol (.wellKnown .species)) false false false))
    "Symbol.species must be present though no program can use it as a key"

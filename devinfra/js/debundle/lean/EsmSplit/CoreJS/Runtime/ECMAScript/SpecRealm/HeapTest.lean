module

import EsmSplit.CoreJS.Realm

public section

open CoreJS

private def require (condition : Bool) (message : String) : IO Unit :=
  unless condition do
    throw (IO.userError message)

private def hasIntegerViewConstructorAddress
    (table : Std.HashMap SpecRealm.Id Addr) (kind : IntegerViewKind) : Bool :=
  table.get? (IntrinsicName.ofPath kind.name) == some (integerViewConstructor kind)

def main : IO Unit := do
  let ids := SpecRealm.objects.map (·.id)
  for (id, _) in SpecRealm.aliases do
    require (ids.contains id) s!"alias {id} names no spec intrinsic"
  require (builtins.size == SpecRealm.freshBase + SpecRealm.fresh.length)
    "the spec intrinsics must follow the hand-written realm"
  for o in SpecRealm.objects do
    let a := SpecRealm.addr o.id
    require (a.region == 0 && a.index < builtins.size) s!"{o.id} is outside the initial heap"
  let arrayIterator := builtins[arrayIteratorProto.index]!
  let arrayIteratorNextAddr := SpecRealm.addr "%ArrayIteratorPrototype.next%"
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
      | some (.host "ArrayIterator.prototype.next") => true
      | _ => false)
    "the spec next function must retain its modeled host behavior"
  -- A fresh object's own keys are its row's, after a built-in function's "length" and "name".
  for o in SpecRealm.fresh do
    let obj := builtins[(SpecRealm.addr o.id).index]!
    let keys := o.properties.map fun
      | SpecRealm.Property.data key .. | .accessor key .. => key.toPropertyKey
    require ((obj.props.map (·.1)).drop (obj.props.length - keys.length) == keys) s!"{o.id} lost a property"
  let object := builtins[(SpecRealm.addr "%Object%").index]!
  require (match object.code with | some (.host name) => name == "%Object%" | _ => false) "%Object% must dispatch on its intrinsic name"
  require (object.props.lookup (.str "prototype") == some (Property.data (.obj objectProto) false false false))
    "%Object%.prototype must be the hand-written %Object.prototype%"
  let global := builtins[globalObject.index]!
  require (global.props.lookup (.str "Object") == some (Property.data (.obj (SpecRealm.addr "%Object%")) true false true))
    "the global Object binding must hold %Object%"
  require (global.props.lookup (.str "globalThis") == some (Property.data (.obj globalObject) true false true))
    "globalThis must be the global object"
  for kind in IntegerViewKind.all do
    require (hasIntegerViewConstructorAddress SpecRealm.addresses kind)
      s!"the generated address table does not resolve {kind.name} to its realm constructor"
    let expected := integerViewConstructor kind
    let wrong := if integerViewProto kind == expected then objectProto else integerViewProto kind
    let mismatched := SpecRealm.addresses.insert (IntrinsicName.ofPath kind.name) wrong
    require (!hasIntegerViewConstructorAddress mismatched kind)
      s!"the address check did not detect a mismatched {kind.name} entry"
    require (global.props.lookup (.str kind.name) ==
        some (Property.data (.obj (integerViewConstructor kind)) true false true))
      s!"the global {kind.name} binding must use its realm constructor"
  let species := builtins[(SpecRealm.addr "%Symbol%").index]!.props.lookup (.str "species")
  require (species == some (Property.data (.symbol (.wellKnown .species)) false false false))
    "Symbol.species must be present though no program can use it as a key"

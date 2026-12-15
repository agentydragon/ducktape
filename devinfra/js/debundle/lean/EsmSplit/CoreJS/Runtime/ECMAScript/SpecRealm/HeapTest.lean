module

import EsmSplit.CoreJS.Realm

public section

open CoreJS

private def require (condition : Bool) (message : String) : IO Unit :=
  unless condition do
    throw (IO.userError message)

def main : IO Unit := do
  let ids := SpecRealm.objects.map (·.id)
  for (id, _) in SpecRealm.aliases do
    require (ids.contains id) s!"alias {id} names no spec intrinsic"
  require (builtins.size == SpecRealm.freshBase + SpecRealm.fresh.length)
    "the spec intrinsics must follow the hand-written realm"
  for o in SpecRealm.objects do
    let a := SpecRealm.addr o.id
    require (a.region == 0 && a.index < builtins.size) s!"{o.id} is outside the initial heap"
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
    require (global.props.lookup (.str kind.name) ==
        some (Property.data (.obj (integerViewConstructor kind)) true false true))
      s!"the global {kind.name} binding must use its realm constructor"
  let species := builtins[(SpecRealm.addr "%Symbol%").index]!.props.lookup (.str "species")
  require (species == some (Property.data (.symbol (.wellKnown .species)) false false false))
    "Symbol.species must be present though no program can use it as a key"

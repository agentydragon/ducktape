module

public import CoreJS.Preserve.Data
public import CoreJS.Runtime.ECMAScript.Function.Prototypes
public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import CoreJS.Runtime.ECMAScript.String.Iterator

public section

/-! # Intrinsics are in region 0 -/

namespace CoreJS

section realm

local macro "region_zero " x:ident args:ident* : command =>
  `(@[grind =] theorem $(Lean.mkIdent (x.getId ++ `region_zero)) : ($x $args*).region = 0 := by
      first | rfl | (unfold $x:ident; repeat' split) <;> rfl)

region_zero objectProto
region_zero functionProto
region_zero arrayProto
region_zero asyncFunctionProto
region_zero iteratorProto
region_zero generatorProto
region_zero generatorFunctionProto
region_zero asyncIteratorProto
region_zero asyncGeneratorProto
region_zero asyncGeneratorFunctionProto
region_zero regexpProto
region_zero arrayIteratorProto
region_zero mapIteratorProto
region_zero integerViewBase
region_zero errorProto
region_zero promiseProto
region_zero globalObject
region_zero functionToString
region_zero SpecRealm.stringPrototype
region_zero SpecRealm.stringIteratorPrototype
variable (kind : IntegerViewKind) (collection : CollectionKind) (f : Func) (funcKind : FuncKind)
  (node : Bool) (error : Option NativeErrorKind)
region_zero integerViewProto kind
region_zero integerViewConstructor kind
region_zero collectionProto collection
region_zero Func.intrinsicProto f
region_zero FuncKind.instanceProto funcKind
region_zero errorFamilyProto node error
region_zero errorFamilyCtor node error

end realm

theorem Error.prototype?.region_zero {snapshot : Option ErrorRealmSnapshot} {kind : Option NativeErrorKind} {proto : Addr}
    (found : prototype? snapshot kind = some proto) : proto.region = 0 := prototype_region found
grind_pattern Error.prototype?.region_zero => Error.prototype? snapshot kind, some proto

end CoreJS

end

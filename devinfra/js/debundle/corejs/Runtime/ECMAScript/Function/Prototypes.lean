module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial function, iterator, and generator prototypes. -/

namespace CoreJS

@[match_pattern] abbrev Iterator.prototypeIteratorHandle : HostIdentity := .intrinsic .«%Iterator.prototype[%Symbol.iterator%]%»
@[match_pattern] abbrev Function.prototypeHandle : HostIdentity := .intrinsic .«%Function.prototype%»
@[match_pattern] abbrev Function.prototypeApplyHandle : HostIdentity := .intrinsic .«%Function.prototype.apply%»
@[match_pattern] abbrev Function.prototypeBindHandle : HostIdentity := .intrinsic .«%Function.prototype.bind%»
@[match_pattern] abbrev Function.prototypeCallHandle : HostIdentity := IntrinsicName.functionCall

def FuncKind.hasOwnPrototype : FuncKind → Bool
  | .normal | .generator | .asyncGenerator => true
  | _ => false

def FuncKind.instanceProto : FuncKind → Addr
  | .generator => generatorProto
  | .asyncGenerator => asyncGeneratorProto
  | _ => objectProto

def Func.intrinsicProto (f : Func) : Addr :=
  if f.kind.isAsync then asyncFunctionProto
  else
    if f.kind == .asyncGenerator then asyncGeneratorFunctionProto
    else if f.kind == .generator then generatorFunctionProto else functionProto

def functionPrototype : Obj :=
  { proto := some objectProto, code := some (.host Function.prototypeHandle),
    props := nativeFunctionProperties "" 0 ++ SpecRealm.propertiesFixed .«%Function.prototype%» }

def functionToStringObject : Obj :=
  { proto := some functionProto, code := some (.host IntrinsicName.functionPrototypeToString),
    props := nativeFunctionProperties "toString" 0 }

def asyncFunctionPrototype : Obj :=
  { proto := some functionProto, props := SpecRealm.propertiesFixed .«%AsyncFunction.prototype%» }

def iteratorPrototype : Obj :=
  { proto := some objectProto, props := SpecRealm.propertiesFixed .«%Iterator.prototype%» }

def generatorPrototype : Obj :=
  { proto := some iteratorProto, props := SpecRealm.propertiesFixed .«%GeneratorFunction.prototype.prototype%» }

def generatorFunctionPrototype : Obj :=
  { proto := some functionProto, props := SpecRealm.propertiesFixed .«%GeneratorFunction.prototype%» }

def asyncIteratorPrototype : Obj :=
  { proto := some objectProto, props := SpecRealm.propertiesFixed .«%AsyncIteratorPrototype%» }

def asyncGeneratorPrototype : Obj :=
  { proto := some asyncIteratorProto, props := SpecRealm.propertiesFixed .«%AsyncGeneratorFunction.prototype.prototype%» }

def asyncGeneratorFunctionPrototype : Obj :=
  { proto := some functionProto, props := SpecRealm.propertiesFixed .«%AsyncGeneratorFunction.prototype%» }

end CoreJS

end

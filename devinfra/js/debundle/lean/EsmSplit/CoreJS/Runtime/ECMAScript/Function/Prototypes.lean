module

public import EsmSplit.CoreJS.RealmLayout

@[expose] public section

/-! The initial function, iterator, and generator prototypes. -/

namespace CoreJS

@[match_pattern] abbrev Iterator.prototypeIteratorHandle : String := "%Iterator.prototype[Symbol.iterator]%"
@[match_pattern] abbrev Function.prototypeHandle : String := "%Function.prototype%"
@[match_pattern] abbrev Function.prototypeApplyHandle : String := "Function.prototype.apply"
@[match_pattern] abbrev Function.prototypeBindHandle : String := "Function.prototype.bind"
@[match_pattern] abbrev Function.prototypeCallHandle : String := IntrinsicName.functionCall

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
  { proto := some objectProto, code := some (.host "Function.prototype"),
    props :=
      [(PropertyKey.str "length", Property.data (.num 0) false false true),
          ("name", .data (.str "") false false true),
          (.wellKnownSymbol .hasInstance,
            .data (.host "Function.prototype[Symbol.hasInstance]") false false false),
          hostAccessor "Function.prototype" "arguments",
          hostAccessor "Function.prototype" "caller"] ++
        [intrinsicLink "apply" (.member "Function.prototype" "apply"),
          intrinsicLink "bind" (.member "Function.prototype" "bind"),
          intrinsicLink "call" (.member "Function.prototype" "call"),
          intrinsicLink "constructor" .function,
          (PropertyKey.str "toString", Property.data (.obj functionToString) true false true)] }

def functionToStringObject : Obj :=
  { proto := some functionProto, code := some (.host IntrinsicName.functionPrototypeToString),
    props := nativeFunctionProperties "toString" 0 }

/-- Own properties of %AsyncFunction.prototype%. -/
def asyncFunctionPrototype : Obj :=
  { proto := some functionProto,
    props :=
      [("constructor", .data (.host "AsyncFunction") false false true), stringTag "AsyncFunction"] }

def hostTagAccessor : PropertyKey × Property :=
  (.wellKnownSymbol .toStringTag,
    .accessor (.host "get Iterator.prototype[Symbol.toStringTag]")
      (.host "set Iterator.prototype[Symbol.toStringTag]") false true)

/-- The modeled properties on the synchronous generator prototype chain. -/
def iteratorPrototype : Obj :=
  { proto := some objectProto,
    props :=
      [hostAccessor "Iterator.prototype" "constructor"] ++
        hostMembers "Iterator.prototype"
          ["reduce", "toArray", "forEach", "some", "every", "find", "map", "filter", "take", "drop",
            "flatMap"] ++
        [hostIterator Iterator.prototypeIteratorHandle, hostTagAccessor] }

def generatorBase (parent fn : Addr) (brand : String) : Obj :=
  { proto := some parent,
    props :=
      [(PropertyKey.str "constructor", Property.data (.obj fn) false false true)] ++
        hostMembers (brand ++ ".prototype") ["next", "return", "throw"] ++
        [stringTag brand] }

def generatorFunctionBase (parent : Addr) (name : String) : Obj :=
  { proto := some functionProto,
    props :=
      [("prototype", .data (.obj parent) false false true),
        ("constructor", .data (.host name) false false true), stringTag name] }

def generatorPrototype :=
  generatorBase iteratorProto generatorFunctionProto "Generator"

def generatorFunctionPrototype :=
  generatorFunctionBase generatorProto "GeneratorFunction"

def asyncIteratorPrototype : Obj :=
  { proto := some objectProto, props := [] }

def asyncGeneratorPrototype :=
  generatorBase asyncIteratorProto asyncGeneratorFunctionProto "AsyncGenerator"

def asyncGeneratorFunctionPrototype :=
  generatorFunctionBase asyncGeneratorProto "AsyncGeneratorFunction"

end CoreJS

end

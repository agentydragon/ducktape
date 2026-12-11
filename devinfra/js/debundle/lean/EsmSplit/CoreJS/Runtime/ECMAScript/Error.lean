module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

/-! The standard Error and NativeError identities and property layouts. -/

namespace CoreJS

@[match_pattern] abbrev Error.identity : String := "%Error%"
@[match_pattern] abbrev Error.prototypeHandle : String := "%Error.prototype%"
@[match_pattern] abbrev Error.prototypeToStringHandle : String := "Error.prototype.toString"
@[match_pattern] abbrev Error.isErrorHandle : String := "Error.isError"

/-- NativeError constructors observed in the startup realm.
[NativeError object structure](https://tc39.es/ecma262/#sec-nativeerror-object-structure). -/
inductive NativeErrorKind where
  | range | type
  deriving DecidableEq, BEq, Repr

def NativeErrorKind.all : List NativeErrorKind := [.range, .type]

def NativeErrorKind.name : NativeErrorKind → String
  | .range => "RangeError"
  | .type => "TypeError"

def NativeErrorKind.identity (kind : NativeErrorKind) : String := (IntrinsicIdentity.constructor kind.name).handle

/-- The standard own properties of %Error.prototype%, with its realm-specific
parent and constructor supplied by the caller. -/
def errorPrototypeFor (objectPrototype : Addr) (constructor : Val) : Obj :=
  { proto := some objectPrototype,
    props :=
      [("constructor", .data constructor true false true),
        ("name", .data (.str "Error") true false true),
        ("message", .data (.str "") true false true),
        intrinsicLink "toString" (.member "Error.prototype" "toString")] }

/-- The standard own properties of %Error%, with its realm-specific parent and
prototype supplied by the caller. Calling or constructing it remains opaque. -/
def errorConstructorFor (functionPrototype prototype : Addr) : Obj :=
  { proto := some functionPrototype, code := some (.host Error.identity),
    props :=
      [(.str "length", .data (.num 1) false false true),
        (.str "name", .data (.str "Error") false false true),
        (.str "prototype", .data (.obj prototype) false false false)] }

/-- Standard own properties of a NativeError prototype, parameterized by the
realm's Error prototype and corresponding constructor identity. -/
def nativeErrorPrototypeFor (errorPrototype nativeErrorConstructor : Addr)
    (kind : NativeErrorKind) : Obj :=
  { proto := some errorPrototype,
    props :=
      [constructorLink nativeErrorConstructor,
        ("name", .data (.str kind.name) true false true),
        ("message", .data (.str "") true false true)] }

/-- Standard own properties of a NativeError constructor, parameterized by the
realm's Error constructor and corresponding prototype. -/
def nativeErrorConstructorFor (errorConstructor prototype : Addr)
    (kind : NativeErrorKind) : Obj :=
  { proto := some errorConstructor, code := some (.host kind.identity),
    props := nativeFunctionProperties kind.name 1 ++ [fixedProperty "prototype" (.obj prototype)] }

end CoreJS

end

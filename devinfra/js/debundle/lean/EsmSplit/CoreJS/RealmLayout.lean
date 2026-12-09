module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

/-! Stable addresses reserved in the initial CoreJS heap. -/

namespace CoreJS

/-- The ordinary-object root in the initial realm heap. -/
def objectProto : Addr :=
  ⟨0, 0⟩

def functionProto : Addr :=
  ⟨0, 1⟩

def arrayProto : Addr :=
  ⟨0, 2⟩

def asyncFunctionProto : Addr :=
  ⟨0, 3⟩

def iteratorProto : Addr :=
  ⟨0, 4⟩

def generatorProto : Addr :=
  ⟨0, 5⟩

def generatorFunctionProto : Addr :=
  ⟨0, 6⟩

def asyncIteratorProto : Addr :=
  ⟨0, 7⟩

def asyncGeneratorProto : Addr :=
  ⟨0, 8⟩

def asyncGeneratorFunctionProto : Addr :=
  ⟨0, 9⟩

def regexpProto : Addr :=
  ⟨0, 10⟩

/-- Getters in the string-key order of the modeled realm. Their function objects
follow %RegExp.prototype% in the intrinsic heap. -/
def regexpGetters : List (String × RegExpGetter) :=
  [("dotAll", .flag 's'), ("flags", .flags), ("global", .flag 'g'), ("hasIndices", .flag 'd'),
    ("ignoreCase", .flag 'i'), ("multiline", .flag 'm'), ("source", .source), ("sticky", .flag 'y'),
    ("unicode", .flag 'u'), ("unicodeSets", .flag 'v')]

def arrayIteratorProto : Addr :=
  ⟨0, regexpProto.index + 1 + regexpGetters.length⟩

/-- NativeError constructors observed in the startup realm.
[NativeError object structure](https://tc39.es/ecma262/#sec-nativeerror-object-structure). -/
inductive NativeErrorKind where
  | range | type
  deriving DecidableEq, BEq, Repr

def NativeErrorKind.all : List NativeErrorKind := [.range, .type]

def NativeErrorKind.name : NativeErrorKind → String
  | .range => "RangeError"
  | .type => "TypeError"

def NativeErrorKind.identity (k : NativeErrorKind) : String := "%" ++ k.name ++ "%"

/-- Slots reserved after the existing prototype objects. The global object is host-owned. -/
inductive RealmSlot where
  | errorPrototype
  | errorConstructor
  | globalObject
  | promisePrototype
  | collectionPrototype (k : CollectionKind)
  | chromiumErrorPrototype
  | chromiumErrorConstructor
  | domExceptionPrototype
  | domExceptionConstructor
  | integerViewBase
  | integerViewBaseConstructor
  | integerViewPrototype (kind : IntegerViewKind)
  | integerViewConstructor (kind : IntegerViewKind)
  | nativeErrorPrototype (kind : NativeErrorKind)
  | nativeErrorConstructor (kind : NativeErrorKind)
  | mapIteratorPrototype
  | objectConstructorLink
  deriving DecidableEq, BEq, Repr

/-- The same ordered list determines addresses and materializes the corresponding objects. -/
def realmSlots : List RealmSlot :=
  [.errorPrototype, .errorConstructor, .globalObject, .promisePrototype] ++
    CollectionKind.all.map .collectionPrototype ++
    [.chromiumErrorPrototype, .chromiumErrorConstructor, .domExceptionPrototype, .domExceptionConstructor,
      .integerViewBase, .integerViewBaseConstructor] ++
    IntegerViewKind.all.map .integerViewPrototype ++ IntegerViewKind.all.map .integerViewConstructor ++
    NativeErrorKind.all.map .nativeErrorPrototype ++ NativeErrorKind.all.map .nativeErrorConstructor ++ [.mapIteratorPrototype, .objectConstructorLink]

def realmSlotAddr (slot : RealmSlot) (_present : realmSlots.contains slot = true) : Addr :=
  ⟨0, arrayIteratorProto.index + 1 + realmSlots.idxOf slot⟩

def integerViewBase : Addr := realmSlotAddr .integerViewBase (by decide)

def integerViewBaseConstructor : Addr := realmSlotAddr .integerViewBaseConstructor (by decide)

def integerViewProto (kind : IntegerViewKind) : Addr :=
  realmSlotAddr (.integerViewPrototype kind) (by cases kind <;> decide)

def integerViewConstructor (kind : IntegerViewKind) : Addr :=
  realmSlotAddr (.integerViewConstructor kind) (by cases kind <;> decide)

def errorProto : Addr :=
  realmSlotAddr .errorPrototype (by decide)

def errorConstructor : Addr :=
  realmSlotAddr .errorConstructor (by decide)

/-- An empty synthetic global object. Hosts must supply a complete snapshot before use. -/
def globalObject : Addr :=
  realmSlotAddr .globalObject (by decide)

def promiseProto : Addr :=
  realmSlotAddr .promisePrototype (by decide)

def collectionProto (k : CollectionKind) : Addr :=
  realmSlotAddr (.collectionPrototype k) (by cases k <;> decide)

def chromiumErrorProto : Addr :=
  realmSlotAddr .chromiumErrorPrototype (by decide)

def chromiumErrorConstructor : Addr :=
  realmSlotAddr .chromiumErrorConstructor (by decide)

def nativeErrorProto (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.nativeErrorPrototype kind) (by cases kind <;> decide)

def nativeErrorConstructor (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.nativeErrorConstructor kind) (by cases kind <;> decide)

def domExceptionProto : Addr :=
  realmSlotAddr .domExceptionPrototype (by decide)

def domExceptionConstructor : Addr :=
  realmSlotAddr .domExceptionConstructor (by decide)

/-- A prototype-chain link to the host-owned %Object% constructor.
The slot carries the constructor identity while its properties stay host-owned. -/
def objectConstructorLink : Addr := realmSlotAddr .objectConstructorLink (by decide)

/-- Decode a prototype link when JavaScript observes the parent value. -/
def prototypeValue (parent : Addr) : Val :=
  if parent == objectConstructorLink then .host IntrinsicName.object else .obj parent

def mapIteratorProto : Addr := realmSlotAddr .mapIteratorPrototype (by decide)

end CoreJS

end

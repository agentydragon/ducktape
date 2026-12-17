module

public import EsmSplit.CoreJS.ObjectModel
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error
public import EsmSplit.CoreJS.Runtime.Web.DOMException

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

/-- The extra Error-family objects supplied by the Chromium snapshot. -/
inductive ChromiumRealmSlot where
  | errorPrototype
  | errorConstructor
  | domExceptionPrototype
  | domExceptionConstructor
  | nativeErrorPrototype (kind : NativeErrorKind)
  | nativeErrorConstructor (kind : NativeErrorKind)
  deriving DecidableEq, BEq, Repr

/-- Slots reserved after the existing prototype objects. -/
inductive RealmSlot where
  | errorPrototype
  | errorConstructor
  | globalObject
  | promisePrototype
  | collectionPrototype (k : CollectionKind)
  | chromium (slot : ChromiumRealmSlot)
  | errorFamilyProto (node : Bool) (kind : Option NativeErrorKind)
  | errorFamilyCtor (node : Bool) (kind : Option NativeErrorKind)
  | integerViewBase
  | integerViewBaseConstructor
  | integerViewPrototype (kind : IntegerViewKind)
  | integerViewConstructor (kind : IntegerViewKind)
  | mapIteratorPrototype
  | objectConstructorLink
  | errorConstructorLink
  | domExceptionConstructorLink
  | domExceptionHostPrototype
  | functionToString
  | mapConstructorLink
  | setConstructorLink
  deriving DecidableEq, BEq, Repr

/-- The same ordered list determines addresses and materializes the corresponding objects. -/
def realmSlots : List RealmSlot :=
  [.errorPrototype, .errorConstructor, .globalObject, .promisePrototype] ++
    CollectionKind.all.map .collectionPrototype ++
    [.chromium .errorPrototype, .chromium .errorConstructor, .chromium .domExceptionPrototype,
      .chromium .domExceptionConstructor, .integerViewBase, .integerViewBaseConstructor] ++
    IntegerViewKind.all.map .integerViewPrototype ++ IntegerViewKind.all.map .integerViewConstructor ++
    NativeErrorKind.all.map (fun kind => .chromium (.nativeErrorPrototype kind)) ++
    NativeErrorKind.all.map (fun kind => .chromium (.nativeErrorConstructor kind)) ++
    [.mapIteratorPrototype, .objectConstructorLink, .functionToString, .errorConstructorLink,
      .domExceptionConstructorLink, .domExceptionHostPrototype] ++
    ([false, true].flatMap fun node =>
      (none :: NativeErrorKind.all.map some).flatMap fun kind =>
        [.errorFamilyProto node kind, .errorFamilyCtor node kind]) ++
    [.mapConstructorLink, .setConstructorLink]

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

/-- The realm's global object, with the properties ECMA-262 gives it (`SpecRealm.globalObjectObj`). -/
def globalObject : Addr :=
  realmSlotAddr .globalObject (by decide)

def promiseProto : Addr :=
  realmSlotAddr .promisePrototype (by decide)

def collectionProto (k : CollectionKind) : Addr :=
  realmSlotAddr (.collectionPrototype k) (by cases k <;> decide)

/-- Both non-browser families are reserved in the same initial heap. This
keeps linking independent of which world will read the Error binding. -/
def errorFamilyProto (node : Bool) (kind : Option NativeErrorKind) : Addr :=
  realmSlotAddr (.errorFamilyProto node kind) (by
    cases node <;> cases kind <;> first | decide | rename_i k; cases k <;> decide)

def errorFamilyCtor (node : Bool) (kind : Option NativeErrorKind) : Addr :=
  realmSlotAddr (.errorFamilyCtor node kind) (by
    cases node <;> cases kind <;> first | decide | rename_i k; cases k <;> decide)

def chromiumErrorProto : Addr :=
  realmSlotAddr (.chromium .errorPrototype) (by decide)

def chromiumErrorConstructor : Addr :=
  realmSlotAddr (.chromium .errorConstructor) (by decide)

def nativeErrorProto (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.chromium (.nativeErrorPrototype kind)) (by cases kind <;> decide)

def nativeErrorConstructor (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.chromium (.nativeErrorConstructor kind)) (by cases kind <;> decide)

def domExceptionProto : Addr :=
  realmSlotAddr (.chromium .domExceptionPrototype) (by decide)

def domExceptionConstructor : Addr :=
  realmSlotAddr (.chromium .domExceptionConstructor) (by decide)

/-- A prototype-chain link to the host-owned %Object% constructor.
The slot carries the constructor identity while its properties stay host-owned. -/
def objectConstructorLink : Addr := realmSlotAddr .objectConstructorLink (by decide)

def functionToString : Addr := realmSlotAddr .functionToString (by decide)

/-- A prototype-chain link to the host DOMException constructor. -/
def domExceptionConstructorLink : Addr := realmSlotAddr .domExceptionConstructorLink (by decide)

/-- The observed DOMException prototype in a standard Window world. -/
def domExceptionHostProto : Addr := realmSlotAddr .domExceptionHostPrototype (by decide)

/-- A prototype-chain link to the host-owned %Error% constructor. -/
def errorConstructorLink : Addr := realmSlotAddr .errorConstructorLink (by decide)

/-- Links for the host-owned collection constructors. Their instance
prototypes are separate mutable objects (`collectionProto`). -/
def mapConstructorLink : Addr := realmSlotAddr .mapConstructorLink (by decide)
def setConstructorLink : Addr := realmSlotAddr .setConstructorLink (by decide)

/-- Decode a prototype link when JavaScript observes the parent value. -/
def prototypeValue (parent : Addr) : Val :=
  if parent == objectConstructorLink then .host IntrinsicName.object
  else if parent == domExceptionConstructorLink then .host DOMException.identity
  else if parent == errorConstructorLink then .host Error.identity
  else if parent == mapConstructorLink then .host (IntrinsicName.ofPath "Map")
  else if parent == setConstructorLink then .host (IntrinsicName.ofPath "Set")
  else .obj parent

def mapIteratorProto : Addr := realmSlotAddr .mapIteratorPrototype (by decide)

end CoreJS

end

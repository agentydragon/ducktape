module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Prototypes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Prototypes
public import EsmSplit.CoreJS.Runtime.Web.Realm

@[expose] public section

/-! Initial objects for a fresh CoreJS realm. -/

namespace CoreJS

/-- Materialize the reserved slots in the same order used by `realmSlotAddr`. -/
def realmSlotObject : RealmSlot → Obj
  | .objectConstructorLink => { proto := some functionProto, code := some (.host IntrinsicName.object), props := [] }
  | .domExceptionConstructorLink => { proto := some functionProto, code := some (.host DOMException.identity), props := [] }
  | .domExceptionHostPrototype => domExceptionPrototypeFor errorProto (.host DOMException.identity)
  | .errorConstructorLink => { proto := some functionProto, code := some (.host Error.identity), props := [] }
  | .mapConstructorLink => { proto := some functionProto, code := some (.host CollectionKind.map.identity), props := [] }
  | .setConstructorLink => { proto := some functionProto, code := some (.host CollectionKind.set.identity), props := [] }
  | .functionToString => functionToStringObject
  | .mapIteratorPrototype => mapIteratorPrototype
  | .errorPrototype => errorPrototypeFor objectProto (.host Error.identity)
  | .errorConstructor => errorConstructorFor functionProto errorProto
  | .globalObject => SpecRealm.globalObjectObj
  | .promisePrototype => Promise.prototype objectProto
  | .collectionPrototype k => collectionPrototype k
  | .chromium slot => chromiumRealmSlotObject slot
  | .errorFamilyProto node none => errorPrototypeFor objectProto (.obj (errorFamilyCtor node none))
  | .errorFamilyProto node (some k) =>
    nativeErrorPrototypeFor (errorFamilyProto node none) (errorFamilyCtor node (some k)) k
  | .errorFamilyCtor node none =>
    let ctor := errorConstructorFor functionProto (errorFamilyProto node none)
    if node then
      { ctor with props := ctor.props ++ [intrinsicLink "captureStackTrace" ⟨"Error.captureStackTrace"⟩,
          (.str "stackTraceLimit", .data (.num 10) true true true)] }
    else ctor
  | .errorFamilyCtor node (some k) =>
    nativeErrorConstructorFor (errorFamilyCtor node none) (errorFamilyProto node (some k)) k
  | .integerViewBase => integerViewBaseObject
  | .integerViewBaseConstructor => integerViewBaseConstructorObject
  | .integerViewPrototype kind => integerViewPrototypeObject kind
  | .integerViewConstructor kind => integerViewConstructorObject kind

/-- The intrinsic prototypes, with every member a value of the host. `Function.prototype` is itself callable. -/
def handWritten : Array Obj :=
  #[objectPrototype, functionPrototype, arrayPrototype,
      asyncFunctionPrototype, iteratorPrototype, generatorPrototype, generatorFunctionPrototype,
      asyncIteratorPrototype, asyncGeneratorPrototype, asyncGeneratorFunctionPrototype,
      regexpPrototype] ++
    (regexpGetters.map fun (k, g) => regexpGetterObject k g).toArray ++
    #[arrayIteratorPrototype] ++
    (realmSlots.map realmSlotObject).toArray

theorem handWritten_size : handWritten.size = arrayIteratorProto.index + 1 + realmSlots.length := by decide

/-- Region 0 of the initial heap: the hand-written realm, then the spec intrinsics it lacks
(`SpecRealm.freshObjects`). -/
def builtins : Array Obj :=
  handWritten ++ SpecRealm.freshObjects

theorem builtins_getElem?_handWritten {i : Nat} (h : i < handWritten.size) : builtins[i]? = handWritten[i]? := by
  simp [builtins, Array.getElem?_append_left h]

example : realmSlots.eraseDups.length = realmSlots.length := by decide

example :
    errorProto ≠ errorConstructor ∧ errorProto ≠ globalObject ∧ errorConstructor ≠ globalObject := by
  decide

end CoreJS

end

module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Prototypes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExpPrototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrayPrototypes
public import EsmSplit.CoreJS.Runtime.Web.DOMException
public import EsmSplit.CoreJS.Runtime.Web.Error

@[expose] public section

/-! Initial objects for a fresh CoreJS realm. -/

namespace CoreJS

/-- Materialize the reserved slots in the same order used by `realmSlotAddr`. -/
def realmSlotObject : RealmSlot → Obj
  | .objectConstructorLink => { proto := some functionProto, code := some (.host IntrinsicName.object), props := [] }
  | .functionToString => functionToStringObject
  | .mapIteratorPrototype => mapIteratorPrototype
  | .errorPrototype => errorPrototypeFor objectProto (.host Error.identity)
  | .errorConstructor => errorConstructorFor functionProto errorProto
  | .globalObject => { proto := none, props := [] }
  | .promisePrototype => Promise.prototype objectProto
  | .collectionPrototype k => collectionPrototype k
  | .chromiumErrorPrototype => errorPrototypeFor objectProto (.obj chromiumErrorConstructor)
  | .chromiumErrorConstructor => chromiumErrorConstructorObjectFor functionProto chromiumErrorProto
  | .nativeErrorPrototype kind =>
    nativeErrorPrototypeFor chromiumErrorProto (nativeErrorConstructor kind) kind
  | .nativeErrorConstructor kind =>
    nativeErrorConstructorFor chromiumErrorConstructor (nativeErrorProto kind) kind
  | .domExceptionPrototype => domExceptionPrototypeFor chromiumErrorProto domExceptionConstructor
  | .domExceptionConstructor => domExceptionConstructorObjectFor functionProto domExceptionProto
  | .integerViewBase => integerViewBaseObject
  | .integerViewBaseConstructor => integerViewBaseConstructorObject
  | .integerViewPrototype kind => integerViewPrototypeObject kind
  | .integerViewConstructor kind => integerViewConstructorObject kind

/-- The intrinsic prototypes, with every member a value of the host. `Function.prototype` is itself callable. -/
def builtins : Array Obj :=
  #[objectPrototype, functionPrototype, arrayPrototype,
      asyncFunctionPrototype, iteratorPrototype, generatorPrototype, generatorFunctionPrototype,
      asyncIteratorPrototype, asyncGeneratorPrototype, asyncGeneratorFunctionPrototype,
      regexpPrototype] ++
    (regexpGetters.map fun (k, g) => regexpGetterObject k g).toArray ++
    #[arrayIteratorPrototype] ++
    (realmSlots.map realmSlotObject).toArray

example : builtins.size = arrayIteratorProto.index + 1 + realmSlots.length := by decide

example : realmSlots.eraseDups.length = realmSlots.length := by decide

example :
    errorProto ≠ errorConstructor ∧ errorProto ≠ globalObject ∧ errorConstructor ≠ globalObject := by
  decide

end CoreJS

end

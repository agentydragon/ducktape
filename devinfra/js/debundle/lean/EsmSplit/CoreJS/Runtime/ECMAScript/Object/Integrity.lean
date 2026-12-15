module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.State

@[expose] public section

/-! Integrity levels of modeled objects: [[PreventExtensions]], SetIntegrityLevel and TestIntegrityLevel. -/

namespace CoreJS

variable {W : World}

/-- SetIntegrityLevel(frozen) retains the value or accessor functions and the
enumerable flag of each own property. -/
def Property.freeze : Property → Property
  | .data v _ enumerable _ => .data v false enumerable false
  | .accessor g s enumerable _ => .accessor g s enumerable false
  | .unobserved => .unobserved
  | .named name _ enumerable _ => .named name false enumerable false

def Obj.freeze (o : Obj) : Obj :=
  {o with extensible := false, props := o.props.map fun (key, p) => (key, p.freeze)}

/-- SetIntegrityLevel(sealed) only clears the configurable flag. -/
def Property.seal : Property → Property
  | .data v writable enumerable _ => .data v writable enumerable false
  | .accessor g s enumerable _ => .accessor g s enumerable false
  | .unobserved => .unobserved
  | .named name writable enumerable _ => .named name writable enumerable false

def Obj.seal (o : Obj) : Obj :=
  {o with extensible := false, props := o.props.map fun (key, p) => (key, p.seal)}

/-- OrdinaryPreventExtensions (§10.1.4.1). -/
def Obj.preventExtensions (o : Obj) : Obj :=
  {o with extensible := false}

theorem Obj.withWrite_freeze (o : Obj) : Obj.withWrite Obj.freeze o = o.freeze := by
  have same (p : Property) : p.freeze.enumerable = p.enumerable := by cases p <;> rfl
  have shape : o.freeze.forInShape = o.forInShape := by
    simp [Obj.freeze, Obj.forInShape, List.map_map, Function.comp_def, same]
  unfold Obj.withWrite
  cases h : o.forInRevision with
  | none => rfl
  | some revision =>
    have proto : o.freeze.proto = o.proto := rfl
    simp only [proto, shape, bne_self_eq_false, Bool.false_or, Bool.false_eq_true, ↓reduceIte]
    cases o
    simp_all [Obj.freeze]

/-- Ordinary modeled objects keep their address. A primitive is already
frozen. Opaque objects may be proxies and stay on the host-call route. -/
def objectFreeze (arg : Val) : M W Val := do
  match arg with
  | .obj a =>
    let o ← getNonProxyObj a
    if o.hasUnobserved then unknown "freezing unobserved own properties"
    else if o.integerView.any (·.length != 0) then unknown "freezing a nonempty typed array"
    else
      writeObj a Obj.freeze
      pure arg
  | .host _ | .error .. => unknown "Object.freeze requires the opaque object's internal methods"
  | _ => pure arg

/-- The integrity intrinsics other than `Object.freeze`. The Reflect forms throw for a non-object where the Object
forms return their argument (or a fixed answer). -/
inductive IntegrityCall where
  | preventExtensions (reflect : Bool)
  | isExtensible (reflect : Bool)
  | seal
  | test (level : IntegrityLevel)

def IntegrityCall.ofIntrinsic? : String → Option IntegrityCall
  | Object.preventExtensionsHandle => some (.preventExtensions false)
  | IntrinsicName.reflectPreventExtensions => some (.preventExtensions true)
  | Object.isExtensibleHandle => some (.isExtensible false)
  | IntrinsicName.reflectIsExtensible => some (.isExtensible true)
  | Object.sealHandle => some .seal
  | Object.isSealedHandle => some (.test .sealed)
  | Object.isFrozenHandle => some (.test .frozen)
  | _ => none

/-- `Object.{preventExtensions,isExtensible,seal,isSealed,isFrozen}` (§20.1.2) and
`Reflect.{preventExtensions,isExtensible}` (§28.1) on ordinary objects. A Proxy target stays unknown, as do sealing
and testing a nonempty typed array, whose elements are not in `props`. -/
def integrityCall (call : IntegrityCall) (arg : Val) : M W Val := do
  match arg with
  | .obj a =>
    let o ← getNonProxyObj a
    match call with
    | .preventExtensions reflect =>
      writeObj a Obj.preventExtensions
      pure (if reflect then .bool true else arg)
    | .isExtensible _ => pure (.bool o.extensible)
    | .seal =>
      if o.hasUnobserved then unknown "sealing unobserved own properties"
      else if o.integerView.any (·.length != 0) then unknown "sealing a nonempty typed array"
      else
        writeObj a Obj.seal
        pure arg
    | .test level =>
      if o.hasUnobserved then unknown "testing integrity of unobserved own properties"
      else if o.integerView.any (·.length != 0) then unknown "testing the integrity of a nonempty typed array"
      else pure (.bool (o.testIntegrity level))
  | .host _ | .error .. => unknown "an integrity operation requires the opaque object's internal methods"
  | _ =>
    match call with
    | .preventExtensions true | .isExtensible true => Error.raiseType "Reflect target must be an object"
    | .preventExtensions false | .seal => pure arg
    | .isExtensible false => pure (.bool false)
    | .test _ => pure (.bool true)

end CoreJS

end

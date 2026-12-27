module

public import CoreJS.Preserve.Collection
public import CoreJS.Runtime.ECMAScript.Function.Instance
public import CoreJS.Runtime.ECMAScript.Object.Definition
public import CoreJS.Runtime.ECMAScript.Object.Integrity
public import CoreJS.Runtime.ECMAScript.Object.Reflection
public import CoreJS.Runtime.ECMAScript.RegExp.Operations
public import CoreJS.Runtime.ECMAScript.String.Operations
public import CoreJS.Runtime.ECMAScript.String.Replace
public import CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import CoreJS.Runtime.Property.ForIn

public section

/-! # `Keeps` for reflection, strings and regular expressions -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

attribute [local grind =] Obj.freeze Obj.seal Obj.preventExtensions regexpObject sparseArrayObject forInKeyTable

@[grind ←] private theorem visible_propertyKeyValue {key : PropertyKey} : Visible V (propertyKeyValue key) := by
  cases key <;> simp [propertyKeyValue]
@[grind ←] private theorem visible_freeze {p : Property} (h : Visible V p) : Visible V p.freeze := by
  cases p <;> simp_all [Property.freeze]
@[grind ←] private theorem visible_seal {p : Property} (h : Visible V p) : Visible V p.seal := by
  cases p <;> simp_all [Property.seal]
@[grind ←] private theorem visible_ownKeyValue {kind : OwnKeyKind} {key : PropertyKey} : Visible V (kind.value key) := by
  cases key <;> cases kind <;> simp [OwnKeyKind.value, PropertyKey.symbolValue?]
@[grind ←] private theorem visible_ownKeyValues {kind : OwnKeyKind} {o : Obj} : Visible V (kind.values o) :=
  .filterMap fun _ _ => visible_ownKeyValue
@[grind ←] private theorem visible_descriptorObject {p : Property} {shown : Val} (zero : V 0) (h : Visible V p)
    (hs : Visible V shown) : Visible V (p.descriptorObject shown) := by
  cases p <;> unfold Property.descriptorObject <;> grind (ematch := 16) (gen := 16)

/-! ## Runtime.ECMAScript.Function.Instance -/

keeps_rule ordinaryInstance
keeps_rule instanceOf

/-! ## Runtime.ECMAScript.Object.Definition -/

keeps_rule descriptorInput
@[grind ←] theorem visible_descFromFields {e c v w g st} (hv : Visible V v) (hg : Visible V g) (hs : Visible V st) :
    Visible V (Desc.fromFields? e c v w g st) := by
  unfold Desc.fromFields?
  split <;> grind

keeps_rule requireDesc
keeps_rule toDesc
keeps_rule definePropertiesKeys
keeps_rule definePropertiesOwnProperty
keeps_rule collectDefineProperties induction rest
keeps_rule definitionTarget
keeps_rule defineProperty
keeps_rule defineCollectedProperties induction rest
keeps_rule objectDefineProperties
keeps_rule objectCreate

/-! ## Runtime.ECMAScript.Object.Integrity -/

keeps_rule objectFreeze
keeps_rule integrityCall

/-! ## Runtime.ECMAScript.Object.Reflection -/

keeps_rule withKeyReflection
keeps_rule reflectedOwnKeys
keeps_rule fromPropertyDescriptor
keeps_rule readStringOwnProperty
keeps_rule getOwnPropertyDescriptor
keeps_rule hasOwnProperty
keeps_rule objectHasOwn
keeps_rule ownDescriptorEntries induction rest
keeps_rule ownDescriptors
keeps_rule getOwnPropertyDescriptors

/-! ## Runtime.ECMAScript.RegExp.Operations -/

keeps_rule constructRegExp
keeps_rule regexpWordReplace
keeps_rule regexpFlags induction rest
keeps_rule regexpSlot
keeps_rule readRegExp

/-! ## Runtime.ECMAScript.String.Operations -/

keeps_rule stringSplitLimit
keeps_rule splitFields
keeps_rule splitRegExp
keeps_rule stringSplit

/-! ## Runtime.ECMAScript.String.Replace -/

theorem StringReplace.run.keeps {text search replacement : JSString} :
    Keeps (W := W) V (run text search replacement) (run text search replacement) :=
  .read fun s _ => by unfold run; grind

/-! ## Runtime.ECMAScript.TypedArrays.Operations -/

keeps_rule integerViewBrand
keeps_rule integerViewGetter

/-! ## Runtime.Property.ForIn -/

keeps_rule startForInWatch
keeps_rule forInLevels induction rest
keeps_rule forInBaseLevels
keeps_rule forInKeys
keeps_rule checkForInKeys

end CoreJS

end

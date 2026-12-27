module

public import CoreJS.Preserve.Property

public section

/-! # `Keeps` for property writes, own keys and proxies -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

/-! ## Descriptors -/

instance : HasVisible Desc where
  visible V d := Visible V d.value ∧ Visible V d.get ∧ Visible V d.set
  all _ := ⟨.all _, .all _, .all _⟩

@[simp, grind ←] theorem visible_genericDesc {e c} :
    Visible V (⟨.generic, e, c⟩ : Desc) := by
  change Visible V (none : Option Val) ∧ Visible V (none : Option Val) ∧ Visible V (none : Option Val)
  simp

@[simp, grind =] theorem visible_dataDesc {v w e c} :
    Visible V (⟨.data (.value v w), e, c⟩ : Desc) ↔ Visible V v := by
  change Visible V (some v) ∧ Visible V (none : Option Val) ∧ Visible V (none : Option Val) ↔ _
  simp

@[simp, grind ←] theorem visible_writableDesc {w e c} :
    Visible V (⟨.data (.writable w), e, c⟩ : Desc) := visible_genericDesc (e := e) (c := c)

@[simp, grind =] theorem visible_getterDesc {g st e c} :
    Visible V (⟨.accessor (.getter g st), e, c⟩ : Desc) ↔ Visible V g ∧ Visible V st := by
  change Visible V (none : Option Val) ∧ Visible V (some g) ∧ Visible V st ↔ _
  simp

@[simp, grind =] theorem visible_setterDesc {st e c} :
    Visible V (⟨.accessor (.setter st), e, c⟩ : Desc) ↔ Visible V st := by
  change Visible V (none : Option Val) ∧ Visible V (none : Option Val) ∧ Visible V (some st) ↔ _
  simp

theorem Visible.descFields {d : Desc} (h : Visible V d) : Visible V d.value ∧ Visible V d.get ∧ Visible V d.set := h
grind_pattern Visible.descFields => Visible V d, d.value
grind_pattern Visible.descFields => Visible V d, d.get
grind_pattern Visible.descFields => Visible V d, d.set

@[grind ←] theorem visible_applyDesc {current : Option Property} {d : Desc} (h : Visible V current) (hd : Visible V d) :
    Visible V (applyDesc current d) := by
  unfold applyDesc
  repeat' split
  all_goals dsimp only
  all_goals repeat' split
  all_goals grind

@[grind ←] theorem visible_setOwn {props : List (PropertyKey × Property)} {key : PropertyKey} {p : Property}
    (h : Visible V props) (hp : Visible V p) : Visible V (setOwn props key p) := by
  unfold setOwn
  split
  · exact .map fun entry mem => by have := h entry mem; grind
  · grind

@[grind ←] theorem visible_defineOwnProps {growth : Option Nat} {o : Obj} {key : PropertyKey} {p : Property}
    (h : Visible V o) (hp : Visible V p) : Visible V (defineOwnProps growth o key p) := by
  unfold defineOwnProps
  grind

keeps_rule defineOwnWith
keeps_rule defineOwn
keeps_rule defineOwnForSet
keeps_rule createData

/-! ## Assignment -/

keeps_rule SetOutcome.requireSuccess
keeps_rule ordinarySetWithOwnDescriptorReceiver
keeps_rule setOnReceiverOutcome
keeps_rule setOnReceiver
keeps_rule ordinarySetOutcome
keeps_rule proxyCheckSet
keeps_rule setOnReceiverWithOutcome
keeps_rule setFromWithOutcomeFuel induction fuel
keeps_rule setFromWithOutcome
keeps_rule setFromWithResult
keeps_rule setFromWith
keeps_rule IntegerView.setElement
keeps_rule setProp
keeps_rule deleteProp

/-! ## Prototypes and own keys -/

keeps_rule chainContains
keeps_rule setModeledPrototype
keeps_rule getForKeyOrder
keeps_rule ownKeys
keeps_rule copySpreadKeys induction keys
keeps_rule readProxyKeys induction remaining
keeps_rule activeProxyKeys
keeps_rule proxyOwnKeys
keeps_rule copySpread
keeps_rule proxyTargetCallable

@[grind =] theorem visible_proxyObject {target handler : Addr} {callable : Bool} :
    Visible V (proxyObject target handler callable) ↔ V target.region ∧ V handler.region := by simp [proxyObject]

keeps_rule constructProxy
keeps_rule privateSlot

end CoreJS

end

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

@[simp, grind =] theorem visible_desc {value writable get set enumerable configurable} :
    Visible V (⟨value, writable, get, set, enumerable, configurable⟩ : Desc) ↔
      Visible V value ∧ Visible V get ∧ Visible V set := .rfl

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
keeps_rule ordinarySetWithOutcome
keeps_rule setFromWithOutcomeFuel induction fuel
keeps_rule setFromWithFuel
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

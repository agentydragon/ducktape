module

public import CoreJS.Preserve.Host
public import CoreJS.Runtime.Property.Access

public section

/-! # `Keeps` for property reads and writes -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

/-! ## The prototype walk -/

instance : HasVisible PropertyResult where
  visible V
    | .known property => Visible V property
    | .missingBacking | .unobserved => True
  all r := by cases r <;> simp [Visible.all]

visible_constructors PropertyResult by simp [Visible, HasVisible.visible]

@[grind ←] theorem visible_propertyAt {s : State W} {o : Obj} {key : PropertyKey} (h : Visible V o) :
    Visible V (propertyAt s o key) := by
  unfold propertyAt
  have := h.props.lookup (k := key)
  repeat' split
  all_goals grind

theorem Inv.findOnPrototype {α : Type} [HasVisible α] {s : State W} (inv : Inv V s) {test : Addr → Obj → Option α}
    (h : ∀ a o, V a.region → Visible V o → Visible V (test a o)) {steps : Nat} {a : Addr} (start : V a.region) :
    Visible V (findOnPrototype s test steps a) := by
  induction steps generalizing a with
  | zero => simp [CoreJS.findOnPrototype_zero]
  | succ steps ih =>
    rw [CoreJS.findOnPrototype_succ]
    split
    · simp
    · rename_i o found
      have seen : Visible V o := inv.objs a start o found
      split
      · rename_i found; exact found ▸ h a o start seen
      · have := seen.proto
        cases next : o.proto with
        | none => simp
        | some b => exact ih (by grind)

@[grind ←] theorem Inv.proxyLookup {s : State W} (inv : Inv V s) {a : Addr} {key : PropertyKey} (h : V a.region) :
    Visible V (proxyLookup s a key) := by
  have := inv.findOnPrototype (test := proxyLookupStep s key) (steps := s.objectCount)
    (fun a o _ seen => by unfold proxyLookupStep; grind) h
  unfold CoreJS.proxyLookup
  cases found : CoreJS.findOnPrototype s (proxyLookupStep s key) s.objectCount a <;> simp_all

@[grind ←] theorem Inv.findProp {s : State W} (inv : Inv V s) {a : Addr} {key : PropertyKey} {steps : Nat}
    (h : V a.region) : Visible V (findProp s steps a key) :=
  .getD (inv.findOnPrototype (fun _ _ _ seen => visible_propertyAt seen) h) (by simp)

theorem inspectProxyLookup.keeps {a : Addr} {key : PropertyKey} (h : V a.region) :
    Keeps (W := W) V (inspectProxyLookup a key) (inspectProxyLookup a key) := .read fun _ inv => ⟨inv.proxyLookup h, rfl⟩

theorem lookupProp.keeps {a : Addr} {key : PropertyKey} (h : V a.region) :
    Keeps (W := W) V (lookupProp a key) (lookupProp a key) :=
  .read fun s inv => by
    have := inv.findProp (key := key) (steps := s.objectCount) h
    unfold lookupProp
    grind [unknown, worldUnknown]

theorem readOwnProperty.keeps {a : Addr} {key : PropertyKey} (h : V a.region) :
    Keeps (W := W) V (readOwnProperty a key) (readOwnProperty a key) :=
  (getNonProxyObj.keeps h).bind fun o seen => .read fun s _ => by
    have := visible_propertyAt (s := s) (key := key) seen
    grind [unknown, worldUnknown]

theorem inspectMissingIntegerIndex.keeps {a : Addr} {key : PropertyKey} (h : V a.region) :
    Keeps (W := W) V (inspectMissingIntegerIndex a key) (inspectMissingIntegerIndex a key) :=
  .read fun s inv => by
    refine ⟨?_, rfl⟩
    unfold missingIntegerIndexOwner
    split
    · exact inv.findOnPrototype (fun a o _ _ => by grind) h
    · simp

theorem walkPrototype.keeps {target : Addr} {parent : Option Addr} :
    Keeps (W := W) V (walkPrototype target parent) (walkPrototype target parent) :=
  .read fun s _ => by unfold walkPrototype; grind [unknown]

theorem checkProxyHandler.keeps {handler : Addr} :
    Keeps (W := W) V (checkProxyHandler handler) (checkProxyHandler handler) :=
  .read fun s _ => by unfold checkProxyHandler; grind

/-! ## Reading -/

@[grind ←] theorem visible_stringOwn {s : JSString} {key : PropertyKey} : Visible V (stringOwn s key) := by
  unfold stringOwn
  intro found eq
  split at eq
  · cases eq
  split at eq
  · cases eq; simp
  · obtain ⟨i, _, eq⟩ := Option.bind_eq_some_iff.1 eq
    obtain ⟨unit, _, eq⟩ := Option.bind_eq_some_iff.1 eq
    cases eq; simp

@[simp, grind =] theorem visible_keyVal {key : PropertyKey} : Visible V key.val ↔ True := by
  cases key <;> simp [PropertyKey.val]

keeps_rule requireObj

/-- The method is only compared, so it need not be visible. -/
theorem checkOwnDataMethod.keeps {proto : Addr} {key : PropertyKey} {expected : Addr} {why : String} (h : V proto.region) :
    Keeps (W := W) V (checkOwnDataMethod proto key expected why) (checkOwnDataMethod proto key expected why) := by
  unfold checkOwnDataMethod; keeps

keeps_rule toKey
keeps_rule defaultProxyTarget
keeps_rule getOwnProperty
keeps_rule Property.descriptorDisplay
keeps_rule proxyCheckGet

section getFrom

variable {call call' : Call W}
  (call_keeps : ∀ f this args, Visible V f → Visible V this → Visible V args → Keeps V (call f this args) (call' f this args))
include call_keeps

theorem getFromWithFuel.keeps {depth : Nat} {a : Addr} {receiver : Val} {key : PropertyKey} (zero : V 0) (ha : V a.region)
    (hr : Visible V receiver) :
    Keeps V (getFromWithFuel (fun x => x) call depth a receiver key)
      (getFromWithFuel (fun x => x) call' depth a receiver key) := by
  induction depth generalizing a receiver key with
  | zero => unfold getFromWithFuel; keeps
  | succ depth ih => unfold getFromWithFuel getFromStep proxyCheckGetWith; keeps

end getFrom

keeps_rule getFrom
keeps_rule proxyCallTarget
keeps_rule protoProp
keeps_rule getProp
keeps_rule hasProp

end CoreJS

end

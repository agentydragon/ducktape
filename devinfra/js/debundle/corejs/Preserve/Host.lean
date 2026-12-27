module

public import CoreJS.Preserve.State
public import CoreJS.Runtime.HostCall.Properties

public section

/-! # `Keeps` for observations of the world -/

namespace CoreJS

variable {W : World} {V : Nat → Prop}

@[simp, grind =] theorem visible_primitive (p : Primitive) : Visible V p.val ↔ True := by cases p <;> simp [Primitive.val]
@[simp, grind =] theorem visible_hostValue (value : HostValue) : Visible V value.val ↔ True := by
  cases value <;> simp [HostValue.val]

/-- An answer changes only the world's private state. -/
theorem worldAnswer.keeps {α β : Type} [HasVisible β] {op : HostInteraction α} {decode decode' : α → M W β}
    (h : ∀ a, Keeps V (decode a) (decode' a)) : Keeps V (worldAnswer op decode) (worldAnswer op decode') := by
  intro s inv
  unfold worldAnswer
  split
  · rename_i value state _
    obtain ⟨same, kept⟩ := h value { s with world := { s.world with state } }
      ⟨⟨inv.handed, inv.objs, inv.cells⟩, inv.region⟩
    refine ⟨same, ?_⟩
    have step : Step V s { s with world := { s.world with state } } := .of_stores rfl rfl rfl
    revert kept
    cases decode value { s with world := { s.world with state } } <;> intro kept
    all_goals first | exact ⟨kept.1, kept.2.1, step.trans kept.2.2⟩ | trivial
  · exact ⟨.inr rfl, trivial⟩

theorem fromWorld.keeps {result : HostResult} : Keeps (W := W) V (fromWorld result) (fromWorld result) :=
  .read fun _ _ => by cases result <;> simp [fromWorld, resourceLimit]

theorem toW.keeps {v : Val} (h : Visible V v) : Keeps (W := W) V (toW v) (toW v) := by
  cases v with
  | obj a =>
    refine .rfl' fun s inv => ?_
    unfold toW
    dsimp only
    split
    · exact ⟨trivial, inv, .refl s⟩
    · refine ⟨trivial, ⟨⟨fun b mem => ?_, inv.objs, inv.cells⟩, inv.region⟩, .of_stores rfl rfl rfl⟩
      rcases Array.mem_push.1 mem with old | rfl
      · exact inv.handed b old
      · simpa using h
  | symbol id => cases id <;> exact unknown.keeps
  | _ => unfold toW; keeps

theorem Inv.handedAt {s : State W} (inv : Inv V s) {k : Nat} : Visible V s.world.handed[k]? := inv.handed.arrayGetElem?
grind_pattern Inv.handedAt => Inv V s, s.world.handed[k]?

theorem fromW.keeps {w : WVal} : Keeps (W := W) V (fromW w) (fromW w) := by
  cases w with
  | handle k => exact .read fun s inv => by unfold fromW; grind
  | _ => unfold fromW; keeps

keeps_rule talk
keeps_rule hostConstructed
keeps_rule importAccepted
keeps_rule requestImport
keeps_rule decodeHostRef
keeps_rule readHostRef
keeps_rule observeHostIn
keeps_rule writeHostProperty
keeps_rule setHostProperty
keeps_rule opaqueCell

theorem integerViewRealmAddr?.region_zero {v : Val} {a : Addr} (found : integerViewRealmAddr? v = some a) :
    a.region = 0 := by
  unfold integerViewRealmAddr? at found
  split at found
  · obtain ⟨kind, _, rfl⟩ := Option.map_eq_some_iff.1 found; rfl
  · cases found

grind_pattern integerViewRealmAddr?.region_zero => integerViewRealmAddr? v, some a
grind_pattern errorRealmAddr?_region => errorRealmAddr? v, some a
grind_pattern snapshotConstructor_region => (snapshotConstructor snapshot a).region

keeps_rule readObservedRef

theorem functionTagAbsent.keeps {name : HostIdentity} : Keeps (W := W) V (functionTagAbsent name) (functionTagAbsent name) :=
  .read fun _ _ => ⟨trivial, rfl⟩
theorem hasHostSymbol.keeps {name : HostIdentity} {key : PropertyKey} :
    Keeps (W := W) V (hasHostSymbol name key) (hasHostSymbol name key) :=
  .read fun _ _ => by unfold hasHostSymbol; grind

keeps_rule symbolMember
keeps_rule inheritedFunctionMethodIntact
keeps_rule readInheritedHostMethod
keeps_rule readIntrinsicPrototype

theorem visible_inheritedFunctionMethod {owner : HostIdentity} {key : String} {v : Val} (zero : V 0)
    (found : HostPremises.inheritedFunctionMethod? owner key = some v) : Visible V v := by
  unfold HostPremises.inheritedFunctionMethod? at found
  simp only [bind, Option.bind_eq_some_iff] at found
  grind
grind_pattern visible_inheritedFunctionMethod => HostPremises.inheritedFunctionMethod? owner key, Visible V v

keeps_rule intrinsicHostMember
keeps_rule hostMember

end CoreJS

end

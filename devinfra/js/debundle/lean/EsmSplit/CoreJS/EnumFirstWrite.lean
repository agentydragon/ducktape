module

public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.GuardedPropertyWrite
public import EsmSplit.CoreJS.OrdinaryEnumAdmission
public import EsmSplit.CoreJS.PropertyReadFootprint

public section

namespace CoreJS.OrdinaryEnum

@[expose] def Body.result (a : Addr) : Body → Val
  | .receiver => .obj a
  | .field _ value => .str value
  | .numeric key _ => .str (.text key)
  | .seq _ right => right.result a

/-- The exact writes in source order, including CoreJS's enumeration revision. -/
@[expose] def Body.update (a : Addr) : Body → State w → State w
  | .receiver, s => s
  | .field key value, s => s.withOwnData a key (.str value)
  | .numeric key value, s => (s.withOwnData a key (.num value)).withOwnData a (Num.toString value) (.str key)
  | .seq left right, s => right.update a (left.update a s)

/-- Only these first-written keys must be absent, on this receiver and its
immediate null-terminated prototype. No other descriptor is constrained. -/
structure OpenKeys (s : State w) (a c : Addr) (keys : List String) : Prop where
  cell : s.cellAt c = some ⟨some (.obj a), true⟩
  region : a.region ≠ 0
  receiver : ∃ o, s.objAt a = some o ∧ o.proto = some objectProto ∧
    o.extensible = true ∧ o.array = false ∧ o.integerView = none ∧ o.proxy = none ∧ ∀ key ∈ keys, o.props.lookup (.str key) = none
  prototype : ∃ p, s.objAt objectProto = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧
    ∀ key ∈ keys, p.props.lookup (.str key) = none

theorem OpenKeys.write {s : State w} {a c : Addr} {key : String} {rest : List String}
    (h : OpenKeys s a c (key :: rest)) (distinct : key ∉ rest) (v : Val) (call : Call w) :
    setProp call (.obj a) (.str (.text key)) v s = .ok () (s.withOwnData a key v) ∧
      OpenKeys (s.withOwnData a key v) a c rest := by
  obtain ⟨cell, region, ⟨o, obj, parent, frozen, array, noView, ordinary, own⟩, ⟨p, proto, root, rootView, rootOrdinary, inherited⟩⟩ := h
  have absent : hasProp (.str key) (.obj a) s = .ok (.bool false) s := by
    have footprint : AbsentProperty s a objectProto key :=
      ⟨⟨o, obj, parent, noView, ordinary, own _ List.mem_cons_self⟩,
        ⟨p, proto, root, rootView, rootOrdinary, inherited _ List.mem_cons_self⟩⟩
    exact (footprint.observe (by decide) call).2
  have ordinaryMiss : missingIntegerIndexOwner s a (.str key) = none := by
    unfold missingIntegerIndexOwner
    split
    · cases s.objectCount with
      | zero => rfl
      | succ n =>
        cases n <;> simp [findOnPrototype, obj, noView, parent, proto, rootView, root]
    · rfl
  refine ⟨setProp_after_absent obj array noView frozen (World.sealedBy_of_region region) absent ordinaryMiss call v
    (State.rootWriteViolation_of_region region _), ?_⟩
  let insert := fun o : Obj => { o with props := setOwn o.props (.str key) (.data v true true true) }
  have modified : modifyObj a (Obj.withWrite insert) s = .ok () (s.withOwnData a key v) := rfl
  have self := modifyObj_self obj modified
  have other : objectProto ≠ a := fun eq => region (eq ▸ rfl)
  refine ⟨cell, region, ⟨_, self, ?_, by simpa [insert] using frozen, by simpa [insert] using array, by simpa [insert] using noView, by unfold Obj.withWrite; split <;> exact ordinary, ?_⟩,
    ⟨p, (objAt_modify s a (Obj.withWrite insert) objectProto other).trans proto, root, rootView, rootOrdinary,
      fun name mem => inherited _ (List.mem_cons_of_mem _ mem)⟩⟩
  · unfold Obj.withWrite; split <;> exact parent
  · intro name mem
    have ne : PropertyKey.str name ≠ .str key := fun eq => by cases eq; exact distinct mem
    simp only [Obj.withWrite_props, insert, lookup_setOwn_ne ne]
    exact own _ (List.mem_cons_of_mem _ mem)

end CoreJS.OrdinaryEnum

end

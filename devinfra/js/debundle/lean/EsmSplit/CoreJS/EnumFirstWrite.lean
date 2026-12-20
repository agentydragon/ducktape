module

public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.GuardedPropertyWrite
public import EsmSplit.CoreJS.OrdinaryEnumAdmission
public import EsmSplit.CoreJS.Footprint.PropertyReadFootprint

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

theorem Body.update_local (b : Body) {a : Addr} (own : a.region = r) :
    Local r R (modifyState (b.update a) : M w Unit) := by
  induction b with
  | receiver => exact local_pure ()
  | field key v => exact local_modifyObj own _
  | numeric key value =>
    change Local r R ((modifyState (fun s => s.withOwnData a key (.num value)) : M w Unit) >>= fun _ =>
      modifyState (fun s => s.withOwnData a (Num.toString value) (.str key)))
    exact (local_modifyObj own _).bind' fun _ => local_modifyObj own _
  | seq left right hl hr =>
    change Local r R ((modifyState (left.update a) : M w Unit) >>= fun _ => modifyState (right.update a))
    exact hl.bind' fun _ => hr

@[expose] section

def Body.absent (b : Body) (s : State w) : Prop :=
  ∃ p, s.objAt objectProto = some p ∧ p.proto = none ∧ p.integerView = none ∧ p.proxy = none ∧
    ∀ k ∈ b.keys, p.props.lookup (.str k) = none

/-- Evidence for just the inherited lookups at this enum. -/
abbrev Site.roots (p : Site) (s : State w) := p.body.absent s

structure Site.LinkedRows (p : Site) (s : State w) : Prop where
  heap : (s.heap[p.id + 1]?).isSome
  cells : (s.cells[p.id + 1]?).isSome
  undef : s.cellAt p.cell = some ⟨some .undef, true⟩

def Site.rows? (p : Site) (s : State w) : Option (PLift (p.LinkedRows s)) := do
  if h : (s.heap[p.id + 1]?).isSome ∧ (s.cells[p.id + 1]?).isSome ∧
      s.cellAt p.cell = some ⟨some .undef, true⟩ then
    return ⟨⟨h.1, h.2.1, h.2.2⟩⟩
  else none

def Site.roots? (p : Site) (s : State w) : Option (PLift (p.roots s)) := do
  match atRoot : s.objAt objectProto with
  | some root =>
    if h : root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ p.body.keys.all (fun k => (root.props.lookup (.str k)).isNone) then
      return ⟨⟨root, atRoot, h.1, h.2.1, h.2.2.1, fun k hk => Option.isNone_iff_eq_none.mp (List.all_eq_true.mp h.2.2.2 k hk)⟩⟩
    else none
  | none => none

theorem Site.preserveKeys (p : Site) {s t : State w} (before : p.roots s)
    (transport : ∀ k ∈ p.body.keys, s.RootOwnAbsent (.str k) → t.RootOwnAbsent (.str k)) : p.roots t := by
  obtain ⟨root, atRoot, terminal, noView, ordinary, facts⟩ := before
  have preserved (k : String) (hk : k ∈ p.body.keys) := transport k hk ⟨root, atRoot, terminal, noView, ordinary, facts k hk⟩
  obtain ⟨key, mem⟩ := List.exists_mem_of_ne_nil _ p.nonempty
  obtain ⟨next, found, parent, nextNoView, nextOrdinary, _⟩ := preserved key mem
  refine ⟨next, found, parent, nextNoView, nextOrdinary, fun k hk => ?_⟩
  obtain ⟨same, atSame, _, _, _, absent⟩ := preserved k hk
  rw [found] at atSame
  cases atSame
  exact absent

end

end CoreJS.OrdinaryEnum

end

module

public import CoreJS.Modules.ProgramLink

@[expose] public section

/-! Audit the initial heap for [CreateIntrinsics](https://tc39.es/ecma262/#sec-createintrinsics).
The domain is the pinned table, before any user code or host lookup.
Partitioning rows into reserved and fresh slots changes allocation order;
references use the final addresses, and no observable property access
occurs during construction. Reserved objects retain their handwritten
contents. Fresh objects must occupy their table positions. -/

namespace CoreJS.SpecRealm.HeapMap

abbrev Table := Std.HashMap Id Addr

/-- The fast path in `addr` and the generated map must agree. -/
def resolves (table : Table) (id : Id) (a : Addr) : Bool :=
  table.get? id == some a && (aliases.lookup id).getD a == a

/-- Every generated link must resolve before any row is materialized. Keep the
checked ID with its address so consumers need not perform a string lookup again. -/
def referencesResolve (table : Table) (rows : List Object) : Bool :=
  rows.all fun row => (resolveReferences table row).isOk

def reservedOwner (a : Addr) : Option Id :=
  (aliases.map Prod.swap).lookup a

/-- Check aliases against both directions of the reservation list. For
fresh rows, distinct positions already provide distinct addresses. -/
def check (table : Table) : Bool :=
  let ids := objects.map Object.id
  aliases.all (fun (id, a) =>
    ids.contains id && a.region == 0 && decide (a.index < freshBase) &&
      reservedOwner a == some id && resolves table id a) &&
  fresh.zipIdx.all (fun (o, i) => resolves table o.id ⟨0, freshBase + i⟩) &&
  referencesResolve table objects

variable {table : Table} {o : Object} {a : Addr} {id : Id} {i : Nat}

theorem reserved (ok : check table) (mem : (id, a) ∈ aliases) :
    id ∈ objects.map Object.id ∧ a.region = 0 ∧ a.index < freshBase ∧
    reservedOwner a = some id ∧ resolves table id a := by
  have h := List.all_eq_true.mp (Bool.and_eq_true_iff.mp (Bool.and_eq_true_iff.mp ok).1).1 (id, a) mem
  simpa only [Bool.and_eq_true, List.contains_iff_mem, beq_iff_eq, decide_eq_true_eq,
    and_assoc] using h

theorem placed (ok : check table) (row : fresh[i]? = some o) :
    resolves table o.id ⟨0, freshBase + i⟩ :=
  List.all_eq_true.mp (Bool.and_eq_true_iff.mp (Bool.and_eq_true_iff.mp ok).1).2
    (o, i) (List.mem_zipIdx_iff_getElem?.2 row)

theorem resolve (h : resolves addresses id a) :
    addresses.get? id = some a ∧ addr id = a := by
  simp only [resolves, Bool.and_eq_true, beq_iff_eq] at h
  refine ⟨h.1, ?_⟩
  unfold addr
  cases fast : aliases.lookup id with
  | none => rw [h.1]
  | some x => simpa only [fast, Option.getD_some] using h.2

theorem size : builtins.size = freshBase + fresh.length := by
  simp [builtins, freshObjects, handWritten_size, freshBase]

theorem materialized (row : fresh[i]? = some o) :
    builtins[freshBase + i]? = some o.toObj := by
  have base : handWritten.size = freshBase := handWritten_size
  simp [builtins, Array.getElem?_append, base, freshObjects, row]

def owner (a : Addr) : Option Id :=
  if a.index < freshBase then reservedOwner a
  else fresh[a.index - freshBase]?.map Object.id

/-- Every generated intrinsic has a unique owner at its address. In
particular a reserved name cannot shadow a different fresh row. -/
theorem correspondence (ok : check addresses) (row : o ∈ objects) :
    addresses.get? o.id = some (addr o.id) ∧ owner (addr o.id) = some o.id ∧
    (addr o.id).region = 0 ∧ (addr o.id).index < builtins.size := by
  cases h : aliases.lookup o.id with
  | some a =>
    have mem : (o.id, a) ∈ aliases := by
      obtain ⟨pre, post, eq, _⟩ := List.lookup_eq_some_iff.mp h
      rw [eq]
      simp
    obtain ⟨_, root, lt, back, found⟩ := reserved ok mem
    obtain ⟨lookup, address⟩ := resolve found
    rw [address]
    exact ⟨lookup, by rw [owner, ite_eq_left lt, back], root,
      by rw [size]; exact Nat.lt_add_right _ lt⟩
  | none =>
    have mem : o ∈ fresh := List.mem_filter.mpr ⟨row, by simp [h]⟩
    obtain ⟨i, hi, eq⟩ := List.mem_iff_getElem.mp mem
    have atRow : fresh[i]? = some o := by rw [List.getElem?_eq_getElem hi, eq]
    obtain ⟨lookup, address⟩ := resolve (placed ok atRow)
    rw [address]
    exact ⟨lookup, by simp [owner, atRow, Nat.not_lt.mpr (Nat.le_add_right freshBase i)], rfl, by simpa only [size] using Nat.add_lt_add_left hi freshBase⟩

/-- Primitive lookup and the constructor's prototype link use the same
address whenever the pinned row passes the realm check. -/
theorem stringPrototype_addr (ok : check addresses) (row : o ∈ objects)
    (name : o.id = "%String.prototype%") : stringPrototype = addr "%String.prototype%" := by
  have root := (correspondence ok row).2.2.1
  rw [name] at root
  exact congrArg (fun r => (⟨r, (addr "%String.prototype%").index⟩ : Addr)) root.symm

theorem injective (ok : check addresses) {p : Object} (left : o ∈ objects) (right : p ∈ objects)
    (same : addr o.id = addr p.id) : o.id = p.id :=
  Option.some.inj ((correspondence ok left).2.1.symm.trans
    ((congrArg owner same).trans (correspondence ok right).2.1))

variable (w : World) (regions : Nat) (d : Display)

theorem initial (root : a.region = 0) :
    (initialState w regions d).objAt a = builtins[a.index]? := by
  have heap : (initialState w regions d).heap[0]? = some builtins := by
    simp [initialState, Array.getElem?_append]
  simp [State.objAt, root, heap]

theorem allocated (ok : check addresses) (row : o ∈ objects) :
    ∃ obj, (initialState w regions d).objAt (addr o.id) = some obj := by
  obtain ⟨_, _, root, lt⟩ := correspondence ok row
  exact ⟨_, (initial w regions d root).trans (Array.getElem?_eq_getElem lt)⟩

/-- The reserved row also contains slots populated from generated rows. -/
theorem reservedSlot (root : a.region = 0) (lt : a.index < freshBase) :
    (initialState w regions d).objAt a = handWritten[a.index]? := by
  rw [initial w regions d root, builtins_getElem?_handWritten (show a.index < handWritten.size by
    rw [handWritten_size]; exact lt)]

/-- Both concrete integer-view slots are materialized from the pinned rows.
The storage backend continues to use its reserved addresses. -/
theorem integerViewSlots (kind : IntegerViewKind) :
    (initialState w regions d).objAt (integerViewConstructor kind) =
      some (materialize (IntrinsicIdentity.pathHandle kind.name)) ∧
    (initialState w regions d).objAt (integerViewProto kind) =
      some (materialize (IntrinsicIdentity.pathHandle s!"{kind.name}.prototype")) := by
  rw [reservedSlot w regions d (a := integerViewConstructor kind) rfl (by cases kind <;> decide),
    reservedSlot w regions d (a := integerViewProto kind) rfl (by cases kind <;> decide)]
  cases kind <;> exact ⟨rfl, rfl⟩

theorem aliasSlot (ok : check addresses) (mem : (id, a) ∈ aliases) :
    addr id = a ∧ (initialState w regions d).objAt (addr id) = handWritten[a.index]? := by
  obtain ⟨_, root, lt, _, resolved⟩ := reserved ok mem
  have slot := (resolve resolved).2
  exact ⟨slot, by rw [slot]; exact reservedSlot w regions d root lt⟩

theorem freshSlot (ok : check addresses) (mem : o ∈ fresh) :
    (initialState w regions d).objAt (addr o.id) = some o.toObj := by
  obtain ⟨i, hi, eq⟩ := List.mem_iff_getElem.mp mem
  have row : fresh[i]? = some o := by rw [List.getElem?_eq_getElem hi, eq]
  rw [(resolve (placed ok row)).2, initial w regions d rfl]
  exact materialized row

/-- [CreateBuiltinFunction](https://tc39.es/ecma262/#sec-createbuiltinfunction)
on fresh function rows. The descriptor list is ordered (length before
name before the remaining properties); dispatch may use a runtime name
different from the intrinsic ID. No getter or method is invoked here. -/
theorem functionSlot (ok : check addresses) (mem : o ∈ fresh)
    {name length configurable} (fn : o.kind = .function name length configurable) :
    ∃ obj, (initialState w regions d).objAt (addr o.id) = some obj ∧
      obj.proto = o.proto.map addr ∧ obj.extensible = o.extensible ∧
      obj.code = some (.host (.intrinsic (.ofHandle o.id))) ∧
      obj.props = (PropertyKey.str "length", CoreJS.Property.data (.num (Float.ofNat length))
          false false configurable) ::
        (PropertyKey.str "name", CoreJS.Property.data (.str (name : JSString))
          false false configurable) :: o.properties.map Property.toEntry := by
  refine ⟨_, freshSlot w regions d ok mem, ?_⟩
  simp [Object.toObj, fn]

end CoreJS.SpecRealm.HeapMap

end

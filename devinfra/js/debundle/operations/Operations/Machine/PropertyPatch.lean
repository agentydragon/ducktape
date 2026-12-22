module

public import Operations.Scalar.Key
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.GuardedPropertyWrite

public section

namespace EsmSplit.Approaches.Operations.MachineProperty

open CoreJS

/-- Observe exactly one ordinary own descriptor. A missing object, an
exotic receiver or multiple entries for this key cannot justify a row. -/
def entries (k : String) (o : Obj) :=
  o.props.filter (fun p => p.1 == PropertyKey.str k)

@[expose] def field (s : State w) (a : Addr) (k : String) : Option Property :=
  match s.objAt a with
  | some o =>
    if o.proxy.isNone && !o.array && o.integerView.isNone then
      match entries k o with
      | [(_,p)] => some p
      | _ => none
    else none
  | none => none

private theorem singleton {o : Obj} {k : String} {p : Property} {name : PropertyKey}
    (h : entries k o = [(name,p)]) : name = .str k := by
  have mem : (name,p) ∈ entries k o := by simp [h]
  exact eq_of_beq (List.mem_filter.mp mem).2

private theorem lookup {ps : List (PropertyKey × Property)} {k : PropertyKey} {p : Property}
    (h : ps.filter (fun q => q.1 == k) = [(k,p)]) : ps.lookup k = some p := by
  induction ps with
  | nil => contradiction
  | cons q qs ih =>
    rcases q with ⟨name,prop⟩
    by_cases same : name = k
    · subst name
      simp [List.filter] at h
      simp [List.lookup,h.1]
    · simp [List.filter, show (name == k) = false by simpa using same] at h
      simp [List.lookup,show (k == name) = false by simpa using Ne.symm same,ih h]

private theorem present {s : State w} {a k p} (hit : field s a k = some p) :
    ∃ o, s.objAt a = some o ∧ o.proxy = none ∧ o.array = false ∧ o.integerView = none ∧
      entries k o = [(.str k,p)] := by
  cases found : s.objAt a with
  | none => simp [field,found] at hit
  | some o =>
    by_cases ok : o.proxy.isNone && !o.array && o.integerView.isNone
    · have facts := ok
      simp at facts
      simp only [field,found,ok,↓reduceIte] at hit
      refine ⟨o, rfl, facts.1.1, facts.1.2, facts.2, ?_⟩
      cases h : entries k o with
      | nil => simp [h] at hit
      | cons q qs =>
        rcases q with ⟨name,prop⟩
        cases qs with
        | cons => simp [h] at hit
        | nil =>
          have eq := singleton h
          simp [h] at hit
          rw [eq,hit]
    · simp only [field,found,ok] at hit
      contradiction

theorem get {s : State w} {a k v b e c} (hit : field s a k = some (.data v b e c)) (call : Call w) :
    getProp call (.obj a) (.str k) s = .ok v s := by
  obtain ⟨o,found,plain,_,_,h⟩ := present hit
  exact getProp_ownData call found plain (lookup h)

/-- Change only the value, without creating a property or changing its
position or attributes. This map commutes on distinct keys on every
input. The machine can realize it only with the guarded descriptor below. -/
private def edit (k : String) (v : Val) (q : PropertyKey × Property) :=
  if q.1 == PropertyKey.str k then
    match q.2 with
    | .data _ b e c => (q.1, Property.data v b e c)
    | _ => q
  else q

def replace (k : String) (v : Val) (o : Obj) : Obj :=
  {o with props := o.props.map (edit k v)}

private theorem shape (o : Obj) (k : String) (v : Val) :
    (replace k v o).forInShape = o.forInShape := by
  simp only [Obj.forInShape, replace, List.map_map]
  apply List.map_congr_left
  rintro ⟨key,p⟩ _
  cases p <;> simp only [Function.comp_apply,edit] <;> split <;> rfl

private theorem realize {o : Obj} {k : String} {old : Val} {e c : Bool} (v : Val)
    (hit : entries k o = [(.str k,.data old true e c)]) :
    Obj.withWrite (Obj.replaceData k v e c) o = replace k v o := by
  have mem := (List.mem_filter.mp (show (PropertyKey.str k,Property.data old true e c) ∈ entries k o
    by simp [hit])).1
  have existsKey : o.props.any (·.1 == PropertyKey.str k) := List.any_eq_true.mpr ⟨_,mem,by simp⟩
  have same : Obj.replaceData k v e c o = replace k v o := by
    simp only [Obj.replaceData, setOwn, existsKey, ↓reduceIte, replace]
    congr 1
    apply List.map_congr_left
    rintro ⟨key,p⟩ h
    by_cases eq : key = PropertyKey.str k
    · subst key
      have row : (PropertyKey.str k,p) ∈ entries k o := List.mem_filter.mpr ⟨h,by simp⟩
      simp [hit] at row
      simp [row,edit]
    · simp [edit,eq]
  unfold Obj.withWrite
  rw [same]
  cases rev : o.forInRevision with
  | none => rfl
  | some r =>
    simp only [shape,show (replace k v o).proto = o.proto by rfl,bne_self_eq_false,Bool.or_false,
      Bool.false_eq_true,↓reduceIte]
    rw [← rev]
    rfl

@[expose] def overwrite (s : State w) (a : Addr) (k : String) (v : Val) : State w :=
  {s with heap := s.heap.modify a.region (·.modify a.index (replace k v))}

theorem put {s : State w} {a : Addr} {k old e c} (localObj : a.region ≠ 0)
    (hit : field s a k = some (.data old true e c)) (v : Val) (call : Call w) :
    setProp call (.obj a) (.str k) v s = .ok () (overwrite s a k v) := by
  obtain ⟨o,found,plain,ordinary,view,h⟩ := present hit
  rw [setProp_ownWritable _ _ _ found plain ordinary view (lookup h), writeObj_of_region localObj]
  have eq : ∀ f g : Obj → Obj, f o = g o →
      s.heap.modify a.region (·.modify a.index f) = s.heap.modify a.region (·.modify a.index g) := by
    obtain ⟨row,region,index⟩ := Option.bind_eq_some_iff.mp found
    intro f g same
    apply Array.ext_getElem?
    intro i
    by_cases hi : a.region = i
    · subst i
      simp only [Array.getElem?_modify,↓reduceIte,region,Option.map_some]
      congr 1
      apply Array.ext_getElem?
      intro j
      by_cases hj : a.index = j
      · subst j
        simp [Array.getElem?_modify,index,same]
      · simp [Array.getElem?_modify,hj]
    · simp [Array.getElem?_modify,hi]
  simp only [modifyObj,overwrite,eq _ _ (realize v h)]

private theorem edit_key (k : String) (v : Val) (p : PropertyKey × Property) :
    (edit k v p).1 = p.1 := by
  unfold edit
  split
  · split <;> rfl
  · rfl

private theorem otherEntries {k l : String} (v : Val) (ne : l ≠ k) (o : Obj) :
    entries l (replace k v o) = entries l o := by
  simp only [entries,replace]
  induction o.props with
  | nil => rfl
  | cons q qs ih =>
    simp only [List.map_cons,List.filter_cons,edit_key,ih]
    split
    · rename_i h
      have miss : (q.1 == PropertyKey.str k) = false := by simp [eq_of_beq h,ne]
      simp [edit,miss]
    · rfl

theorem field_other (s : State w) (a : Addr) (k : String) (v : Val)
    (b : Addr) (l : String) (ne : (b,l) ≠ (a,k)) :
    field (overwrite s a k v) b l = field s b l := by
  have atObj : (overwrite s a k v).objAt b =
      if b = a then (s.objAt b).map (replace k v) else s.objAt b := by
    split
    · subst b
      simp only [overwrite,State.objAt,Array.getElem?_modify,↓reduceIte]
      cases s.heap[a.region]? <;> simp [Array.getElem?_modify]
    · exact objAt_modify _ _ _ _ ‹_›
  unfold field
  rw [atObj]
  by_cases same : b = a
  · rw [ite_eq_left same]
    subst b
    have diff : l ≠ k := fun eq => ne (by rw [eq])
    cases s.objAt a with
    | none => rfl
    | some o =>
      simp only [Option.map_some,otherEntries v diff]
      rfl
  · rw [ite_eq_right same]

private theorem commuteAt (xs : Array α) (i j : Nat) (f g : α → α)
    (agree : i = j → ∀ x, g (f x) = f (g x)) :
    (xs.modify i f).modify j g = (xs.modify j g).modify i f := by
  apply Array.ext_getElem?
  intro n
  by_cases hi : i = n <;> by_cases hj : j = n
  · subst i j
    simp only [Array.getElem?_modify,↓reduceIte]
    cases xs[n]? <;> simp [agree rfl]
  all_goals simp [Array.getElem?_modify,hi,hj]

private theorem commuteEntry {k l : String} (v u : Val) (ne : k ≠ l) (q : PropertyKey × Property) :
    edit l u (edit k v q) = edit k v (edit l u q) := by
  by_cases h : q.1 = PropertyKey.str k
  · have miss : (q.1 == PropertyKey.str l) = false := by simp [h,ne]
    rw [show edit l u q = q by simp [edit,miss]]
    conv => lhs; rw [edit,edit_key,miss]
    rfl
  · have miss : (q.1 == PropertyKey.str k) = false := by simpa using h
    rw [show edit k v q = q by simp [edit,miss]]
    conv => rhs; rw [edit,edit_key,miss]
    rfl

theorem overwrite_comm (s : State w) (a b : Addr) (k l : String) (v u : Val)
    (ne : (a,k) ≠ (b,l)) :
    overwrite (overwrite s a k v) b l u = overwrite (overwrite s b l u) a k v := by
  simp only [overwrite]
  congr 1
  apply commuteAt
  intro hr row
  apply commuteAt
  intro hi obj
  have diff : k ≠ l := fun eq => ne (by cases a; cases b; simp_all)
  simp only [replace,List.map_map]
  congr 1
  exact List.map_congr_left fun p _ => commuteEntry v u diff p

end EsmSplit.Approaches.Operations.MachineProperty
end

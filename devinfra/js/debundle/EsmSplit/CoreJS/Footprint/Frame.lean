module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Runtime.ClassOps

@[expose] public section

/-! State preservation for allocation, reads and writes to fresh objects and cells. -/

namespace CoreJS

variable {W : World}

/-- `s'` has everything `s` has, unchanged: the objects, the bindings, the output. It may have more objects and bindings. -/
structure Extends (s s' : State W) : Prop where
  objs : ∀ a o, s.objAt a = some o → s'.objAt a = some o
  cells : ∀ a b, s.cellAt a = some b → s'.cellAt a = some b
  out : s'.out = s.out
  region : s'.region = s.region
  world : s'.world = s.world

theorem Extends.refl (s : State W) : Extends s s :=
  ⟨fun _ _ h => h, fun _ _ h => h, rfl, rfl, rfl⟩

theorem Extends.trans {s t u : State W} (h : Extends s t) (h' : Extends t u) : Extends s u :=
  ⟨fun a o ha => h'.objs a o (h.objs a o ha), fun a b ha => h'.cells a b (h.cells a b ha),
    h'.out.trans h.out, h'.region.trans h.region, h'.world.trans h.world⟩

/-- However the computation ended, its state extends `base`. -/
def Res.Keeps {α : Type} (base : State W) : Res W α → Prop
  | .ok _ s | .throw _ s | .unknown _ s => Extends base s
  | .fuel => True
  | .violated _ => True

theorem keeps_bind {α β : Type} {m : M W α} {f : α → M W β} {base s : State W}
    (hm : (m s).Keeps base) (hf : ∀ a s', m s = .ok a s' → Extends base s' → (f a s').Keeps base) :
    ((m >>= f) s).Keeps base := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a s' =>
    rw [h] at hm; exact hf a s' h hm
  | throw v s' =>
    rw [h] at hm; exact hm
  | unknown why s' =>
    rw [h] at hm; exact hm
  | fuel => trivial
  | violated _ => trivial

/-- A computation that reads the state and leaves it as it is. -/
def Inert {α : Type} (m : M W α) : Prop :=
  ∀ s,
    match m s with
    | .ok _ s' | .throw _ s' | .unknown _ s' => s' = s
    | .fuel => True
    | .violated _ => True

theorem Inert.keeps {α : Type} {m : M W α} (h : Inert m) {base s : State W} (hb : Extends base s) :
    (m s).Keeps base := by
  have := h s
  cases hm : m s <;> simp_all [Res.Keeps]

theorem inert_pure {α : Type} (a : α) : Inert (pure a : M W α) := fun _ => rfl

theorem inert_unknown {α : Type} (why : String) : Inert (unknown why : M W α) := fun _ => rfl

theorem inert_lift {α : Type} (x : Except Abort α) : Inert (lift x : M W α) := by
  intro s
  rcases x with (_ | _) | _ <;> rfl

theorem inert_bind {α β : Type} {m : M W α} {f : α → M W β} (hm : Inert m) (hf : ∀ a, Inert (f a)) :
    Inert (m >>= f) := by
  intro s
  show
    match
      (match m s with
        | .ok a s' => f a s'
        | .throw v s' => .throw v s'
        | .unknown why s' => .unknown why s'
        | .fuel => .fuel
        | .violated promise => .violated promise :
        Res W β) with
    | .ok _ s' | .throw _ s' | .unknown _ s' => s' = s
    | .fuel => True
    | .violated _ => True
  have h := hm s
  cases hms : m s with
  | ok a s' =>
    rw [hms] at h
    subst h
    exact hf a s'
  | throw v s' =>
    rw [hms] at h; exact h
  | unknown why s' =>
    rw [hms] at h; exact h
  | fuel => trivial
  | violated _ => trivial

theorem inert_getNonProxyObj (a : Addr) : Inert (getNonProxyObj a : M W Obj) := by
  intro s
  unfold getNonProxyObj
  cases s.objAt a with
  | none => rfl
  | some o => cases h : o.proxy <;> simp [h, unknown]

theorem inert_lookupProp (a : Addr) (key : PropertyKey) : Inert (lookupProp a key : M W (Option Property)) := by
  intro s
  unfold lookupProp
  cases proxyLookup s a key <;> cases hostConstructorLookup s a key <;>
    cases findProp s s.objectCount a key <;> rfl

/-! ## The steps that change the state -/

private def rowAt (rows : Array (Array α)) (a : Addr) : Option α :=
  (rows[a.region]?).bind (·[a.index]?)

private theorem rowAt_push {rows : Array (Array α)} {r : Nat} {row : Array α}
    (h : rows[r]? = some row) (x : α) (a : Addr) :
    rowAt (rows.set! r (row.push x)) a = if a = ⟨r, row.size⟩ then some x else rowAt rows a := by
  have hlt : r < rows.size := by
    rcases Nat.lt_or_ge r rows.size with lt | ge
    · exact lt
    · rw [Array.getElem?_eq_none ge] at h; cases h
  rcases a with ⟨q, i⟩
  by_cases hr : q = r
  · subst q
    have heq : rows[r] = row := by simpa [Array.getElem?_eq_getElem hlt] using h
    by_cases hi : i = row.size
    · subst i; simp [rowAt, hlt]
    · simp [rowAt, hlt, hi, Array.getElem?_push, heq]
  · have hne : ¬r = q := fun eq => hr eq.symm
    simp [rowAt, hr, hne]

private theorem rowAt_modify (rows : Array (Array α)) (a : Addr) (f : α → α) (a' : Addr)
    (h : a' ≠ a) : rowAt (rows.modify a.region (·.modify a.index f)) a' = rowAt rows a' := by
  rcases a with ⟨r, i⟩
  rcases a' with ⟨r', i'⟩
  by_cases hr : r = r'
  · subst hr
    have hi : ¬i = i' := fun h' => h (by rw [h'])
    simp only [rowAt, Array.getElem?_modify, ite_true]
    cases rows[r]? <;> simp [Array.getElem?_modify, hi]
  · simp [rowAt, Array.getElem?_modify, hr]

theorem objAt_push {s : State W} {objs : Array Obj} (h : s.heap[s.region]? = some objs) (o : Obj)
    (a : Addr) :
    ({ s with heap := s.heap.set! s.region (objs.push o) } : State W).objAt a =
      if a = ⟨s.region, objs.size⟩ then some o else s.objAt a :=
  rowAt_push h o a

theorem cellAt_push {s : State W} {bs : Array Binding} (h : s.cells[s.region]? = some bs)
    (b : Binding) (a : Addr) :
    ({ s with cells := s.cells.set! s.region (bs.push b) } : State W).cellAt a =
      if a = ⟨s.region, bs.size⟩ then some b else s.cellAt a :=
  rowAt_push h b a

theorem modifyObj_self {s t : State W} {f : Obj → Obj} {a : Addr} {o : Obj}
    (ho : s.objAt a = some o) (h : modifyObj a f s = .ok () t) : t.objAt a = some (f o) := by
  cases h
  unfold State.objAt at ho ⊢
  simp only [Array.getElem?_modify, ↓reduceIte]
  cases hh : s.heap[a.region]? with
  | none => simp [hh] at ho
  | some objs =>
    have hi : objs[a.index]? = some o := by simpa [hh] using ho
    simp [Array.getElem?_modify, hi]

theorem objAt_modify (s : State W) (a : Addr) (f : Obj → Obj) (a' : Addr) (h : a' ≠ a) :
    ({ s with heap := s.heap.modify a.region (·.modify a.index f) } : State W).objAt a' =
      s.objAt a' :=
  rowAt_modify s.heap a f a' h

theorem cellAt_modify (s : State W) (a : Addr) (f : Binding → Binding) (a' : Addr) (h : a' ≠ a) :
    ({ s with cells := s.cells.modify a.region (·.modify a.index f) } : State W).cellAt a' =
      s.cellAt a' :=
  rowAt_modify s.cells a f a' h

/-- `alloc` gives an address that was free, and extends the state. -/
theorem alloc_ok {o : Obj} {s s' : State W} {a : Addr} (h : alloc o s = .ok a s') :
    s.objAt a = none ∧ Extends s s' := by
  unfold alloc at h
  split at h
  · rename_i objs hobjs
    cases h
    refine ⟨by simp [State.objAt, hobjs], fun a' o' ha' => ?_, fun _ _ hc => hc, rfl, rfl, rfl⟩
    rw [objAt_push hobjs]
    split
    · rename_i heq
      subst heq
      simp [State.objAt, hobjs] at ha'
    · exact ha'
  · cases h

theorem alloc_keeps (o : Obj) {base s : State W} (hb : Extends base s) :
    (alloc o s).Keeps base := by
  cases h : alloc o s with
  | ok a s' => exact hb.trans (alloc_ok h).2
  | throw v s' =>
    unfold alloc at h; split at h <;> cases h
  | unknown why s' =>
    unfold alloc at h; split at h <;> cases h; exact hb
  | fuel => trivial
  | violated _ => trivial

theorem newCell_ok {b : Binding} {s s' : State W} {a : Addr} (h : newCell b s = .ok a s') :
    s.cellAt a = none ∧ Extends s s' := by
  unfold newCell at h
  split at h
  · rename_i bs hbs
    cases h
    refine ⟨by simp [State.cellAt, hbs], fun _ _ ho => ho, fun a' b' ha' => ?_, rfl, rfl, rfl⟩
    rw [cellAt_push hbs]
    split
    · rename_i heq
      subst heq
      simp [State.cellAt, hbs] at ha'
    · exact ha'
  · cases h

theorem newCell_keeps (b : Binding) {base s : State W} (hb : Extends base s) :
    (newCell b s).Keeps base := by
  cases h : newCell b s with
  | ok a s' => exact hb.trans (newCell_ok h).2
  | throw v s' =>
    unfold newCell at h; split at h <;> cases h
  | unknown why s' =>
    unfold newCell at h; split at h <;> cases h; exact hb
  | fuel => trivial
  | violated _ => trivial

theorem newCells_keeps (bs : List (Name × Binding)) {base s : State W} (hb : Extends base s) :
    (newCells bs s).Keeps base := by
  induction bs generalizing s with
  | nil => exact (inert_pure _).keeps hb
  | cons b rest ih =>
    obtain ⟨x, b⟩ := b
    unfold newCells
    refine keeps_bind (newCell_keeps b hb) fun a s1 _ hb1 => ?_
    refine keeps_bind (ih hb1) fun frame s2 _ hb2 => ?_
    exact (inert_pure _).keeps hb2

theorem declare_keeps (env : Env) (bs : List (Name × Binding)) {base s : State W}
    (hb : Extends base s) : (declare env bs s).Keeps base := by
  unfold declare
  exact keeps_bind (newCells_keeps bs hb) fun frame s1 _ hb1 => (inert_pure _).keeps hb1

theorem selfScope_keeps (env : Env) (self : Bool) (x : Name) {base s : State W}
    (hb : Extends base s) : (selfScope env self x s).Keeps base := by
  unfold selfScope
  split
  · exact declare_keeps _ _ hb
  · exact (inert_pure _).keeps hb

end CoreJS

end

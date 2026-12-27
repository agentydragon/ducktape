module

public import CoreJS.Preserve.Keeps

public section

/-! # What taking values apart keeps visible -/

namespace CoreJS

variable {W : World} {α β : Type} [HasVisible α] [HasVisible β] {V : Nat → Prop}

/-! ## Containers -/

theorem Visible.of_mem {l : List α} {a : α} (h : Visible V l) (mem : a ∈ l) : Visible V a := h a mem
grind_pattern Visible.of_mem => Visible V l, a ∈ l

theorem Visible.lookup {κ : Type} [BEq κ] {l : List (κ × α)} {k : κ} (h : Visible V l) :
    Visible V (l.lookup k) := by
  intro a found
  obtain ⟨before, after, k', rfl⟩ : ∃ before after k', l = before ++ (k', a) :: after := by
    induction l with
    | nil => cases found
    | cons entry l ih =>
      obtain ⟨k', b⟩ := entry
      simp only [List.lookup] at found
      split at found
      · cases found; exact ⟨[], l, k', rfl⟩
      · obtain ⟨before, after, k'', rfl⟩ := ih (visible_cons.1 h).2 found
        exact ⟨(k', b) :: before, after, k'', rfl⟩
  exact (h (k', a) (by simp)).2

grind_pattern Visible.lookup => l.lookup k, Visible V l

theorem Visible.getElem? {l : List α} {i : Nat} (h : Visible V l) : Visible V l[i]? :=
  fun _ found => h _ (List.mem_of_getElem? found)
grind_pattern Visible.getElem? => l[i]?, Visible V l
theorem Visible.arrayGetElem? {l : Array α} {i : Nat} (h : Visible V l) : Visible V l[i]? :=
  fun _ found => h _ (Array.mem_of_getElem? found)
grind_pattern Visible.arrayGetElem? => l[i]?, Visible V l
@[grind ←] theorem Visible.getD {o : Option α} {d : α} (h : Visible V o) (hd : Visible V d) : Visible V (o.getD d) := by
  cases o <;> simp_all
@[grind ←] theorem Visible.headD {l : List α} {d : α} (h : Visible V l) (hd : Visible V d) : Visible V (l.headD d) := by
  cases l <;> simp_all
@[grind ←] theorem Visible.head? {l : List α} (h : Visible V l) : Visible V l.head? := by cases l <;> simp_all
@[grind ←] theorem Visible.tail {l : List α} (h : Visible V l) : Visible V l.tail := by cases l <;> simp_all
@[grind ←] theorem Visible.drop {l : List α} {n : Nat} (h : Visible V l) : Visible V (l.drop n) :=
  fun _ mem => h _ (List.mem_of_mem_drop mem)
@[grind ←] theorem Visible.take {l : List α} {n : Nat} (h : Visible V l) : Visible V (l.take n) :=
  fun _ mem => h _ (List.mem_of_mem_take mem)
@[grind ←] theorem Visible.filter {l : List α} {p : α → Bool} (h : Visible V l) : Visible V (l.filter p) :=
  fun _ mem => h _ (List.mem_filter.1 mem).1
@[grind ←] theorem Visible.reverse {l : List α} (h : Visible V l) : Visible V l.reverse :=
  fun _ mem => h _ (List.mem_reverse.1 mem)
@[grind ←] theorem Visible.zipIdx {l : List α} {n : Nat} (h : Visible V l) : Visible V (l.zipIdx n) := by
  intro (a, i) mem
  exact ⟨h a (List.fst_mem_of_mem_zipIdx mem), Plain.visible V i⟩
theorem Visible.find? {l : List α} {p : α → Bool} (h : Visible V l) : Visible V (l.find? p) :=
  fun _ found => h _ (List.mem_of_find?_eq_some found)
@[grind ←] theorem Visible.listGetD {l : List α} {i : Nat} {d : α} (h : Visible V l) (hd : Visible V d) :
    Visible V (l.getD i d) := by rw [List.getD_eq_getElem?_getD]; exact h.getElem?.getD hd
grind_pattern Visible.find? => l.find? p, Visible V l
@[grind ←] theorem Visible.foldl {f : β → α → β} {l : List α} {b : β} (hb : Visible V b) (hl : Visible V l)
    (h : ∀ b a, Visible V b → Visible V a → Visible V (f b a)) : Visible V (l.foldl f b) := by
  induction l generalizing b with
  | nil => exact hb
  | cons a l ih => exact ih (h b a hb (visible_cons.1 hl).1) (visible_cons.1 hl).2
@[grind =] theorem visible_toList {o : Option α} : Visible V o.toList ↔ Visible V o := by cases o <;> simp
@[grind =] theorem visible_toArray {l : List α} : Visible V l.toArray ↔ Visible V l := by simp [visible_array, visible_list]
omit [HasVisible α] in
@[grind ←] theorem Visible.map {f : α → β} {l : List α} (h : ∀ a ∈ l, Visible V (f a)) : Visible V (l.map f) := by
  intro b mem
  obtain ⟨a, at_a, rfl⟩ := List.mem_map.1 mem
  exact h a at_a
omit [HasVisible α] in
@[grind ←] theorem Visible.filterMap {f : α → Option β} {l : List α} (h : ∀ a ∈ l, Visible V (f a)) : Visible V (l.filterMap f) := by
  intro b mem
  obtain ⟨a, at_a, found⟩ := List.mem_filterMap.1 mem
  exact h a at_a b found
omit [HasVisible α] in
@[grind ←] theorem Visible.optionMap {f : α → β} {o : Option α} (h : ∀ a, o = some a → Visible V (f a)) : Visible V (o.map f) := by
  cases o <;> simp_all

omit [HasVisible α] in
@[grind ←] theorem Visible.elim {f : α → β} {o : Option α} {d : β} (hd : Visible V d)
    (h : ∀ a, o = some a → Visible V (f a)) : Visible V (o.elim d f) := by
  cases o <;> simp_all

omit [HasVisible α] in
@[grind ←] theorem Visible.optionBind {f : α → Option β} {o : Option α} (h : ∀ a, o = some a → Visible V (f a)) :
    Visible V (o.bind f) := by
  cases o <;> simp_all

/-! ## Computations on values -/

@[grind ←] theorem Visible.exceptPure {a : α} (h : Visible V a) : Visible V (pure a : Except β α) := h
@[grind ←] theorem Visible.exceptThrow {b : β} (h : Visible V b) : Visible V (throw b : Except β α) := h
omit [HasVisible α] in
@[grind ←] theorem Visible.exceptBind {γ : Type} [HasVisible γ] {e : Except γ α} {f : α → Except γ β}
    (he : ∀ c, e = .error c → Visible V c) (h : ∀ a, e = .ok a → Visible V (f a)) : Visible V (e >>= f) := by
  cases e with
  | ok a => exact h a rfl
  | error c => exact he c rfl

/-! ## Structures -/

macro "fields " x:ident : tactic => `(tactic| (cases $x:ident; simp_all))

theorem Visible.vars {env : Env} (h : Visible V env) : Visible V env.vars := by fields env
theorem Visible.this {env : Env} (h : Visible V env) : Visible V env.this := by fields env
theorem Visible.home {env : Env} (h : Visible V env) : Visible V env.home := by fields env
theorem Visible.proto {o : Obj} (h : Visible V o) : Visible V o.proto := by fields o
theorem Visible.props {o : Obj} (h : Visible V o) : Visible V o.props := by fields o
theorem Visible.code {o : Obj} (h : Visible V o) : Visible V o.code := by fields o
theorem Visible.kind {o : Obj} (h : Visible V o) : Visible V o.kind := by fields o
theorem Visible.value {b : Binding} (h : Visible V b) : Visible V b.value := by fields b
theorem Visible.target {p : ProxySlots} (h : Visible V p) : V p.target.region := by cases p; simp_all
theorem Visible.handler {p : ProxySlots} (h : Visible V p) : V p.handler.region := by cases p; simp_all
theorem Visible.source {c : MapValueCursor} (h : Visible V c) : Visible V c.source := by fields c
theorem Visible.setData {k : ObjKind} (h : Visible V k) : Visible V k.setData? := by cases k <;> simp_all
theorem Visible.mapData {k : ObjKind} (h : Visible V k) : Visible V k.mapData? := by cases k <;> simp_all
theorem Visible.mapValueCursor {k : ObjKind} (h : Visible V k) : Visible V k.mapValueCursor? := by cases k <;> simp_all
theorem Visible.proxy {k : ObjKind} (h : Visible V k) : Visible V k.proxy? := by cases k <;> simp_all
theorem Visible.generator {k : ObjKind} (h : Visible V k) : Visible V k.generator? := by cases k <;> simp_all
theorem Visible.promise {k : ObjKind} (h : Visible V k) : Visible V k.promise? := by cases k <;> simp_all

grind_pattern Visible.vars => Visible V env, env.vars
grind_pattern Visible.this => Visible V env, env.this
grind_pattern Visible.home => Visible V env, env.home
grind_pattern Visible.proto => Visible V o, o.proto
grind_pattern Visible.props => Visible V o, o.props
grind_pattern Visible.code => Visible V o, o.code
grind_pattern Visible.kind => Visible V o, o.kind
grind_pattern Visible.value => Visible V b, b.value
grind_pattern Visible.target => Visible V p, p.target
grind_pattern Visible.handler => Visible V p, p.handler
grind_pattern Visible.source => Visible V c, c.source
grind_pattern Visible.setData => Visible V k, k.setData?
grind_pattern Visible.mapData => Visible V k, k.mapData?
grind_pattern Visible.mapValueCursor => Visible V k, k.mapValueCursor?
grind_pattern Visible.proxy => Visible V k, k.proxy?
grind_pattern Visible.generator => Visible V k, k.generator?
grind_pattern Visible.promise => Visible V k, k.promise?

theorem Visible.dataKey {key : SetKey} (h : Visible V key) : Visible V key.val := h
grind_pattern Visible.dataKey => Visible V key, key.val

end CoreJS

end

module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.State

public section

/-! What a run may observe in the stores and how it may change them.

A `Point` names one observation: a binding, an object, or the size of a row,
which fixes the address of its next allocation. An `Edit` names one change
together with the points it changes. The laws below hold for any two states,
even of different worlds, that agree on the points an edit depends on. -/

namespace Debundle.Checker.Footprint

open CoreJS

variable {w w' : World}

inductive Point where
  | binding (a : Addr)
  /-- Whether the binding exists, and whether it is mutable. -/
  | slot (a : Addr)
  | object (a : Addr)
  | bindingCount (region : Nat)
  | objectCount (region : Nat)
  deriving DecidableEq

inductive View where
  | binding (b : Option Binding)
  | slot (mutable : Option Bool)
  | object (o : Option Obj)
  | count (n : Option Nat)

@[expose] def Point.view (s : State w) : Point → View
  | .binding a => .binding (s.cellAt a)
  | .slot a => .slot ((s.cellAt a).map (·.mutable))
  | .object a => .object (s.objAt a)
  | .bindingCount r => .count ((s.cells[r]?).map Array.size)
  | .objectCount r => .count ((s.heap[r]?).map Array.size)

/-- `t` looks like `s` at every listed point. -/
@[expose] def Agree (ps : List Point) (s : State w) (t : State w') : Prop :=
  ∀ p ∈ ps, p.view t = p.view s

theorem Agree.refl (ps : List Point) (s : State w) : Agree ps s s := fun _ _ => rfl

theorem Agree.mono {ps qs : List Point} {s : State w} {t : State w'} (h : Agree qs s t)
    (sub : ∀ p ∈ ps, p ∈ qs) : Agree ps s t := fun p mem => h p (sub p mem)

theorem Agree.binding {ps : List Point} {s : State w} {t : State w'} (h : Agree ps s t) {a : Addr}
    (mem : .binding a ∈ ps) : t.cellAt a = s.cellAt a := by
  have := h _ mem
  simpa only [Point.view, View.binding.injEq] using this

theorem Agree.object {ps : List Point} {s : State w} {t : State w'} (h : Agree ps s t) {a : Addr}
    (mem : .object a ∈ ps) : t.objAt a = s.objAt a := by
  have := h _ mem
  simpa only [Point.view, View.object.injEq] using this

theorem Agree.bindingCount {ps : List Point} {s : State w} {t : State w'} (h : Agree ps s t) {r : Nat}
    (mem : .bindingCount r ∈ ps) : (t.cells[r]?).map Array.size = (s.cells[r]?).map Array.size := by
  have := h _ mem
  simpa only [Point.view, View.count.injEq] using this

theorem Agree.objectCount {ps : List Point} {s : State w} {t : State w'} (h : Agree ps s t) {r : Nat}
    (mem : .objectCount r ∈ ps) : (t.heap[r]?).map Array.size = (s.heap[r]?).map Array.size := by
  have := h _ mem
  simpa only [Point.view, View.count.injEq] using this

inductive Edit where
  | assign (a : Addr) (v : Val)
  /-- A new binding at `a`, the next free address of its region. -/
  | bind (a : Addr) (b : Binding)
  /-- A new object at `a`, the next free address of its region. -/
  | alloc (a : Addr) (o : Obj)
  | replace (a : Addr) (o : Obj)

namespace Edit

@[expose] def run (t : State w) : Edit → State w
  | .assign a v => t.assign a v
  | .bind a b => { t with cells := t.cells.modify a.region (·.push b) }
  | .alloc a o => { t with heap := t.heap.modify a.region (·.push o) }
  | .replace a o => { t with heap := t.heap.modify a.region (·.modify a.index fun _ => o) }

/-- The edit acts on the address it names. -/
@[expose] def Fits (t : State w) : Edit → Prop
  | .assign .. => True
  | .bind a _ => (t.cells[a.region]?).map Array.size = some a.index
  | .alloc a _ => (t.heap[a.region]?).map Array.size = some a.index
  | .replace a _ => (t.objAt a).isSome = true

/-- Every point whose view the edit can change. -/
@[expose] def writes : Edit → List Point
  | .assign a _ => [.binding a]
  | .bind a _ => [.binding a, .slot a, .bindingCount a.region]
  | .alloc a _ => [.object a, .objectCount a.region]
  | .replace a _ => [.object a]

/-- What must agree before the edit for `p` to agree after it. -/
@[expose] def before (e : Edit) (p : Point) : List Point :=
  if p ∈ e.writes then
    match e, p with
    | .assign a _, _ => [.slot a]
    | .bind .., .bindingCount r => [.bindingCount r]
    | .alloc .., .objectCount r => [.objectCount r]
    | _, _ => []
  else [p]

@[simp] theorem run_region (e : Edit) (t : State w) : (e.run t).region = t.region := by cases e <;> rfl

theorem run_setRegion (e : Edit) (t : State w) (r : Nat) :
    e.run { t with region := r } = { e.run t with region := r } := by cases e <;> rfl

end Edit

private theorem addr_eq {a b : Addr} (r : a.region = b.region) (i : a.index = b.index) : a = b := by
  cases a; cases b; simp_all

private theorem row_modify {α : Type} (rows : Array (Array α)) (a c : Addr) (f : Array α → Array α) :
    ((rows.modify a.region f)[c.region]?).bind (·[c.index]?) =
      if a.region = c.region then (rows[c.region]?).bind (fun row => (f row)[c.index]?)
      else (rows[c.region]?).bind (·[c.index]?) := by
  rw [Array.getElem?_modify]
  split <;> cases rows[c.region]? <;> rfl

private theorem push_view {α : Type} (rows : Array (Array α)) (a c : Addr) (x : α)
    (fits : (rows[a.region]?).map Array.size = some a.index) :
    ((rows.modify a.region (·.push x))[c.region]?).bind (·[c.index]?) =
      if c = a then some x else (rows[c.region]?).bind (·[c.index]?) := by
  rw [row_modify]
  obtain ⟨row, found, size⟩ := Option.map_eq_some_iff.mp fits
  by_cases same : c = a
  · subst c
    simp only [↓reduceIte, found, Option.bind_some, ← size]
    simp
  · by_cases region : a.region = c.region
    · have index : c.index ≠ a.index := fun i => same (addr_eq region.symm i)
      simp only [same, region, ↓reduceIte]
      rw [← region, found]
      simp only [Option.bind_some]
      rw [Array.getElem?_push, ite_eq_right (by omega)]
    · simp only [same, region, ↓reduceIte]

private theorem modify_view {α : Type} (rows : Array (Array α)) (a c : Addr) (f : α → α) :
    ((rows.modify a.region (·.modify a.index f))[c.region]?).bind (·[c.index]?) =
      if c = a then ((rows[c.region]?).bind (·[c.index]?)).map f else (rows[c.region]?).bind (·[c.index]?) := by
  rw [row_modify]
  by_cases same : c = a
  · subst same
    simp only [↓reduceIte]
    cases rows[c.region]? <;> simp [Array.getElem?_modify]
  · by_cases region : a.region = c.region
    · have index : a.index ≠ c.index := fun i => same (addr_eq region.symm i.symm)
      simp only [same, region, ↓reduceIte]
      cases rows[c.region]? <;> simp [Array.getElem?_modify, index]
    · simp only [same, region, ↓reduceIte]

private theorem size_push {α : Type} (rows : Array (Array α)) (r q : Nat) (x : α) :
    ((rows.modify r (·.push x))[q]?).map Array.size =
      if q = r then ((rows[q]?).map Array.size).map (· + 1) else (rows[q]?).map Array.size := by
  rw [Array.getElem?_modify]
  by_cases h : r = q
  · subst h; cases rows[r]? <;> simp
  · simp [h, Ne.symm h]

private theorem size_modify {α : Type} (rows : Array (Array α)) (r i q : Nat) (f : α → α) :
    ((rows.modify r (·.modify i f))[q]?).map Array.size = (rows[q]?).map Array.size := by
  rw [Array.getElem?_modify]
  split <;> cases rows[q]? <;> simp

namespace Edit

/-- The complete view after an edit, in terms of the state before it. -/
private def after (t : State w) : Edit → Point → View
  | .assign a v, .binding c =>
    .binding (if c = a then (t.cellAt c).map fun b => { b with value := some v } else t.cellAt c)
  | .bind a b, .binding c => .binding (if c = a then some b else t.cellAt c)
  | .bind a b, .slot c => .slot (if c = a then some b.mutable else (t.cellAt c).map (·.mutable))
  | .bind a _, .bindingCount r =>
    .count (if r = a.region then ((t.cells[r]?).map Array.size).map (· + 1) else (t.cells[r]?).map Array.size)
  | .alloc a o, .object c => .object (if c = a then some o else t.objAt c)
  | .alloc a _, .objectCount r =>
    .count (if r = a.region then ((t.heap[r]?).map Array.size).map (· + 1) else (t.heap[r]?).map Array.size)
  | .replace a o, .object c => .object (if c = a then (t.objAt c).map fun _ => o else t.objAt c)
  | _, p => p.view t

private theorem view_run (e : Edit) {t : State w} (fits : e.Fits t) (p : Point) :
    p.view (e.run t) = after t e p := by
  cases e with
  | assign a v =>
    cases p with
    | binding c => exact congrArg View.binding (modify_view t.cells a c _)
    | slot c =>
      refine congrArg View.slot ((congrArg (Option.map (·.mutable)) (modify_view t.cells a c _)).trans ?_)
      change Option.map _ (if c = a then (t.cellAt c).map _ else t.cellAt c) = _
      split <;> cases t.cellAt c <;> rfl
    | bindingCount r => exact congrArg View.count (size_modify t.cells _ _ r _)
    | object | objectCount => rfl
  | bind a b =>
    cases p with
    | binding c => exact congrArg View.binding (push_view t.cells a c b fits)
    | slot c =>
      refine congrArg View.slot ((congrArg (Option.map (·.mutable)) (push_view t.cells a c b fits)).trans ?_)
      split <;> rfl
    | bindingCount r => exact congrArg View.count (size_push t.cells _ r b)
    | object | objectCount => rfl
  | alloc a o =>
    cases p with
    | object c => exact congrArg View.object (push_view t.heap a c o fits)
    | objectCount r => exact congrArg View.count (size_push t.heap _ r o)
    | binding | slot | bindingCount => rfl
  | replace a o =>
    cases p with
    | object c => exact congrArg View.object (modify_view t.heap a c _)
    | objectCount r => exact congrArg View.count (size_modify t.heap _ _ r _)
    | binding | slot | bindingCount => rfl

/-- An edit changes no point outside its write set. -/
theorem frame {e : Edit} {t : State w} (fits : e.Fits t) {p : Point} (away : p ∉ e.writes) :
    p.view (e.run t) = p.view t := by
  rw [view_run e fits]
  cases e <;> cases p <;> simp_all [after, writes, Point.view]

/-- After an edit, a point agrees once the edit's own inputs do. -/
theorem agrees {e : Edit} {s : State w} {t : State w'} (fs : e.Fits s) (ft : e.Fits t) {p : Point}
    (same : Agree (e.before p) s t) : p.view (e.run t) = p.view (e.run s) := by
  by_cases mem : p ∈ e.writes
  · rw [view_run e fs, view_run e ft]
    simp only [before, mem, ↓reduceIte] at same
    cases e with
    | assign a v =>
      cases p with
      | binding c =>
        obtain rfl : c = a := by simpa [writes] using mem
        have h := same (.slot c) (by simp)
        simp only [Point.view, View.slot.injEq] at h
        simp only [after, ↓reduceIte, View.binding.injEq]
        cases hs : s.cellAt c <;> cases ht : t.cellAt c <;> simp_all
      | _ => simp [writes] at mem
    | bind a b =>
      cases p with
      | binding c | slot c =>
        obtain rfl : c = a := by simpa [writes] using mem
        simp [after]
      | bindingCount r =>
        have h := same (.bindingCount r) (by simp)
        simp only [Point.view, View.count.injEq] at h
        simp only [after, h]
      | _ => simp [writes] at mem
    | alloc a o =>
      cases p with
      | object c =>
        obtain rfl : c = a := by simpa [writes] using mem
        simp [after]
      | objectCount r =>
        have h := same (.objectCount r) (by simp)
        simp only [Point.view, View.count.injEq] at h
        simp only [after, h]
      | _ => simp [writes] at mem
    | replace a o =>
      cases p with
      | object c =>
        obtain rfl : c = a := by simpa [writes] using mem
        obtain ⟨_, hs⟩ := Option.isSome_iff_exists.mp fs
        obtain ⟨_, ht⟩ := Option.isSome_iff_exists.mp ft
        simp only [after, ↓reduceIte, hs, ht, Option.map_some]
      | _ => simp [writes] at mem
  · rw [frame fs mem, frame ft mem]
    simp only [before, mem, ↓reduceIte] at same
    exact same p (by simp)

/-- No point is changed by both edits. -/
@[expose] def Apart (e f : Edit) : Prop := ∀ p ∈ e.writes, p ∉ f.writes

theorem Apart.symm {e f : Edit} (h : e.Apart f) : f.Apart e := fun p mem other => h p other mem

theorem Fits.after {e f : Edit} {t : State w} (apart : e.Apart f) (fe : e.Fits t) (ff : f.Fits t) :
    f.Fits (e.run t) := by
  cases f with
  | assign => trivial
  | bind a b =>
    have := frame fe (p := .bindingCount a.region) fun mem => apart _ mem (by simp [writes])
    simp only [Point.view, View.count.injEq] at this
    exact this.trans ff
  | alloc a o =>
    have := frame fe (p := .objectCount a.region) fun mem => apart _ mem (by simp [writes])
    simp only [Point.view, View.count.injEq] at this
    exact this.trans ff
  | replace a o =>
    have := frame fe (p := .object a) fun mem => apart _ mem (by simp [writes])
    simp only [Point.view, View.object.injEq] at this
    exact (congrArg Option.isSome this).trans ff

/-- Rows are determined by their sizes and entries. -/
private theorem rows_ext {α : Type} {xs ys : Array (Array α)}
    (sizes : ∀ r : Nat, (xs[r]?).map Array.size = (ys[r]?).map Array.size)
    (entries : ∀ a : Addr, (xs[a.region]?).bind (·[a.index]?) = (ys[a.region]?).bind (·[a.index]?)) :
    xs = ys := by
  apply Array.ext_getElem?
  intro r
  have size := sizes r
  have entry := fun i => entries ⟨r, i⟩
  cases hx : xs[r]? <;> cases hy : ys[r]? <;> simp only [hx, hy, Option.map_some, Option.map_none,
    Option.bind_some, reduceCtorEq] at size entry ⊢
  exact congrArg some (Array.ext_getElem? entry)

/-- The inputs of an edit's own points are not written by an edit apart from
it, except that an assignment does not change whether its target exists. -/
private theorem inputs_apart {e f : Edit} (apart : e.Apart f) {p q : Point} (mine : p ∈ e.writes)
    (input : q ∈ e.before p) : q ∉ f.writes := by
  simp only [before, mine, ↓reduceIte] at input
  cases e with
  | assign a v =>
    obtain rfl : q = .slot a := by simpa using input
    intro mem
    refine apart (.binding a) (by simp [writes]) ?_
    cases f <;> simp_all [writes]
  | bind a b =>
    cases p with
    | bindingCount r =>
      obtain rfl : q = .bindingCount r := by simpa using input
      exact apart _ mine
    | _ => simp at input
  | alloc a o =>
    cases p with
    | objectCount r =>
      obtain rfl : q = .objectCount r := by simpa using input
      exact apart _ mine
    | _ => simp at input
  | replace a o => simp at input

/-- Edits of different points give equal states in both orders. States are
compared as a whole, not only through lookups. -/
theorem comm {e f : Edit} {t : State w} (apart : e.Apart f) (fe : e.Fits t) (ff : f.Fits t) :
    f.run (e.run t) = e.run (f.run t) := by
  have fef := Fits.after apart fe ff
  have ffe := Fits.after apart.symm ff fe
  have same (p : Point) : p.view (f.run (e.run t)) = p.view (e.run (f.run t)) := by
    by_cases mine : p ∈ e.writes
    · rw [frame fef (apart p mine)]
      exact (agrees fe ffe fun q mem => frame ff (inputs_apart apart mine mem)).symm
    · rw [frame ffe mine]
      refine agrees ff fef fun q mem => frame fe ?_
      by_cases other : p ∈ f.writes
      · exact inputs_apart apart.symm other mem
      · simp only [before, other, ↓reduceIte, List.mem_singleton] at mem
        exact mem ▸ mine
  have cells : (f.run (e.run t)).cells = (e.run (f.run t)).cells := rows_ext
    (fun r => by simpa only [Point.view, View.count.injEq] using same (.bindingCount r))
    (fun a => View.binding.inj (same (.binding a)))
  have heap : (f.run (e.run t)).heap = (e.run (f.run t)).heap := rows_ext
    (fun r => by simpa only [Point.view, View.count.injEq] using same (.objectCount r))
    (fun a => View.object.inj (same (.object a)))
  have ext {x y : State w} (h : x.heap = y.heap) (c : x.cells = y.cells)
      (rest : { x with heap := #[], cells := #[] } = { y with heap := #[], cells := #[] }) : x = y := by
    cases x; cases y; simp_all
  refine ext heap cells ?_
  cases e <;> cases f <;> rfl

end Edit

/-! ## Sequences of edits -/

@[expose] def runAll (es : List Edit) (t : State w) : State w := es.foldl (fun t e => e.run t) t

@[expose] def FitsAll : List Edit → State w → Prop
  | [], _ => True
  | e :: es, t => e.Fits t ∧ FitsAll es (e.run t)

@[expose] def beforeAll : List Edit → Point → List Point
  | [], p => [p]
  | e :: es, p => (beforeAll es p).flatMap e.before

@[expose] def writesAll (es : List Edit) : List Point := es.flatMap Edit.writes

theorem runAll_append (es fs : List Edit) (t : State w) : runAll (es ++ fs) t = runAll fs (runAll es t) :=
  List.foldl_append

theorem fitsAll_append {es fs : List Edit} {t : State w} :
    FitsAll (es ++ fs) t ↔ FitsAll es t ∧ FitsAll fs (runAll es t) := by
  induction es generalizing t with
  | nil => simp [FitsAll, runAll]
  | cons e es ih => simp only [List.cons_append, FitsAll, ih, and_assoc]; rfl

@[simp] theorem runAll_region (es : List Edit) (t : State w) : (runAll es t).region = t.region := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih => exact (ih _).trans (e.run_region t)

theorem runAll_setRegion (es : List Edit) (t : State w) (r : Nat) :
    runAll es { t with region := r } = { runAll es t with region := r } := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih =>
    change runAll es (e.run { t with region := r }) = _
    rw [e.run_setRegion, ih]; rfl

theorem fitsAll_setRegion {es : List Edit} {t : State w} (r : Nat) :
    FitsAll es { t with region := r } ↔ FitsAll es t := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih =>
    refine and_congr (by cases e <;> rfl) ?_
    rw [e.run_setRegion]
    exact ih

theorem agree_setRegion {ps : List Point} {s : State w} {t : State w'} (r q : Nat) :
    Agree ps { s with region := r } { t with region := q } ↔ Agree ps s t := by
  constructor <;> intro h p mem <;> have := h p mem <;> cases p <;> exact this

theorem frameAll {es : List Edit} {t : State w} (fits : FitsAll es t) {p : Point} (away : p ∉ writesAll es) :
    p.view (runAll es t) = p.view t := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih =>
    simp only [writesAll, List.flatMap_cons, List.mem_append, not_or] at away
    exact (ih fits.2 away.2).trans (Edit.frame fits.1 away.1)

theorem agreesAll {es : List Edit} {s : State w} {t : State w'} (fs : FitsAll es s) (ft : FitsAll es t)
    {p : Point} (same : Agree (beforeAll es p) s t) : p.view (runAll es t) = p.view (runAll es s) := by
  induction es generalizing s t with
  | nil => exact same p (by simp [beforeAll])
  | cons e es ih =>
    exact ih fs.2 ft.2 fun q mem => Edit.agrees fs.1 ft.1 fun r inner =>
      same r (List.mem_flatMap.mpr ⟨q, mem, inner⟩)

@[expose] def Disjoint (es fs : List Edit) : Prop := ∀ p ∈ writesAll es, p ∉ writesAll fs

instance (es fs : List Edit) : Decidable (Disjoint es fs) :=
  inferInstanceAs (Decidable (∀ p ∈ writesAll es, p ∉ writesAll fs))

theorem Disjoint.symm {es fs : List Edit} (h : Disjoint es fs) : Disjoint fs es :=
  fun p mem other => h p other mem

private theorem Disjoint.head {e : Edit} {es fs : List Edit} (h : Disjoint (e :: es) fs) :
    (∀ f ∈ fs, e.Apart f) ∧ Disjoint es fs :=
  ⟨fun f mem p here there => h p (by simp [writesAll, here]) (List.mem_flatMap.mpr ⟨f, mem, there⟩),
    fun p mem => h p (by simp only [writesAll, List.flatMap_cons, List.mem_append]; exact .inr mem)⟩

private theorem one {e : Edit} {fs : List Edit} {t : State w} (apart : ∀ f ∈ fs, e.Apart f)
    (fe : e.Fits t) (ff : FitsAll fs t) :
    e.Fits (runAll fs t) ∧ FitsAll fs (e.run t) ∧ runAll fs (e.run t) = e.run (runAll fs t) := by
  induction fs generalizing t with
  | nil => exact ⟨fe, trivial, rfl⟩
  | cons f fs ih =>
    have ap := apart f (by simp)
    have rest := ih (fun g mem => apart g (by simp [mem])) (Edit.Fits.after ap.symm ff.1 fe) ff.2
    have swap := Edit.comm ap fe ff.1
    refine ⟨rest.1, ⟨Edit.Fits.after ap fe ff.1, ?_⟩, ?_⟩
    · rw [swap]; exact rest.2.1
    · change runAll fs (f.run (e.run t)) = _
      rw [swap]; exact rest.2.2

/-- Disjoint edit sequences reach the same state in both orders. -/
theorem commAll {es fs : List Edit} {t : State w} (apart : Disjoint es fs) (fe : FitsAll es t)
    (ff : FitsAll fs t) : runAll fs (runAll es t) = runAll es (runAll fs t) := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih =>
    obtain ⟨here, there⟩ := apart.head
    obtain ⟨_, kept, swap⟩ := one here fe.1 ff
    exact (ih there fe.2 kept).trans (congrArg (runAll es) swap)

end Debundle.Checker.Footprint
end

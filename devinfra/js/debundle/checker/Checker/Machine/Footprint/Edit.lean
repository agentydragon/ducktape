module

public import Checker.Machine.Footprint.Symbol
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.State

public section

/-! What a run may observe in the stores and how it may change them.

A `Point` names one observation: a binding, an object, the size of a row,
which fixes the address of its next allocation, or the host's answer to one
read. An `Edit` names one change together with the points it changes. The laws below relate the probe state to
any state, even of another world, that agrees with it on the points an edit
depends on. A valuation gives the symbols in the probe state their values. -/

namespace Debundle.Checker.Footprint

open CoreJS

variable {w w' : World} {σ : Valuation}

deriving instance Hashable for HostRef, HostValue

inductive Point where
  | binding (a : Addr)
  /-- Whether the binding exists, and whether it is mutable. -/
  | slot (a : Addr)
  | object (a : Addr)
  | bindingCount (region : Nat)
  | objectCount (region : Nat)
  /-- The host, in its current private state, answers a read of `ref` with
  `value` and keeps that state. The probe cannot show this, so two states
  always look alike here; `Answered` is the separate obligation. -/
  | answer (ref : HostRef) (value : HostValue)
  deriving DecidableEq, Hashable

inductive View where
  | binding (b : Option Binding)
  | slot (mutable : Option Bool)
  | object (o : Option Obj)
  | count (n : Option Nat)
  | answer

@[expose] def Point.view (s : State w) : Point → View
  | .binding a => .binding (s.cellAt a)
  | .slot a => .slot ((s.cellAt a).map (·.mutable))
  | .object a => .object (s.objAt a)
  | .bindingCount r => .count ((s.cells[r]?).map Array.size)
  | .objectCount r => .count ((s.heap[r]?).map Array.size)
  | .answer .. => .answer

@[expose] def View.fill (σ : Valuation) : View → View
  | .binding b => .binding (b.map (Fill.fill σ))
  | .object o => .object (o.map (Fill.fill σ))
  | v => v

theorem View.fill_same (v : View) : v.fill Val.host = v := by
  cases v with
  | binding b | object b => cases b <;> simp [View.fill, Fill.same]
  | _ => rfl

/-- `t` looks like `s` at every listed point, once symbols have values. -/
@[expose] def Agree (σ : Valuation) (ps : List Point) (s : State w) (t : State w') : Prop :=
  ∀ p ∈ ps, p.view t = (p.view s).fill σ

theorem Agree.refl (ps : List Point) (s : State w) : Agree Val.host ps s s := fun _ _ => (View.fill_same _).symm

theorem Agree.mono {ps qs : List Point} {s : State w} {t : State w'} (h : Agree σ qs s t)
    (sub : ∀ p ∈ ps, p ∈ qs) : Agree σ ps s t := fun p mem => h p (sub p mem)

theorem Agree.binding {ps : List Point} {s : State w} {t : State w'} (h : Agree σ ps s t) {a : Addr}
    (mem : .binding a ∈ ps) : t.cellAt a = (s.cellAt a).map (fill σ) := by
  have := h _ mem
  simpa only [Point.view, View.fill, View.binding.injEq] using this

theorem Agree.object {ps : List Point} {s : State w} {t : State w'} (h : Agree σ ps s t) {a : Addr}
    (mem : .object a ∈ ps) : t.objAt a = (s.objAt a).map (fill σ) := by
  have := h _ mem
  simpa only [Point.view, View.fill, View.object.injEq] using this

theorem Agree.bindingCount {ps : List Point} {s : State w} {t : State w'} (h : Agree σ ps s t) {r : Nat}
    (mem : .bindingCount r ∈ ps) : (t.cells[r]?).map Array.size = (s.cells[r]?).map Array.size := by
  have := h _ mem
  simpa only [Point.view, View.fill, View.count.injEq] using this

theorem Agree.objectCount {ps : List Point} {s : State w} {t : State w'} (h : Agree σ ps s t) {r : Nat}
    (mem : .objectCount r ∈ ps) : (t.heap[r]?).map Array.size = (s.heap[r]?).map Array.size := by
  have := h _ mem
  simpa only [Point.view, View.fill, View.count.injEq] using this

def View.closed : View → Bool
  | .binding b => b.all Fill.closed
  | .object o => o.all Fill.closed
  | _ => true

theorem View.fill_closed {v : View} (h : v.closed = true) (σ : Valuation) : v.fill σ = v := by
  cases v with
  | binding b | object b =>
    cases b with
    | none => rfl
    | some b => simp [View.fill, Fill.fixed (show Fill.closed b = true by simpa [View.closed] using h)]
  | _ => rfl

/-- `t` looks exactly like `s` at every listed point. -/
@[expose] def Alike (ps : List Point) (s : State w) (t : State w') : Prop := ∀ p ∈ ps, p.view t = p.view s

theorem Alike.agree {ps : List Point} {s : State w} {t : State w'} (h : Alike ps s t) : Agree Val.host ps s t :=
  fun p mem => (h p mem).trans (View.fill_same _).symm

theorem Agree.alike {ps : List Point} {s : State w} {t : State w'} (h : Agree Val.host ps s t) : Alike ps s t :=
  fun p mem => (h p mem).trans (View.fill_same _)

/-- Points without a symbol look the same under every valuation. -/
theorem Agree.closed {ps : List Point} {s : State w} {t : State w'} (h : Agree σ ps s t)
    (plain : ps.all (·.view s |>.closed) = true) : Alike ps s t :=
  fun p mem => (h p mem).trans (View.fill_closed (List.all_eq_true.mp plain p mem) σ)

theorem Alike.refl (ps : List Point) (s : State w) : Alike ps s s := fun _ _ => rfl

theorem Alike.mono {ps qs : List Point} {s : State w} {t : State w'} (h : Alike qs s t)
    (sub : ∀ p ∈ ps, p ∈ qs) : Alike ps s t := fun p mem => h p (sub p mem)

theorem Alike.binding {ps : List Point} {s : State w} {t : State w'} (h : Alike ps s t) {a : Addr}
    (mem : .binding a ∈ ps) : t.cellAt a = s.cellAt a := View.binding.inj (h _ mem)

theorem Alike.object {ps : List Point} {s : State w} {t : State w'} (h : Alike ps s t) {a : Addr}
    (mem : .object a ∈ ps) : t.objAt a = s.objAt a := View.object.inj (h _ mem)

theorem Alike.bindingCount {ps : List Point} {s : State w} {t : State w'} (h : Alike ps s t) {r : Nat}
    (mem : .bindingCount r ∈ ps) : (t.cells[r]?).map Array.size = (s.cells[r]?).map Array.size :=
  View.count.inj (h _ mem)

theorem Alike.objectCount {ps : List Point} {s : State w} {t : State w'} (h : Alike ps s t) {r : Nat}
    (mem : .objectCount r ∈ ps) : (t.heap[r]?).map Array.size = (s.heap[r]?).map Array.size :=
  View.count.inj (h _ mem)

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

/-- A symbol changes what an edit stores, never where. -/
@[expose] def fill (σ : Valuation) : Edit → Edit
  | .assign a v => .assign a (Fill.fill σ v)
  | .bind a b => .bind a (Fill.fill σ b)
  | .alloc a o => .alloc a (Fill.fill σ o)
  | .replace a o => .replace a (Fill.fill σ o)

theorem fill_same (e : Edit) : e.fill Val.host = e := by cases e <;> simp [fill, Fill.same]

def closed : Edit → Bool
  | .assign _ v => Fill.closed v
  | .bind _ b => Fill.closed b
  | .alloc _ o | .replace _ o => Fill.closed o

theorem fill_closed {e : Edit} (h : e.closed = true) (σ : Valuation) : e.fill σ = e := by
  cases e <;> simp [fill, Fill.fixed h]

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

@[simp] theorem writes_fill (e : Edit) : (e.fill σ).writes = e.writes := by cases e <;> rfl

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
    | object | objectCount | answer => rfl
  | bind a b =>
    cases p with
    | binding c => exact congrArg View.binding (push_view t.cells a c b fits)
    | slot c =>
      refine congrArg View.slot ((congrArg (Option.map (·.mutable)) (push_view t.cells a c b fits)).trans ?_)
      split <;> rfl
    | bindingCount r => exact congrArg View.count (size_push t.cells _ r b)
    | object | objectCount | answer => rfl
  | alloc a o =>
    cases p with
    | object c => exact congrArg View.object (push_view t.heap a c o fits)
    | objectCount r => exact congrArg View.count (size_push t.heap _ r o)
    | binding | slot | bindingCount | answer => rfl
  | replace a o =>
    cases p with
    | object c => exact congrArg View.object (modify_view t.heap a c _)
    | objectCount r => exact congrArg View.count (size_modify t.heap _ _ r _)
    | binding | slot | bindingCount | answer => rfl

/-- An edit changes no point outside its write set. -/
theorem frame {e : Edit} {t : State w} (fits : e.Fits t) {p : Point} (away : p ∉ e.writes) :
    p.view (e.run t) = p.view t := by
  rw [view_run e fits]
  cases e <;> cases p <;> simp_all [after, writes, Point.view]

/-- After an edit, a point agrees once the edit's own inputs do. -/
theorem agrees {e : Edit} {s : State w} {t : State w'} (fs : e.Fits s) (ft : (e.fill σ).Fits t) {p : Point}
    (same : Agree σ (e.before p) s t) : p.view ((e.fill σ).run t) = (p.view (e.run s)).fill σ := by
  by_cases mem : p ∈ e.writes
  · rw [view_run e fs, view_run (e.fill σ) ft]
    simp only [before, mem, ↓reduceIte] at same
    cases e with
    | assign a v =>
      cases p with
      | binding c =>
        obtain rfl : c = a := by simpa [writes] using mem
        have h := same (.slot c) (by simp)
        simp only [Point.view, View.fill, View.slot.injEq] at h
        simp only [Edit.fill, after, View.fill, ↓reduceIte, View.binding.injEq]
        cases hs : s.cellAt c <;> cases ht : t.cellAt c <;> simp_all [Fill.fill]
      | _ => simp [writes] at mem
    | bind a b =>
      cases p with
      | binding c | slot c =>
        obtain rfl : c = a := by simpa [writes] using mem
        simp [after, Edit.fill, View.fill, Fill.fill]
      | bindingCount r =>
        have h := same (.bindingCount r) (by simp)
        simp only [Point.view, View.fill, View.count.injEq] at h
        simp only [Edit.fill, after, View.fill, h]
      | _ => simp [writes] at mem
    | alloc a o =>
      cases p with
      | object c =>
        obtain rfl : c = a := by simpa [writes] using mem
        simp [after, Edit.fill, View.fill, Fill.fill]
      | objectCount r =>
        have h := same (.objectCount r) (by simp)
        simp only [Point.view, View.fill, View.count.injEq] at h
        simp only [Edit.fill, after, View.fill, h]
      | _ => simp [writes] at mem
    | replace a o =>
      cases p with
      | object c =>
        obtain rfl : c = a := by simpa [writes] using mem
        obtain ⟨_, hs⟩ := Option.isSome_iff_exists.mp fs
        obtain ⟨_, ht⟩ := Option.isSome_iff_exists.mp ft
        simp only [Edit.fill, after, View.fill, ↓reduceIte, hs, ht, Option.map_some]
      | _ => simp [writes] at mem
  · rw [frame fs mem, frame ft (by simpa using mem)]
    simp only [before, mem, ↓reduceIte] at same
    exact same p (by simp)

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

/-- The points determine both stores. -/
private theorem state_ext {x y : State w} (same : ∀ p : Point, p.view x = p.view y)
    (rest : { x with heap := #[], cells := #[] } = { y with heap := #[], cells := #[] }) : x = y := by
  have cells : x.cells = y.cells := rows_ext
    (fun r => by simpa only [Point.view, View.count.injEq] using same (.bindingCount r))
    (fun a => View.binding.inj (same (.binding a)))
  have heap : x.heap = y.heap := rows_ext
    (fun r => by simpa only [Point.view, View.count.injEq] using same (.objectCount r))
    (fun a => View.object.inj (same (.object a)))
  cases x; cases y; simp_all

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

@[expose] def fillAll (σ : Valuation) (es : List Edit) : List Edit := es.map (·.fill σ)

theorem fillAll_same (es : List Edit) : fillAll Val.host es = es := by
  induction es with
  | nil => rfl
  | cons e es ih => simp only [fillAll, List.map_cons, Edit.fill_same] at ih ⊢; rw [ih]

theorem fillAll_closed {es : List Edit} (h : es.all Edit.closed = true) (σ : Valuation) : fillAll σ es = es := by
  induction es with
  | nil => rfl
  | cons e es ih =>
    simp only [List.all_cons, Bool.and_eq_true] at h
    rw [fillAll, List.map_cons, Edit.fill_closed h.1]
    exact congrArg (e :: ·) (ih h.2)

theorem fillAll_append (es fs : List Edit) : fillAll σ (es ++ fs) = fillAll σ es ++ fillAll σ fs := List.map_append

@[simp] theorem writesAll_fill (es : List Edit) : writesAll (fillAll σ es) = writesAll es := by
  simp only [writesAll, fillAll, List.flatMap_map, Edit.writes_fill]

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

private theorem runAll_rest (es : List Edit) (t : State w) :
    { runAll es t with heap := #[], cells := #[] } = { t with heap := #[], cells := #[] } := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih => exact (ih _).trans (by cases e <;> rfl)

/-- Edits change nothing but the stores, so the points decide their result. -/
theorem runAll_ext {es fs : List Edit} {t : State w} (same : ∀ p : Point, p.view (runAll es t) = p.view (runAll fs t)) :
    runAll es t = runAll fs t :=
  Edit.state_ext same ((runAll_rest es t).trans (runAll_rest fs t).symm)

/-- No edit reaches the host's private state. -/
theorem runAll_world (es : List Edit) (t : State w) : (runAll es t).world = t.world := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih => exact (ih _).trans (by cases e <;> rfl)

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
    Agree σ ps { s with region := r } { t with region := q } ↔ Agree σ ps s t := by
  constructor <;> intro h p mem <;> have := h p mem <;> cases p <;> exact this

theorem frameAll {es : List Edit} {t : State w} (fits : FitsAll es t) {p : Point} (away : p ∉ writesAll es) :
    p.view (runAll es t) = p.view t := by
  induction es generalizing t with
  | nil => rfl
  | cons e es ih =>
    simp only [writesAll, List.flatMap_cons, List.mem_append, not_or] at away
    exact (ih fits.2 away.2).trans (Edit.frame fits.1 away.1)

theorem agreesAll {es : List Edit} {s : State w} {t : State w'} (fs : FitsAll es s) (ft : FitsAll (fillAll σ es) t)
    {p : Point} (same : Agree σ (beforeAll es p) s t) :
    p.view (runAll (fillAll σ es) t) = (p.view (runAll es s)).fill σ := by
  induction es generalizing s t with
  | nil => exact same p (by simp [beforeAll])
  | cons e es ih =>
    exact ih fs.2 ft.2 fun q mem => Edit.agrees fs.1 ft.1 fun r inner =>
      same r (List.mem_flatMap.mpr ⟨q, mem, inner⟩)

theorem alikeAll {es : List Edit} {s : State w} {t : State w'} (fs : FitsAll es s) (ft : FitsAll es t)
    {p : Point} (same : Alike (beforeAll es p) s t) : p.view (runAll es t) = p.view (runAll es s) := by
  have := agreesAll (σ := Val.host) fs ((fillAll_same es).symm ▸ ft) same.agree
  rwa [fillAll_same, View.fill_same] at this

/-! ## Answers from the host -/

/-- The host gives every listed answer in the private state that `t` holds. -/
@[expose] def Answered (ps : List Point) (t : State w) : Prop :=
  ∀ ref value, .answer ref value ∈ ps → w.hostRef ref t.world.state = some (value, t.world.state)

theorem Answered.mono {ps qs : List Point} {t : State w} (h : Answered qs t) (sub : ∀ p ∈ ps, p ∈ qs) :
    Answered ps t := fun ref value mem => h ref value (sub _ mem)

theorem Answered.world {ps : List Point} {t u : State w} (h : Answered ps t) (same : u.world = t.world) :
    Answered ps u := fun ref value mem => by rw [same]; exact h ref value mem

theorem beforeAll_answer (es : List Edit) (ref : HostRef) (value : HostValue) :
    beforeAll es (.answer ref value) = [.answer ref value] := by
  induction es with
  | nil => rfl
  | cons e es ih => cases e <;> simp [beforeAll, ih, Edit.before, Edit.writes]

/-- Edits leave the host alone, so it still gives every answer it gave before them. -/
theorem Answered.after {ps : List Point} {es fs : List Edit} {t : State w} (h : Answered (ps.flatMap (beforeAll es)) t) :
    Answered ps (runAll fs t) := fun ref value mem => by
  rw [runAll_world]
  exact h ref value (List.mem_flatMap.mpr ⟨_, mem, by simp [beforeAll_answer]⟩)

end Debundle.Checker.Footprint
end

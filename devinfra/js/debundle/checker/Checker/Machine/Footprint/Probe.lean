module

public import Checker.Machine.Footprint.Edit
public import Std.Data.TreeMap.Lemmas

public section

/-! The probe state, cheap to change and to keep.

The checker follows thousands of statements, and holds on to the state before each step while it tries the next one.
Changing a `State` that something else still holds copies its array of regions, one entry per statement of the program.
A `Probe` shares the linked state and keeps only the rows written since, in a tree. An edit then costs the size of one
row, however large the program is.

`Probe.state` is the state it stands for. Definitions speak about that state, and the checker never builds it to follow
a statement. -/

namespace Debundle.Checker.Footprint

open CoreJS

/-- Rows that replace those of an array with the same index. -/
abbrev Rows (α : Type) := Std.TreeMap Nat (Array α)

namespace Rows

variable {α : Type}

@[expose] def row? (rows : Rows α) (base : Array (Array α)) (r : Nat) : Option (Array α) :=
  match base[r]? with
  | none => none
  | some row => some (rows[r]?.getD row)

@[expose] def over (rows : Rows α) (base : Array (Array α)) : Array (Array α) :=
  base.mapIdx fun r row => rows[r]?.getD row

@[expose] def modify (rows : Rows α) (base : Array (Array α)) (r : Nat) (f : Array α → Array α) : Rows α :=
  match rows.row? base r with
  | none => rows
  | some row => rows.insert r (f row)

theorem getElem?_over (rows : Rows α) (base : Array (Array α)) (r : Nat) : (rows.over base)[r]? = rows.row? base r := by
  simp only [over, row?, Array.getElem?_mapIdx]
  cases base[r]? <;> rfl

theorem over_empty (base : Array (Array α)) : over {} base = base := by
  apply Array.ext_getElem?
  intro r
  rw [getElem?_over, row?]
  cases base[r]? <;> simp

theorem over_modify (rows : Rows α) (base : Array (Array α)) (r : Nat) (f : Array α → Array α) :
    (rows.modify base r f).over base = (rows.over base).modify r f := by
  apply Array.ext_getElem?
  intro q
  rw [Array.getElem?_modify, getElem?_over, getElem?_over]
  unfold modify
  cases here : rows.row? base r with
  | none =>
    by_cases same : r = q
    · subst same; simp [here]
    · simp [same]
  | some row =>
    simp only [row?] at here ⊢
    rw [Std.TreeMap.getElem?_insert]
    by_cases same : r = q
    · subst same
      cases found : base[r]? with
      | none => simp [found] at here
      | some old => simp only [found, Option.some.injEq] at here; simp [here]
    · simp only [same, ↓reduceIte, Nat.compare_eq_eq]

end Rows

structure Probe where
  /-- The linked state. Its current region is not used. -/
  base : State World.probe
  heap : Rows Obj := {}
  cells : Rows Binding := {}
  region : Nat

namespace Probe

variable (s : Probe)

@[expose] def of (s : State World.probe) : Probe := { base := s, region := s.region }

/-- The state that the probe stands for. This builds every region. -/
@[expose] def state : State World.probe :=
  { s.base with heap := s.heap.over s.base.heap, cells := s.cells.over s.base.cells, region := s.region }

@[simp] theorem of_state (s : State World.probe) : (of s).state = s := by
  simp only [of, state, Rows.over_empty]

@[expose] def objects? (r : Nat) : Option (Array Obj) := s.heap.row? s.base.heap r
@[expose] def bindings? (r : Nat) : Option (Array Binding) := s.cells.row? s.base.cells r
@[expose] def objAt (a : Addr) : Option Obj := (s.objects? a.region).bind (·[a.index]?)
@[expose] def cellAt (a : Addr) : Option Binding := (s.bindings? a.region).bind (·[a.index]?)

theorem state_heap (r : Nat) : s.state.heap[r]? = s.objects? r := Rows.getElem?_over ..
theorem state_cells (r : Nat) : s.state.cells[r]? = s.bindings? r := Rows.getElem?_over ..

theorem state_objAt (a : Addr) : s.state.objAt a = s.objAt a := by
  simp only [State.objAt, state_heap, objAt]

theorem state_cellAt (a : Addr) : s.state.cellAt a = s.cellAt a := by
  simp only [State.cellAt, state_cells, cellAt]

@[expose] def view : Point → View
  | .binding a => .binding (s.cellAt a)
  | .slot a => .slot ((s.cellAt a).map (·.mutable))
  | .object a => .object (s.objAt a)
  | .bindingCount r => .count ((s.bindings? r).map Array.size)
  | .objectCount r => .count ((s.objects? r).map Array.size)
  | .answer .. => .answer

theorem view_state (p : Point) : s.view p = p.view s.state := by
  cases p <;> simp only [view, Point.view, state_objAt, state_cellAt, state_heap, state_cells]

@[expose] def run : Edit → Probe
  | .assign a v =>
    { s with cells := s.cells.modify s.base.cells a.region (·.modify a.index fun b => { b with value := some v }) }
  | .bind a b => { s with cells := s.cells.modify s.base.cells a.region (·.push b) }
  | .alloc a o => { s with heap := s.heap.modify s.base.heap a.region (·.push o) }
  | .replace a o => { s with heap := s.heap.modify s.base.heap a.region (·.modify a.index fun _ => o) }

theorem run_state (e : Edit) : (s.run e).state = e.run s.state := by
  cases e <;> simp only [run, state, Rows.over_modify, Edit.run, State.assign]

@[expose] def runAll (es : List Edit) : Probe := es.foldl run s

theorem runAll_state (es : List Edit) : (s.runAll es).state = Footprint.runAll es s.state := by
  induction es generalizing s with
  | nil => rfl
  | cons e es ih => exact (ih _).trans (congrArg _ (s.run_state e))

@[simp] theorem state_region : s.state.region = s.region := by rfl

@[simp] theorem runAll_region (es : List Edit) : (s.runAll es).region = s.region := by
  rw [← state_region, runAll_state, Footprint.runAll_region, state_region]

/-- Continue in another region. -/
@[expose] def enter (r : Nat) : Probe := { s with region := r }

theorem enter_state (r : Nat) : (s.enter r).state = { s.state with region := r } := by rfl

end Probe

end Debundle.Checker.Footprint
end

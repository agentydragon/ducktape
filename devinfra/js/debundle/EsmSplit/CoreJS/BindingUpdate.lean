module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.RegionLocal

@[expose] public section

/-! Assignment changes one binding in an existing row. These laws use the
store itself, independently of the expression or statement that wrote it. -/

namespace CoreJS

variable {W : World}

theorem State.cellAt_assign_other (s : State W) (a : Addr) (v : Val) (c : Addr) (hne : c ≠ a) :
    (s.assign a v).cellAt c = s.cellAt c :=
  cellAt_modify s a _ c hne

private theorem arrayModifyAt_eq_self {α : Type} {xs : Array α} {i : Nat} {f : α → α} {x : α}
    (found : xs[i]? = some x) (same : f x = x) : xs.modify i f = xs := by
  apply Array.ext_getElem?
  intro j
  by_cases h : i = j
  · subst j
    simp [Array.getElem?_modify, found, same]
  · simp [Array.getElem?_modify, h]

theorem State.assign_same {w : World} {s : State w} {a : Addr} {old : Binding} {value : Val}
    (found : s.cellAt a = some old) (same : { old with value := some value } = old) :
    s.assign a value = s := by
  obtain ⟨row, rowFound, cellFound⟩ := Option.bind_eq_some_iff.mp found
  let updateBinding : Binding → Binding := fun b => { b with value := some value }
  have rowSame : row.modify a.index updateBinding = row :=
    arrayModifyAt_eq_self cellFound (f := updateBinding) same
  have cellsSame := arrayModifyAt_eq_self rowFound
    (f := fun cells => cells.modify a.index updateBinding) rowSame
  dsimp [updateBinding] at cellsSame
  cases s
  simp only [State.assign, cellsSame]

private theorem array_modify_comm {γ : Type} (xs : Array γ) {i j : Nat} (f g : γ → γ)
    (hne : i ≠ j) : (xs.modify i f).modify j g = (xs.modify j g).modify i f := by
  apply Array.ext_getElem?
  intro k
  by_cases hi : i = k <;> by_cases hj : j = k <;> simp_all [Array.getElem?_modify]

private theorem array_modify_same {γ : Type} (xs : Array γ) (i : Nat) (f g : γ → γ) :
    (xs.modify i f).modify i g = xs.modify i (fun x => g (f x)) := by
  apply Array.ext_getElem?
  intro k
  by_cases hi : i = k <;> simp [Array.getElem?_modify, hi, Option.map_map, Function.comp_def]

/-- Disjoint assignments commute even at missing addresses, without identifying states by lookup observations. -/
theorem State.assign_comm (s : State W) (a b : Addr) (v w : Val) (hne : a ≠ b) :
    (s.assign a v).assign b w = (s.assign b w).assign a v := by
  simp only [State.assign]
  congr 1
  by_cases hr : a.region = b.region
  · have hi : a.index ≠ b.index := by
      intro he
      exact
        hne
          (by
            cases a; cases b; simp_all)
    simp only [hr, array_modify_same]
    congr 1
    funext bs
    exact array_modify_comm bs _ _ hi
  · exact array_modify_comm s.cells _ _ hr

/-- An update outside a replaced region commutes with that replacement. -/
theorem State.assign_put {r : Nat} (s : State W) (a : Addr) (v : Val) (ha : a.region ≠ r)
    (H : Array Obj) (C : Array Binding) : (s.put r H C).assign a v = (s.assign a v).put r H C := by
  have hh : (s.cells.set! r C)[a.region]? = s.cells[a.region]? := by simp [Ne.symm ha]
  have he :
    (s.cells.set! r C).modify a.region (·.modify a.index fun b => { b with value := some v }) =
      (s.cells.modify a.region (·.modify a.index fun b => { b with value := some v })).set! r
        C := by
    rw [modify_eq_set! _ _ _ #[], modify_eq_set! _ _ _ #[], hh, set!_comm _ (Ne.symm ha)]
  simp only [State.assign, State.put]
  rw [he]

/-- Two certified single-cell writes can run in either order at the same
reached state. Each step sees its input bindings and the same heap; both
leave the allocation region at zero. -/
theorem commuteBindingWrites {s : State W} {left right : M W Flow}
    {a b : Addr} {v u : Val} {xs ys : List Addr}
    (safe : a ≠ b ∧ b ∉ xs ∧ a ∉ ys)
    (first : ∀ t, CellsAgree (· ∈ xs) t s → t.heap = s.heap →
      left t = .ok .normal {t.assign a v with region := 0})
    (second : ∀ t, CellsAgree (· ∈ ys) t s → t.heap = s.heap →
      right t = .ok .normal {t.assign b u with region := 0}) :
    (left >>= fun _ => right >>= fun _ => pure ()) s =
      (right >>= fun _ => left >>= fun _ => pure ()) s := by
  have kept (reads : List Addr) (cell : Addr) (value : Val) (free : cell ∉ reads) :
      CellsAgree (· ∈ reads) {s.assign cell value with region := 0} s := by
    intro addr member
    exact State.cellAt_assign_other s cell value addr (fun h => free (h ▸ member))
  have states :
      {({s.assign a v with region := 0}).assign b u with region := 0} =
        {({s.assign b u with region := 0}).assign a v with region := 0} := by
    simpa only [State.assign] using
      congrArg (fun t : State W => {t with region := 0}) (s.assign_comm a b v u safe.1)
  simp only [M.bind_apply, first s (.refl _ _) rfl, second s (.refl _ _) rfl,
    second _ (kept _ _ v safe.2.2) rfl, first _ (kept _ _ u safe.2.1) rfl, states]

end CoreJS

end

module

public import EsmSplit.CoreJS.RegionLocal

@[expose] public section

/-! Frame names, bundle scope and region ownership for top-level allocation. -/

namespace CoreJS

variable {W : World}

/-- What `declareTops` gives: for each statement, in order, its identity and a frame with the names it declares. -/
def FramesOf (tops : List (Nat × Stmt)) (frames : List (Nat × List (Name × Addr))) : Prop :=
  frames.map (fun f => (f.1, f.2.map (·.1))) = tops.map fun t => (t.1, t.2.bindings.map (·.1))

/-- The module of the bundle, and its scope. -/
def bundleModule (ss : List Stmt) : Module :=
  { name := "main", imports := [], body := (List.range ss.length).zip ss, exports := [] }

def bundleEnv (ss : List Stmt) (frames : List (Nat × List (Name × Addr))) : Env :=
  { vars := (bundleModule ss).scope frames ++ [], this := .undef }

/-! ## The bindings of the bundle are in the regions of their statements -/

theorem newCells_regions :
    ∀ (bs : List (Name × Binding)) {s s' : State W} {frame : List (Name × Addr)},
      newCells bs s = .ok frame s' → (∀ p ∈ frame, p.2.region = s.region) ∧ s'.region = s.region
  | [], s, s', frame, h => by
    unfold newCells at h; cases h; simp
  | (x, b) :: rest, s, s', frame, h => by
    unfold newCells at h
    obtain ⟨c, t1, hc, h⟩ := bind_ok h
    obtain ⟨tail, t2, ht, h⟩ := bind_ok h
    cases h
    have hc' := newCell_region hc
    have ht1 : t1.region = s.region := by
      unfold newCell at hc; split at hc
      · cases hc; rfl
      · cases hc
    obtain ⟨ih1, ih2⟩ := newCells_regions rest ht
    refine ⟨fun p hp => ?_, ih2.trans ht1⟩
    rcases List.mem_cons.1 hp with rfl | hp
    · exact hc'
    · exact (ih1 p hp).trans ht1

theorem declareTops_regions :
    ∀ (tops : List (Nat × Stmt)) {s s' : State W} {frames : List (Nat × List (Name × Addr))},
      declareTops tops s = .ok frames s' → ∀ q ∈ frames, ∀ p ∈ q.2, p.2.region = q.1 + 1
  | [], s, s', frames, h => by
    unfold declareTops at h; cases h; simp
  | (id, stmt) :: rest, s, s', frames, h => by
    unfold declareTops at h
    obtain ⟨frame, t1, hframe, h⟩ := bind_ok h
    obtain ⟨tail, t2, htail, h⟩ := bind_ok h
    cases h
    intro q hq p hp
    rcases List.mem_cons.1 hq with rfl | hq
    · obtain ⟨_, allocated, _⟩ := inRegion_ok_state hframe
      exact (newCells_regions _ allocated).1 p hp
    · exact declareTops_regions rest htail q hq p hp

end CoreJS

end

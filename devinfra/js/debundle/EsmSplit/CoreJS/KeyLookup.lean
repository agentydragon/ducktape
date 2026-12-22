module

@[expose] public section

/-! Association-list membership and lookup for frames and exported bindings. -/

namespace CoreJS

variable {α γ : Type} [BEq α]

theorem lookup_none_iff_not_mem_keys [LawfulBEq α] {k : α} {l : List (α × γ)} :
    l.lookup k = none ↔ k ∉ l.map Prod.fst := by
  simp only [List.lookup_eq_none_iff, bne_iff_ne, List.mem_map, not_exists, not_and]
  exact forall_congr' fun p => forall_congr' fun _ => ne_comm

theorem lookup_mem [LawfulBEq α] {k : α} {v : γ} {l : List (α × γ)} (h : l.lookup k = some v) :
    (k, v) ∈ l := by
  obtain ⟨pre, post, rfl, _⟩ := List.lookup_eq_some_iff.mp h
  simp

theorem lookup_of_mem [LawfulBEq α] {k : α} {v : γ} {l : List (α × γ)} (h : (k, v) ∈ l)
    (unique : ∀ v', (k, v') ∈ l → v' = v) : l.lookup k = some v := by
  have present : l.lookup k ≠ none := fun hnone =>
    (lookup_none_iff_not_mem_keys.mp hnone) (List.mem_map_of_mem h)
  obtain ⟨v', result⟩ := Option.ne_none_iff_exists'.mp present
  rw [result, unique v' (lookup_mem result)]

omit [BEq α] in
theorem nodup_keys {k : α} {v v' : γ} :
    ∀ {l : List (α × γ)}, (l.map (·.1)).Nodup → (k, v) ∈ l → (k, v') ∈ l → v = v'
  | [], _, h, _ => by simp at h
  | p :: l, hnd, h, h' => by
    rw [List.map_cons, List.nodup_cons] at hnd
    rcases List.mem_cons.1 h with e | h <;> rcases List.mem_cons.1 h' with e' | h'
    · rw [← e] at e'; exact (Prod.mk.inj e').2.symm
    · have : p.1 ∈ l.map (·.1) := by
        rw [← e]; exact List.mem_map_of_mem (f := (·.1)) h'
      exact absurd this hnd.1
    · have : p.1 ∈ l.map (·.1) := by
        rw [← e']; exact List.mem_map_of_mem (f := (·.1)) h
      exact absurd this hnd.1
    · exact nodup_keys hnd.2 h h'

end CoreJS

end

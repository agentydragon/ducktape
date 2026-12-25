module

public import EsmSplit.Plan
public import EsmSplit.Semantics

@[expose] public section

namespace EsmSplit

/-- What a valid split guarantees.
1. Every bundle statement runs exactly once.
2. Every name in every statement means, in its new module, the same declaration as in the bundle.
3. For every way of giving meaning to statements (any value type `V`, any world type `W`,
   any `Meaning`, any starting state), the split program ends with the same value for every name
   and the same world (heap, console, …) as the bundle. -/
def Correct (B : UnitSummaries) (P : ModulePlan) : Prop :=
  (P.execOrder.Nodup ∧ ∀ x, x ∈ P.execOrder ↔ x < B.length) ∧
    Hygienic B P ∧
    ∀ (V W : Type) (M : Meaning V W) (s0 : St V W),
      B.exec M s0 P.execOrder = B.exec M s0 (List.range B.length)

/-- **Main theorem.** The decidable checks in `Valid` are enough for `Correct`. -/
theorem split_correct {B : UnitSummaries} {S : ModuleAssignment} {P : ModulePlan} (h : Valid B S P) : Correct B P := by
  obtain ⟨_, _, _, _, _, hyg, _, ⟨hnd, hlt, hall⟩, hord⟩ := h
  have hmem : ∀ x, x ∈ P.execOrder ↔ x < B.length := fun x =>
    ⟨hlt x, fun hx => hall x (List.mem_range.2 hx)⟩
  exact ⟨⟨hnd, hmem⟩, hyg, fun _ _ M s0 => B.exec_reorder M s0 B.length P.execOrder hnd hmem hord⟩

/-- `Valid` without the spec: everything the semantic theorem and the linking need. -/
def Sound (B : UnitSummaries) (P : ModulePlan) : Prop :=
  UniqueDefs B ∧
    ReadsClosed B ∧
    Linkable B P ∧ ExportsUnique B P ∧ Hygienic B P ∧ AssignsHome B P ∧ Permutes B P ∧ OrderOk B P

theorem sound_correct {B : UnitSummaries} {P : ModulePlan} (h : Sound B P) : Correct B P := by
  obtain ⟨_, _, _, _, hyg, _, ⟨hnd, hlt, hall⟩, hord⟩ := h
  have hmem : ∀ x, x ∈ P.execOrder ↔ x < B.length := fun x =>
    ⟨hlt x, fun hx => hall x (List.mem_range.2 hx)⟩
  exact ⟨⟨hnd, hmem⟩, hyg, fun _ _ M s0 => B.exec_reorder M s0 B.length P.execOrder hnd hmem hord⟩

end EsmSplit

end

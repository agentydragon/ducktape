module

public import EsmSplit.CoreJS.Modules.ProgramLink
public import EsmSplit.CoreJS.Transformation.Split.SplitProgram

@[expose] public section

namespace CoreJS

/-- The plan runs the statements in the bundle's order. -/
def OrderKept (ss : List Stmt) (P : EsmSplit.ModulePlan) : Prop :=
  P.execOrder = List.range ss.length

instance (ss : List Stmt) (P : EsmSplit.ModulePlan) : Decidable (OrderKept ss P) := by
  unfold OrderKept; infer_instance

/-- The footprints say what the text says: a statement's `defs` are the names it declares, and every name it
mentions is one of those or among its `eager` and `lazy` names. -/
def FootprintsOfSyntax (ss : List Stmt) (B : EsmSplit.UnitSummaries) : Prop :=
  B.length = ss.length ∧
    ∀ i s,
      ss[i]? = some s →
        (∀ x, x ∈ (B.stmt i).defs ↔ x ∈ s.bindings.map (·.1)) ∧
          ∀ x ∈ s.free, x ∈ (B.stmt i).defs ∨ x ∈ (B.stmt i).eager ++ (B.stmt i).lazy

/-- A decidable, statement-by-statement characterization of `FootprintsOfSyntax`. -/
theorem footprintsOfSyntax_iff (ss : List Stmt) (B : EsmSplit.UnitSummaries) :
    FootprintsOfSyntax ss B ↔
      B.length = ss.length ∧
        ∀ i (h : i < ss.length),
          (∀ x ∈ (B.stmt i).defs, x ∈ ss[i].bindings.map (·.1)) ∧
            (∀ x ∈ ss[i].bindings.map (·.1), x ∈ (B.stmt i).defs) ∧
            ∀ x ∈ ss[i].free, x ∈ (B.stmt i).defs ∨ x ∈ (B.stmt i).eager ++ (B.stmt i).lazy := by
  unfold FootprintsOfSyntax
  refine and_congr Iff.rfl ⟨fun h i hi => ?_, fun h i s hs => ?_⟩
  · have := h i ss[i] (List.getElem?_eq_getElem hi)
    exact ⟨fun x hx => (this.1 x).1 hx, fun x hx => (this.1 x).2 hx, this.2⟩
  · obtain ⟨hi, rfl⟩ := List.getElem?_eq_some_iff.1 hs
    obtain ⟨h1, h2, h3⟩ := h i hi
    exact ⟨fun x => ⟨h1 x, h2 x⟩, h3⟩

instance (ss : List Stmt) (B : EsmSplit.UnitSummaries) : Decidable (FootprintsOfSyntax ss B) :=
  decidable_of_iff _ (footprintsOfSyntax_iff ss B).symm

end CoreJS

end

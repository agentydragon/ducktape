import EsmSplit.Split

/-!
# Authored recipes

`Spec` is the existing authored placement contract. A `Recipe` is a small
boundary around that contract: it is author input, while `Plan` remains the
realized module graph produced for a particular bundle. Keeping the wrapper
thin lets handwritten recipes use today's spec shape without making generated
imports, exports, or schedules part of the authoring API.
-/

namespace EsmSplit

structure Recipe where
  authored : Spec
  deriving Repr

namespace Recipe

/-- Keep construction from today's public authored spec explicit. -/
def ofSpec (authored : Spec) : Recipe :=
  ⟨authored⟩

/-- The authored placement consumed by the checker. -/
def toSpec (recipe : Recipe) : Spec :=
  recipe.authored

/-- Deterministically realize an authored recipe for one source bundle.

The result is a supplied-plan value. It contains planner-derived imports and
glue exports, so it must still go through the ordinary plan checker before it
is used for construction.
-/
def realize (recipe : Recipe) (bundle : Bundle) : Plan :=
  mkPlan bundle recipe.toSpec

theorem ofSpec_toSpec (authored : Spec) : (ofSpec authored).toSpec = authored :=
  rfl

theorem realize_eq_mkPlan (recipe : Recipe) (bundle : Bundle) :
    recipe.realize bundle = mkPlan bundle recipe.toSpec :=
  rfl

end Recipe
end EsmSplit

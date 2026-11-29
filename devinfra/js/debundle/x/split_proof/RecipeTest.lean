import EsmSplit.CoreJS.PlanPlacement
import EsmSplit.Recipe

open CoreJS.PlanPlacement

private def bundle : EsmSplit.Bundle :=
  [{ src := "const seed = 1", defs := ["seed"], effect := true },
   { src := "const result = seed", defs := ["result"], eager := ["seed"], effect := true }]

private def authored : EsmSplit.Spec :=
  { entry := "entry.mjs"
    modules :=
      [("provider.mjs", [.name "seed"]), ("entry.mjs", [.name "result"])]
    order := ["provider.mjs"]
    sequential := true }

private def recipe : EsmSplit.Recipe :=
  .ofSpec authored

def main : IO Unit := do
  let realized := recipe.realize bundle
  have _realized_eq : realized = EsmSplit.mkPlan bundle authored :=
    EsmSplit.Recipe.realize_eq_mkPlan recipe bundle
  unless realized.evalOrder == ["provider.mjs", "entry.mjs"] do
    throw (IO.userError "recipe did not retain the authored module order")
  unless assignments realized == [(0, "provider.mjs"), (1, "entry.mjs")] do
    throw (IO.userError "recipe realization changed authored ownership")
  unless decide (EsmSplit.Faithful bundle authored realized) do
    throw (IO.userError "recipe realization is not faithful to its authored placement")
  have _authored_eq : recipe.toSpec = authored :=
    EsmSplit.Recipe.ofSpec_toSpec authored

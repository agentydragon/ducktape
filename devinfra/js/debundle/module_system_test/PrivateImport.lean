module

public import SplitPlan.Bundle
import SplitPlan.Plan

/-- The proof uses the private import; the statement does not mention it. -/
public theorem PrivateImport.empty_order : ([] : List SplitPlan.ModName) = [] :=
  (rfl : ({ entry := "entry", modules := [] } : SplitPlan.ModuleAssignment).order = [])

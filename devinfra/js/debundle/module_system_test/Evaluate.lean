module

public meta import SplitPlan.Bundle
meta import SplitPlan.Plan
import SplitPlan.Plan

open SplitPlan

-- ModulePlan.evalOrder calls ModuleOrder.visitImports through an ordinary import.
#guard (ModulePlan.mk "entry" []).evalOrder == ["entry"]

/-- info: ["entry"] -/
#guard_msgs in
#eval (ModulePlan.mk "entry" []).evalOrder

example : (ModulePlan.mk "entry" []).evalOrder = ["entry"] := by native_decide

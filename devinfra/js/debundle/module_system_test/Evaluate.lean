module

public meta import EsmSplit.Bundle
meta import EsmSplit.Plan
import EsmSplit.Plan

open EsmSplit

-- ModulePlan.evalOrder calls ModuleOrder.visitImports through an ordinary import.
#guard (ModulePlan.mk "entry" []).evalOrder == ["entry"]

/-- info: ["entry"] -/
#guard_msgs in
#eval (ModulePlan.mk "entry" []).evalOrder

example : (ModulePlan.mk "entry" []).evalOrder = ["entry"] := by native_decide

module

public meta import EsmSplit.Bundle
meta import EsmSplit.Plan
import EsmSplit.Plan

open EsmSplit

-- Plan.evalOrder calls ModuleOrder.visitImports through an ordinary import.
#guard (Plan.mk "entry" []).evalOrder == ["entry"]

/-- info: ["entry"] -/
#guard_msgs in
#eval (Plan.mk "entry" []).evalOrder

example : (Plan.mk "entry" []).evalOrder = ["entry"] := by native_decide

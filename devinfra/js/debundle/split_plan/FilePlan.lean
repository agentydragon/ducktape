module

public import SplitPlan.Plan
import SplitPlan.Splitter

public section

namespace SplitPlan

/-- Public bindings stay at the file entry even when their declarations move.
Statement ordinals refer only to the original source rows. -/
def planFile (summaries : Array UnitSummary) (exports : List (Name × Name)) (spec : ModuleAssignment) :
    ModulePlan :=
  (mkPlanWithImports summaries.toList spec exports).1

/-- Keep the order of imports with the same priority, including sources absent
from the priority list. Named imports precede retained requests on a tie. -/
def orderFileImports {α : Type} (priority : List ModName) (source : α → ModName) (named retained : List α) :
    List α :=
  sortBy (fun req => priority.idxOf (source req)) (named ++ retained)

end SplitPlan

end

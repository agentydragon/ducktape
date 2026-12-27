module

public import SplitPlan.Plan
import SplitPlan.Splitter

public section

namespace SplitPlan

/-- Public bindings stay at the file entry even when their declarations move.
Statement ordinals refer only to the original source rows. -/
def planFile (summaries : Array UnitSummary) (exports : List ESTree.ExportBinding) (spec : ModuleAssignment) :
    ModulePlan :=
  (mkPlanWithImports summaries.toList spec exports).1

end SplitPlan

end

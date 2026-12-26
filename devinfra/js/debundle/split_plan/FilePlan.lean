module

public import SplitPlan.Plan
import SplitPlan.Splitter

public section

namespace SplitPlan

/-- Plan one file. Its public exports form a final synthetic row owned by
the entry module, even when their declarations move to a generated module. -/
def planFile (summaries : Array UnitSummary) (exports : List (Name × Name)) (spec : ModuleAssignment) :
    UnitSummaries × ModulePlan :=
  let publicRow : UnitSummary := {
    src := ""
    lazy := exports.map Prod.snd
    exports := exports.map fun (pub, loc) => (pub, some loc) }
  let bundle := summaries.toList ++ [publicRow]
  let spec := { spec with modules := spec.modules.map fun (owner, units) =>
    (owner, if owner == spec.entry then units ++ [summaries.size] else units) }
  (bundle, mkPlan bundle spec)

/-- Keep the order of imports with the same priority, including sources absent
from the priority list. Named imports precede retained requests on a tie. -/
def orderFileImports {α : Type} (priority : List ModName) (source : α → ModName) (named retained : List α) :
    List α :=
  sortBy (fun req => priority.idxOf (source req)) (named ++ retained)

end SplitPlan

end

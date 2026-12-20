module

public import Operations.Common.Next
import all Operations.Graph

namespace EsmSplit.Approaches.Operations.CommonNext

open CoreJS CoreJS.LinkedBehavior

/-- The raw program identified by the step is the actual graph consumer's
checked program. Both installation and accumulated placement follow. -/
public theorem Step.checked {s moves parts q} (step : Step s moves parts q) :
    LinkedInput.installTemplates step.next.checked.program step.next.templates = .ok step.next.layout.installed ∧
    PlacementIntent.Realizes step.next.before step.next.widths step.next.layout.moves step.next.checked.program := by
  rw [step.target]
  simpa only [GraphState.checked, GraphState.together] using And.intro step.installed step.placed

end EsmSplit.Approaches.Operations.CommonNext

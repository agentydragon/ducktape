module

public import Checker.Common.Next
import Checker.Graph

namespace Debundle.Checker.CommonNext

open CoreJS CoreJS.LinkedBehavior

/-- The raw program identified by the step is the actual graph consumer's
checked program. Both installation and accumulated placement follow. -/
public theorem Step.checked {s moves parts q} (step : Step s moves parts q) :
    LinkedInput.installTemplates step.next.checked.program step.next.templates = .ok step.next.layout.installed ∧
    PlacementIntent.Realizes step.next.before step.next.widths step.next.layout.moves step.next.checked.program := by
  rw [step.target]
  simpa only [GraphState.checked_program] using And.intro step.installed step.placed

end Debundle.Checker.CommonNext

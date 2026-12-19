module

public import Operations.SelectedReceipt
public import Operations.SelectorReadback

public section
namespace EsmSplit.Approaches.Operations.StageChoice

open Resolved SelectorReadback CoreJS ModuleFiles

/-- The permission returned by a successful staging callback. Its inputs are
the actual decoded tree, its inspection and the original resolved steps. -/
structure Bound {s : GraphState} (steps : List Step)
    (ms rows order) (a : BatchAttempt s) {ps input tree w fuel}
    (run : InstalledStartup.Receipt ps input s (PreparedReadback.view s a.parts) tree w fuel) : Prop where
  nonempty : steps ≠ []
  operation : Step.batch steps = .batch ms rows order
  seen : s.inspectBatch [] ms rows order false = .ok a
  full : a.resume.get = .ok .allOutcomes
  checkpoints : ∀ n, beforeJobs w (PreparedReadback.view s a.parts).startupDisplay n s.installed =
    beforeJobs w (PreparedReadback.view s a.parts).startupDisplay n a.candidate
  physical : PreparedReadback.Evidence input s a.parts a.program tree

end EsmSplit.Approaches.Operations.StageChoice
end

module

public import Checker.Startup.Transfer

@[expose] public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {p : Program} {d : Display} {ps : List HostPromise}

/-- Run the source from the checked link. Only a normal return reaches
the FIFO drain, and the drain itself must also complete normally. -/
def checkLinkedStartup (hw : HostPromise.Worlds ps w) (source : CheckedLink p w d) :
    Except String (PLift (StartupCompletes ps p d w referenceFuel)) := do
  let evaluated := Machine.runUnits referenceFuel (unitsOf source.linked) source.ready
  match run : evaluated.bindM (fun _ => Machine.drainJobs referenceFuel referenceFuel) with
  | .ok () final =>
    return ⟨hw, final, by
      rw [MachineCheckpoint.finish]
      simpa only [beforeJobs, M.bind_apply, source.equation, evaluated] using run⟩
  | _ => throw "machine startup did not complete normally"

/-- Use the accepted links and placement at the graph's final display.
Return the same links for observations on the retained callbacks. -/
def GraphState.checkSavedStartup (state : GraphState)
    (hw : HostPromise.Worlds state.promises w) (strength : state.layout.strength = .allOutcomes) :
    Except String (CheckedProbePair state.installed state.layout.installed ×
      PLift (MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay)) := do
  let original ← state.originalLink
  let pair : CheckedProbePair state.installed state.layout.installed := ⟨original.link, ← state.layout.link⟩
  let ⟨completed⟩ ← checkLinkedStartup hw (pair.before.forWorld w state.startupDisplay)
  return (pair, ← checkStartup completed ⟨pair, state.layout.proof⟩ strength)

end Debundle.Checker

end

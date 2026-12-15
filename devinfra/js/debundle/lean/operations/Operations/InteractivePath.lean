module

public import Operations.GraphTrace
public import EsmSplit.CoreJS.InteractiveSchedule

@[expose] public section

namespace EsmSplit.Approaches.Operations.InteractivePath

open CoreJS CoreJS.LinkedBehavior CoreJS.InteractivePath CoreJS.InteractivePath.Schedule

/-- Apply the checked relation to the exact reinstallation of the emitted
modules under the final presentation. Preserve all graph startup premises. -/
theorem installed {state : GraphState} {actual : Except String Program} {output : Program}
    {W : World} {n left right answers globals}
    (cert : Certificate state.installed state.layout.installed W state.startupDisplay
      n left right answers globals)
    (files : state.Readback false actual)
    (reinstalled : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output) :
    ∃ target : CheckedLink output W state.startupDisplay,
      let p := protocol answers globals (cert.names.map Prod.snd)
      let a := path cert.source n left
      let b := path target n right
      Interaction.Equivalent p.contract step step a b ∧
      Interaction.Equivalent p.contract step step b a ∧
      Related p (.finish (runProgram W state.startupDisplay (n + 3) state.installed))
        (.finish (runProgram W state.startupDisplay (n + 3) output)) := by
  rw [Except.ok.inj (reinstalled.symm.trans files.installed)]
  exact ⟨cert.target, cert.equivalent, cert.equivalent.symm, cert.production⟩

end EsmSplit.Approaches.Operations.InteractivePath

end

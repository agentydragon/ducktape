module

public import Checker.Registration.Config
public import Checker.Selector.Realization

@[expose] public section

namespace Debundle.Checker.RegistrationConfig

open CoreJS CoreJS.LinkedBehavior
open SelectorReadback SelectorRealization

variable {state : GraphState} {config : Config}

variable {input : GraphInput} {initial : GraphState} {existing : List String} {enabled : Bool}
  {sources : List (SelectorResolution.Checked input)}
  {scan : Facts} {run : Selection initial existing} {plan : Plan sources run scan enabled}

/-- The same reinstalled candidate has a certified machine startup and
satisfies the registration contract at that very display. -/
def Checked.Registered (v : Checked state config) (candidate : Program) : Prop :=
  match v with
  | .one _ single => ∀ n bits, single.Observed candidate state.startupDisplay n bits
  | .pair .. => False

structure Selected (expected : Option (List Nat))
    (plan : Plan sources run scan enabled) (config : Config) (actual : Except String Program) : Prop where
  pinned : expected = none
  installed : reinstall actual plan.names.state.templates =
    .ok plan.names.state.layout.installed
  startup : MatchedStartup plan.names.state.promises plan.names.state.installed
    plan.names.state.layout.installed plan.names.state.startupDisplay
  registration : ∃ v : Checked plan.names.state config,
    v.Output actual ∧ v.Registered plan.names.state.layout.installed

theorem selected {tree actual expected}
    (staged : Staged (input := input) sources run plan tree actual)
    (full : input.standIns = [])
    (pinned : expected = none)
    (matched : MatchedStartup plan.names.state.promises plan.names.state.installed
      plan.names.state.layout.installed plan.names.state.startupDisplay)
    (v : Checked plan.names.state config) (shared : v.Shared) :
    Selected expected plan config actual := by
  have read := (staged.files full).readback (placementOnly := false) (fun _ => matched)
  have observed := v.readback read
  refine ⟨pinned, read.installed, matched, v, observed, ?_⟩
  cases v with
  | pair => exact False.elim shared
  | one _ single =>
    change plan.names.state.startupDisplay =
      [(single.evidence.checked.scalar, single.evidence.checked.printed)] at shared
    simp only [Checked.Registered, shared]
    exact observed _ read.installed

end Debundle.Checker.RegistrationConfig

end

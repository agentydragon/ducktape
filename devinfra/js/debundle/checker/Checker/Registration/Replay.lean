module

public import Checker.Ordered.Delivery
public import Checker.Registration.Config

open Debundle.Request

@[expose] public section

open CoreJS CoreJS.LinkedBehavior

namespace Debundle.Checker.SecondSite

theorem published {state : GraphState} {spec : CallbackStartup.Spec} {second : Name}
    {ps : List HostPromise} {entry : String} {input : GraphInput} {existing : List String}
    {requests : List Operation} {actual : Except String Program} {keepGoing}
    (log : OrderedDelivery.Accepted ps entry input requests existing keepGoing state)
    (v : Pair state spec second) (read : state.Readback false actual) :
    OrderedDelivery.PublishedLog ps entry input requests existing keepGoing state actual v.Comparison := by
  intro strict
  obtain ⟨initial, initialized, accepted⟩ := log strict
  exact ⟨initial, initialized, accepted, integrated initialized accepted v read⟩

end Debundle.Checker.SecondSite

namespace Debundle.Checker.RegistrationConfig

variable {state : GraphState} {config : Config}

def Checked.PublishedLog (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool)
    (v : Checked state config) (actual : Except String Program) : Prop :=
  OrderedDelivery.PublishedLog ps entry input requests existing keepGoing state actual (match v with
    | .one _ single => OrderedDelivery.Pair single
    | .pair _ _ witness => witness.Comparison)

theorem Checked.published {ps entry input requests existing keepGoing actual}
    (log : OrderedDelivery.Accepted ps entry input requests existing keepGoing state)
    (v : Checked state config) (read : state.Readback false actual) :
    Checked.PublishedLog ps entry input requests existing keepGoing v actual := by
  cases v with
  | one _ single => exact log.published single read
  | pair _ _ pair => exact SecondSite.published log pair read

/-- The same readback witnesses the strict replay, placement and callback
comparison. Replay uses exactly the pinned positions, omitting refusals. -/
def Checked.Replayed (ps : List HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (refused : List LogRefusal) (ids : List Nat)
    (v : Checked state config) (actual : Except String Program) : Prop :=
  OrderedDelivery.Pinned requests refused ids ∧
  OrderedDelivery.Files ps entry input requests existing ids state actual ∧
  v.PublishedLog ps entry input (OrderedDelivery.selectIds requests ids) existing false actual

theorem Checked.replayed {ps entry input requests existing refused ids actual}
    (run : OrderedDelivery.Ran ps entry input requests existing refused state)
    (pinned : OrderedDelivery.Pinned requests refused ids)
    (v : Checked state config) (read : state.Readback false actual) :
    v.Replayed ps entry input requests existing refused ids actual :=
  ⟨pinned, run.files pinned read, v.published (run.replay pinned) read⟩

end Debundle.Checker.RegistrationConfig

end

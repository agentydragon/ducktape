module

public import Operations.NodeVm
public import EsmSplit.CoreJS.NativeSourceCall

public section

namespace EsmSplit.Approaches.Operations

open CoreJS

private theorem optional_source_passes (o : NodeObservations) (base : World) (msg : Told)
    (state : base.σ) (other : o.weakMapSource = true → msg ≠ .host IntrinsicName.functionPrototypeToString
      (.host NativeSource.Receiver.weakMap.identity) [] false) :
    (o.install base).talk msg state = base.talk msg state := by
  by_cases measured : o.weakMapSource = true
  · have miss : NativeSource.recognizes .weakMap msg ≠ true :=
      fun hit => other measured ((NativeSource.recognizes_iff .weakMap msg).mp hit)
    simp [NodeObservations.install, measured, NativeSource.world, miss]
  · simp [NodeObservations.install, measured]

/-- Evaluating the original source method in the VM returns the measured
string and leaves the next request to the same isolated reference state.
This includes Function compilation, calls to previously allocated functions,
unobserved source requests and pending replies, even after specializing reads. -/
theorem nodeVm_source_then_request {ps : List HostPromise} {facts : HostPremises} {o : NodeObservations}
    {s : State (facts.specialize (nodeVmWorld ps o))} {method : Obj}
    (found : s.objAt functionToString = some method) (ordinary : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (n : Nat) (msg : Told)
    (other : msg ≠ .host IntrinsicName.functionPrototypeToString
      (.host NativeSource.Receiver.hasOwnProperty.identity) [] false)
    (otherCtor : o.weakMapSource = true → msg ≠ .host IntrinsicName.functionPrototypeToString
      (.host NativeSource.Receiver.weakMap.identity) [] false) :
    (do
      let result ← callFn (n + 2) (.obj functionToString) (.host NativeSource.Receiver.hasOwnProperty.identity) []
      let reply ← talk msg
      pure (result, reply) : M _ (Val × Request)) s =
    let (reply, state) := (referenceWorld ps none true).talk msg s.world.state
    .ok (.str NativeSource.Receiver.hasOwnProperty.source, reply) { s with world := { s.world with state } } := by
  let base := referenceWorld ps none true
  have keep : (facts.specialize (nodeVmWorld ps o)).talk msg s.world.state =
      (referenceWorld ps none true).talk msg s.world.state := by
    refine Eq.trans (b := (o.install base).talk msg s.world.state) ?_ ?_
    · apply Classical.byContradiction
      intro changed
      exact other (NativeSource.dispatch (observed := .hasOwnProperty) (base := o.install base)
        (facts := facts) (s := s.world.state) changed)
    · exact optional_source_passes o base msg s.world.state otherCtor
  have read : callFn (n + 2) (.obj functionToString) (.host NativeSource.Receiver.hasOwnProperty.identity) [] s =
      .ok (.str NativeSource.Receiver.hasOwnProperty.source) s :=
    NativeSource.callFn_measured (observed := .hasOwnProperty)
      (base := o.install base) (facts := facts) found ordinary code n
  simp only [M.bind_apply, read, talk, keep]
  rfl

end EsmSplit.Approaches.Operations

end

module

public import Operations.NodeVm
public import EsmSplit.CoreJS.NativeSourceCall

public section

namespace EsmSplit.Approaches.Operations

open CoreJS

/-- Evaluating the original source method for any measured receiver in
the VM returns its own string and leaves the next unobserved request to
the same isolated reference state. This includes Function compilation,
calls to previously allocated functions and pending replies. -/
theorem nodeVm_source_then_request {ps : List HostPromise} {facts : HostPremises} {o : NodeObservations}
    {s : State (facts.specialize (nodeVmWorld ps o))} {method : Obj} {r : NativeSource.Receiver}
    (measured : r ∈ o.sources)
    (found : s.objAt functionToString = some method) (ordinary : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (n : Nat) (msg : Told)
    (other : ∀ next ∈ o.sources, msg ≠ .host IntrinsicName.functionPrototypeToString
      (.host next.identity) [] false) :
    (do
      let result ← callFn (n + 2) (.obj functionToString) (.host r.identity) []
      let reply ← talk msg
      pure (result, reply) : M _ (Val × Request)) s =
    let (reply, state) := (referenceWorld ps none true).talk msg s.world.state
    .ok (.str r.source, reply) { s with world := { s.world with state } } := by
  let base := referenceWorld ps none true
  have keep : (facts.specialize (nodeVmWorld ps o)).talk msg s.world.state =
      (referenceWorld ps none true).talk msg s.world.state := by
    apply Classical.byContradiction
    intro changed
    obtain ⟨next, mem, request⟩ := NativeSource.dispatch (observed := o.sources) (base := o.install base)
      (facts := facts) (s := s.world.state) changed
    exact other next mem request
  have read : callFn (n + 2) (.obj functionToString) (.host r.identity) [] s =
      .ok (.str r.source) s :=
    NativeSource.callFn_measured (base := o.install base) (facts := facts) measured found ordinary code n
  simp only [M.bind_apply, read, talk, keep]
  rfl

end EsmSplit.Approaches.Operations

end

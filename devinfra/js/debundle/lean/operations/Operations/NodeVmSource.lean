module

public import Operations.NodeVm
public import EsmSplit.CoreJS.NativeSourceCall

public section

namespace EsmSplit.Approaches.Operations

open CoreJS

/-- A changed reference reply is exactly a measured global property,
without any change to host state. No identifier read can be changed. -/
theorem vmConstructor_read {base : World} {globals : List VmConstructor}
    {ref : HostRef} {state : base.σ}
    (changed : (withVmConstructors base globals).hostRef ref state ≠ base.hostRef ref state) :
    ∃ c ∈ globals, ref = .property "globalThis" c.key ∧
      (withVmConstructors base globals).hostRef ref state = some (.identity c.identity, state) := by
  cases found : globals.find? (fun c => c.ref == ref) with
  | none => exact False.elim (changed (by simp [withVmConstructors, found]))
  | some c =>
    have eq : c.ref = ref := by simpa using List.find?_some found
    exact ⟨c, List.mem_of_find?_eq_some found, eq.symm, by simp only [withVmConstructors, found]⟩

/-- Adding any number of other observations leaves an unmeasured receiver
unchanged, even if two measured functions have the same prototype. -/
theorem installTags_frame (base : World) (tags : List (NativeSource.Receiver × MethodTag))
    (r : NativeSource.Receiver) (absent : ∀ t, (r, t) ∉ tags) :
    (installTags base tags).hostObject r.identity = base.hostObject r.identity := by
  induction tags generalizing base with
  | nil => rfl
  | cons pair rest ih =>
    obtain ⟨other, tag⟩ := pair
    have different : r.identity ≠ other.identity := by
      intro same
      have eq := NativeSource.Receiver.identity_injective same
      exact absent tag (by simp [eq])
    let next := NativeSource.withFunctionTag base other.identity tag.own tag.ordinaryCallable
    change (installTags next rest).hostObject r.identity = _
    rw [ih next (fun t mem => absent t (List.mem_cons_of_mem _ mem))]
    apply Classical.byContradiction
    intro changed
    exact different (NativeSource.withFunctionTag_changed (base := base) (name := r.identity)
      (receiver := other.identity) (own := tag.own) (builtin := tag.ordinaryCallable) changed).1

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
  let base := nodeVmBase ps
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

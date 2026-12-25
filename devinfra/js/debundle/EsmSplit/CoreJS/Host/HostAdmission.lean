module

public import EsmSplit.CoreJS.Host.HostPromise

@[expose] public section

namespace CoreJS

/-- A promised reference is a direct reply. A represented property in
the fallback store cannot stand in for this observation. -/
theorem World.stableRead_iff_respond {w : World} {ref : HostRef} {value : HostValue} :
    w.StableRead ref value ↔ ∀ s, w.respond (.read ref) s = .ok (.inl value, s) := by
  constructor
  · intro h s
    simp [World.respond, World.observeRef, h s]
  · intro h s
    have reply : w.observeRef ref s = some (.inl value, s) := by
      specialize h s
      cases observed : w.observeRef ref s <;> simp [World.respond, observed] at h
      exact congrArg some h
    have direct := (World.observeRef_reply_iff w ref s (.inl value) s).mp reply
    cases found : w.hostRef ref s with
    | none => cases ref <;> simp [World.RefReply, found] at direct
    | some result =>
      rcases result with ⟨v, next⟩
      simpa [World.RefReply, found, eq_comm] using direct

namespace HostPremises

/-- Distinct handles can denote the same object. Two missing
classifications supply no identity evidence. -/
def sameOwner (w : World) (a b : String) : Bool :=
  a == b || match w.hostObject a, w.hostObject b with
    | some x, some y => x.identity == y.identity
    | _, _ => false

def guardsProperty (facts : HostPremises) (w : World) (owner key : String) : Bool :=
  facts.refs.any fun
    | (.property target k, _) => k == key && sameOwner w owner target
    | _ => false

/-- Specializing a read would hide a replacement in the underlying world.
Decline writes to that slot, including handed values, before committing
any effects. Binding and type observations imply no property restriction. -/
def startupWorld (facts : HostPremises) (base : World) : World :=
  facts.specialize { base with
    hostSet := fun owner key v s =>
      if facts.guardsProperty base owner key then none else base.hostSet owner key v s }

theorem satisfied_startupWorld (facts : HostPremises) (base : World) :
    facts.Satisfied (facts.startupWorld base) :=
  facts.satisfied_specialize _

theorem reject_alias_write {facts : HostPremises} {w : World} {owner target key : String}
    {value : HostValue} (row : (.property target key, value) ∈ facts.refs)
    (alias : sameOwner w owner target = true) (v : HostWrite) (s : w.σ) :
    ∃ why, (facts.startupWorld w).respond (.write owner key v) s = .error (.model why) := by
  have protectedSlot : facts.guardsProperty w owner key = true :=
    List.any_eq_true.mpr ⟨_, row, by simp [alias]⟩
  simp [startupWorld, specialize, World.respond, protectedSlot]

theorem unguarded_write {facts : HostPremises} {w : World} {owner key : String}
    (free : facts.guardsProperty w owner key = false) (v : HostWrite) (s : w.σ) :
    (facts.startupWorld w).respond (.write owner key v) s = w.respond (.write owner key v) s := by
  simp [startupWorld, specialize, World.respond, free]

end HostPremises

namespace HostPromise

def rootKey? : HostPromise → Option String
  | .objectPrototypeOwnAbsent k => some k
  | _ => none

/-- Build the named guards for the reference world.
This does not check the initial heap or confer admission on a supplied world. -/
def rootGuards (ps : List HostPromise) : List (PropertyKey × String) :=
  (ps.filterMap rootKey?).map fun k => (.str k, (objectPrototypeOwnAbsent k).id)

/-- The write guard belongs to the world. Initial absence is a separate
fact about the actual linked heap, even when a read returns undefined. -/
structure StartupAdmission {w : World} (ps : List HostPromise) (ready : State w) : Prop where
  admitted : Worlds ps w
  initial : ∀ k, objectPrototypeOwnAbsent k ∈ ps → ready.RootOwnAbsent (.str k)

def rootOK {w : World} (ready : State w) (k : String) : Bool :=
  match ready.objAt objectProto with
  | none => false
  | some root =>
    decide ((PropertyKey.str k, (objectPrototypeOwnAbsent k).id) ∈ w.absentRootKeys ∧
      root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ root.props.lookup (.str k) = none)

theorem rootOK_iff {w : World} {s : State w} {k : String} :
    rootOK s k = true ↔ (objectPrototypeOwnAbsent k).Satisfied w ∧ s.RootOwnAbsent (.str k) := by
  cases found : s.objAt objectProto <;> simp [rootOK, State.RootOwnAbsent, found, Satisfied]

/-- Project stable observations from the facts. For each requested root
restriction, additionally check its named guard and starting descriptor.
Native iteration still requires its own checked descriptor and seal path. -/
def admitStartup {facts : HostPremises} {w : World} (observed : facts.Satisfied w)
    (ready : State w) (ps : List HostPromise) : Except String (PLift (StartupAdmission ps ready)) := do
  let ⟨rows⟩ ← admitObservations observed (ps.filter fun p => p.rootKey?.isNone)
  match checked : (ps.filterMap rootKey?).find? (fun k => !rootOK ready k) with
  | some k => throw s!"startup requires a guarded, initially absent root key for {(objectPrototypeOwnAbsent k).id}"
  | none =>
    have valid (k) (member : objectPrototypeOwnAbsent k ∈ ps) :
        (objectPrototypeOwnAbsent k).Satisfied w ∧ ready.RootOwnAbsent (.str k) := by
      have ok := List.find?_eq_none.mp checked k (List.mem_filterMap.mpr ⟨_, member, rfl⟩)
      exact rootOK_iff.mp (by simpa using ok)
    return ⟨⟨by
      intro p hp
      cases p with
      | objectPrototypeOwnAbsent k => exact (valid k hp).1
      | _ => exact rows _ (List.mem_filter.mpr ⟨hp, rfl⟩),
      fun k hk => (valid k hk).2⟩⟩

/-- The guard follows the address, including writes through aliases. A
pre-existing seal or an earlier guard may determine the diagnostic id. -/
theorem StartupAdmission.reject_replacement {w : World} {ps : List HostPromise}
    {ready s : State w} {k : String} {o : Obj} {f : Obj → Obj}
    (h : StartupAdmission ps ready) (member : objectPrototypeOwnAbsent k ∈ ps)
    (found : s.objAt objectProto = some o) (present : (f o).props.lookup (.str k) ≠ none) :
    ∃ id, writeObj objectProto f s = .violated id := by
  cases sealedAt : w.sealedBy objectProto with
  | some id => exact ⟨id, by simp [writeObj, sealedAt, violate]⟩
  | none =>
    cases guard : s.rootWriteViolation objectProto f with
    | some id => exact ⟨id, by simp [writeObj, sealedAt, guard, violate]⟩
    | none =>
      have allowed := State.rootWriteViolation_sound (key := .str k)
        (promise := (objectPrototypeOwnAbsent k).id) found (h.admitted _ member) guard
      exact False.elim (present allowed.2.2.2)

private theorem filtered_reads {written : List HostRef} {r : HostRef} (hit : r ∈ written)
    (ps : List HostPromise) : ∀ p ∈ (withoutReads written ps).1, ∀ v, (r,v) ∉ p.reads := by
  induction ps with
  | nil => simp [withoutReads]
  | cons p ps ih =>
    simp only [withoutReads]
    cases h : omitReads written p with
    | none => exact ih
    | some retained =>
      intro q member v found
      rcases List.mem_cons.mp member with eq | tail
      · subst q
        unfold omitReads at h
        split at h
        · rename_i untouched
          cases h
          simp at untouched
          exact untouched r v found hit
        · cases p <;> try contradiction
          dsimp only at h
          split at h
          · cases h
            simp only [reads] at found
            have absent := (List.mem_filter.mp found).2
            simp [hit] at absent
          · contradiction
      · exact ih q tail v found

private theorem no_match {α β : Type} {f : α → Option β} (xs : List α)
    (miss : ∀ x, f x = none) : xs.findSome? f = none := by
  induction xs with
  | nil => rfl
  | cons x xs ih => simp [List.findSome?, miss, ih]

/-- After a source write, no later observation table can authorize the
constructor again, even if several promises originally described it. -/
theorem observedBinding_after_write (ps : List HostPromise) (binding identity : String)
    {written : List HostRef} (hit : HostRef.binding binding ∈ written) :
    observedBinding? (withoutReads written ps).1 binding identity = none := by
  unfold observedBinding?
  apply no_match
  rintro ⟨p, member⟩
  have missing := filtered_reads hit ps p member (.identity identity)
  cases p with
  | observations name facts =>
    have absent : facts.refs.lookup (.binding binding) ≠ some (.identity identity) := by
      intro found
      obtain ⟨pre, post, eq, _⟩ := List.lookup_eq_some_iff.mp found
      apply missing
      simp [reads, eq]
    simp [readEvidence, absent]
  | _ => rfl

private theorem intrinsic_observations {facts : HostPremises} {d : StableIntrinsic}
    (found : (observationEvidence facts (.intrinsic d)).isSome = true) :
    ∀ row ∈ (intrinsic d).reads, row ∈ facts.refs := by
  have present {ref : HostRef} {value : HostValue} (ok : facts.refs.lookup ref = some value) :
      (ref,value) ∈ facts.refs := by
    obtain ⟨_, _, eq, _⟩ := List.lookup_eq_some_iff.mp ok
    simp [eq]
  by_cases binding : facts.refs.lookup (.binding d.binding.name) = some (.identity d.binding.identity.handle)
  · intro row member
    simp only [reads, List.mem_cons] at member
    rcases member with rfl | property
    · exact present binding
    cases constant : d.constant with
    | true => simp [constant] at property
    | false =>
      simp [constant] at property
      subst row
      apply present
      apply Classical.byContradiction
      intro missing
      simp [observationEvidence, readEvidence, binding, constant, missing] at found
  · simp [observationEvidence, readEvidence, binding] at found

/-- Removing a written reference also excludes descriptors implied by a
retained observation table. Constants require just their binding; other
descriptors additionally require their property read. -/
theorem intrinsic_after_write (ps : List HostPromise) {written : List HostRef} {ref : HostRef}
    (hit : ref ∈ written) {d : StableIntrinsic} {value : HostValue}
    (uses : (ref, value) ∈ (intrinsic d).reads) :
    d ∉ intrinsics (withoutReads written ps).1 := by
  intro member
  obtain ⟨q, source, same⟩ := List.mem_filterMap.mp member
  cases q <;> try contradiction
  cases same
  simp only [closure, List.mem_flatMap, List.mem_cons] at source
  obtain ⟨p, hp, direct | implied⟩ := source
  · subst p
    exact filtered_reads hit ps _ hp value uses
  · apply filtered_reads hit ps p hp value
    cases p with
    | observations name facts =>
      exact intrinsic_observations (List.mem_filter.mp implied).2 _ uses
    | _ => simp [implies] at implied

end HostPromise

end CoreJS

end

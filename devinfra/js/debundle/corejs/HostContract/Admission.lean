module

public import CoreJS.HostContract.Promise

@[expose] public section

namespace CoreJS

/-- A promised reference is a direct reply. A represented property in
the fallback store cannot stand in for this observation. -/
theorem World.initialRead_iff_respond {w : World} {ref : HostRef} {value : HostValue} :
    w.InitialRead ref value ↔ w.respond (.read ref) w.init = .ok (.inl value, w.init) := by
  constructor
  · intro h
    simp [World.respond, World.observeRef, h]
  · intro h
    have reply : w.observeRef ref w.init = some (.inl value, w.init) := by
      cases observed : w.observeRef ref w.init <;> simp [World.respond, observed] at h
      exact congrArg some h
    have direct := (World.observeRef_reply_iff w ref w.init (.inl value) w.init).mp reply
    cases found : w.hostRef ref w.init with
    | none => cases ref <;> simp [World.RefReply, found] at direct
    | some result =>
      rcases result with ⟨v, next⟩
      simpa [World.RefReply, found, eq_comm] using direct

/-- A concrete admitted execution can save the constructor, replace it via
the global object, then read a different binding. No hypothesis about later
states is needed for the initial observation. -/
theorem HostPromise.admits_global_replacement (bits : UInt64) :
    ∃ (w : World) (next : w.σ),
      HostPromise.Worlds [.unreplacedBinding "Array" IntrinsicName.array] w ∧
      w.respond (.read (.binding "Array")) w.init = .ok (.inl (.identity IntrinsicName.array), w.init) ∧
      w.respond (.write (.embedder "globalThis") "Array" (.prim (.num (Float.ofBits bits)))) w.init =
        .ok (.ret .undef, next) ∧
      w.respond (.read (.binding "Array")) next = .ok (.inl (.number bits), next) := by
  let w : World := {
    σ := Bool
    init := false
    step := fun _ _ _ s => (.ret .undef, s)
    talk := fun _ s => (.unknown "no calls", s)
    hostSet := fun
      | .embedder "globalThis", "Array", .prim (.num _), _ => some (.ret .undef, true)
      | _, _, _, _ => none
    hostRef := fun
      | .binding "Array", s => some (if s then .number bits else .identity IntrinsicName.array, s)
      | _, _ => none }
  refine ⟨w, true, ?_, rfl, rfl, rfl⟩
  intro p mem
  obtain rfl := List.mem_singleton.mp mem
  rfl

namespace HostPremises

/-- Distinct handles can denote the same object. Two missing
classifications supply no identity evidence. -/
def sameOwner (w : World) (a b : HostIdentity) : Bool :=
  a == b || match w.hostObject a, w.hostObject b with
    | some x, some y => x.identity == y.identity
    | _, _ => false

def guardsProperty (facts : HostPremises) (w : World) (owner : HostIdentity) (key : String) : Bool :=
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

theorem reject_alias_write {facts : HostPremises} {w : World} {owner target : HostIdentity} {key : String}
    {value : HostValue} (row : (.property target key, value) ∈ facts.refs)
    (alias : sameOwner w owner target = true) (v : HostWrite) (s : w.σ) :
    ∃ why, (facts.startupWorld w).respond (.write owner key v) s = .error (.model why) := by
  have protectedSlot : facts.guardsProperty w owner key = true :=
    List.any_eq_true.mpr ⟨_, row, by simp [alias]⟩
  simp [startupWorld, specialize, World.respond, protectedSlot]

theorem unguarded_write {facts : HostPremises} {w : World} {owner : HostIdentity} {key : String}
    (free : facts.guardsProperty w owner key = false) (v : HostWrite) (s : w.σ) :
    (facts.startupWorld w).respond (.write owner key v) s = w.respond (.write owner key v) s := by
  simp [startupWorld, specialize, World.respond, free]

end HostPremises

namespace HostPromise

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
theorem observedBinding_after_write (ps : List HostPromise) (binding : String) (identity : HostIdentity)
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
  by_cases binding : facts.refs.lookup (.binding d.binding.name) = some (.identity (.intrinsic d.binding.identity))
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

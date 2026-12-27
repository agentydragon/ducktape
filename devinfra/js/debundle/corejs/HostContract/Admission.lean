module

public import CoreJS.HostContract.Promise

@[expose] public section

namespace CoreJS

/-- A single admitted world can replace Array by a call,
an opaque conversation that throws, or an effectful read. Each path leads
to the same changed binding. Admission constrains only the first read. -/
theorem HostPromise.admits_effectful_replacement (bits : UInt64) :
    ∃ (w : World) (next : w.σ),
      HostPromise.Worlds [.unreplacedBinding "Array" IntrinsicName.array] w ∧
      w.respond (.read (.binding "Array")) w.init = .ok (.inl (.identity IntrinsicName.array), w.init) ∧
      w.respond (.call (.embedder "patch") .undef []) w.init = .ok (.ret .undef, next) ∧
      w.respond (.message (.host (.embedder "patch") (.prim .undef) [] false)) w.init =
        .ok (.throw (.prim .undef), next) ∧
      w.respond (.read (.property (.embedder "other") "getter")) w.init = .ok (.inl .undef, next) ∧
      w.respond (.read (.binding "Array")) next = .ok (.inl (.number bits), next) := by
  let w : World := {
    σ := Bool
    init := false
    step := fun _ _ _ _ => (.ret .undef, true)
    talk := fun _ _ => (.throw (.prim .undef), true)
    hostRef := fun
      | .binding "Array", s => some (if s then .number bits else .identity IntrinsicName.array, s)
      | .property (.embedder "other") "getter", _ => some (.undef, true)
      | _, _ => none }
  refine ⟨w, true, ?_, rfl, rfl, rfl, rfl, rfl⟩
  intro p mem
  obtain rfl := List.mem_singleton.mp mem
  rfl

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

/-- The executable startup realm admits the original constructor at entry.
After a write through the global object, both the binding and the property
return the replacement and `typeof` reports its new type. -/
theorem HostPromise.admits_global_replacement (n : Float) :
    let p : HostPremises := { refs := [(.binding "Array", .identity IntrinsicName.array)] }
    let w := p.startupWorld World.probe
    HostPromise.Worlds [.unreplacedBinding "Array" IntrinsicName.array] w ∧
      w.respond (.read (.binding "Array")) w.init = .ok (.inl (.identity IntrinsicName.array), w.init) ∧
      ∃ next, w.respond (.write (.embedder "globalThis") "Array" (.prim (.num n))) w.init =
        .ok (.ret .undef, next) ∧
      w.respond (.read (.binding "Array")) next = .ok (.inl (.number n.toBits), next) ∧
      w.respond (.read (.property (.embedder "globalThis") "Array")) next = .ok (.inl (.number n.toBits), next) ∧
      w.globalTypeof "Array" next = some (.ret (.str "number"), next) := by
  refine ⟨?_, rfl, _, rfl, rfl, rfl, rfl⟩
  intro p mem
  obtain rfl := List.mem_singleton.mp mem
  rfl

namespace HostPremises

/-- Every admitted write changes the observed property, including through
a second handle for the same receiver. The base state need not be comparable. -/
theorem observe_alias_write {p : HostPremises} {w : World} {owner target : HostIdentity} {key : String}
    (owned : p.owns w (location w (.property owner key)) = true)
    (allowed : writable (location w (.property owner key)) = true)
    (alias : location w (.property target key) = location w (.property owner key))
    (v : HostWrite) (s : Realm w.σ) :
    ∃ next, (p.startupWorld w).hostSet owner key v s = some (.ret .undef, next) ∧
      (p.startupWorld w).observeRef (.property target key) next =
        some (match direct v with | some x => .inl x | none => .inr v.value, next) := by
  cases stored : direct v <;>
    simp [startupWorld, owned, allowed, World.observeRef, Realm.store, alias, stored]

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

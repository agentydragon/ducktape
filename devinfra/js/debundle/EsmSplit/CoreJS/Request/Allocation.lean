module

public import EsmSplit.CoreJS.Request.Frame

@[expose] public section

/-! # Opaque object and callback allocation

Allocation extends a closed capability envelope by the newly issued object address.
An intrinsic prototype must already belong to the envelope. -/

namespace CoreJS

variable {W : World}

theorem frames_alloc (r R) (o : Obj) : Frames r R (alloc o : M W Addr) := by
  constructor
  · intro s H C hr
    simp only [alloc, State.put]
    have hh : (s.heap.set! r H)[s.region]? = s.heap[s.region]? := by simp [Ne.symm hr]
    rw [hh]
    cases s.heap[s.region]? <;> simp only [Res.put, State.put, set!_comm _ (Ne.symm hr)]
  · intro s hr
    unfold alloc
    split
    · rename_i objs entry
      refine ⟨by simp [hr], rfl, (fun _ _ => rfl), rfl, (fun _ h => h), ?_, ?_,
        fun _ h => h, ⟨by simp, rfl⟩, List.prefix_refl _, List.prefix_refl _,
        ⟨fun q ne => ⟨by simp [Ne.symm ne], rfl⟩, fun _ b h => ⟨b.value, h⟩⟩⟩
      · intro a outside _
        rw [objAt_push entry]
        split
        · rename_i eq
          exact (outside (congrArg Addr.region eq)).elim
        · rfl
      · intro active key _ _ ⟨root, found, proto, absent⟩
        have different : objectProto ≠ ⟨s.region, objs.size⟩ := fun h => active ((congrArg Addr.region h).symm)
        exact ⟨root, by simp only [objAt_push entry, different, ↓reduceIte, found], proto, absent⟩
    · exact Preserves.refl r R s

private def withObject (A : HeapNode → Prop) (a : Addr) (node : HeapNode) : Prop :=
  A node ∨ node = .obj a

private theorem access_alloc {cells A} {s t : State W} {o a} (hs : Access cells A s)
    (safe : ∀ node ∈ o.nodes, A node) (run : alloc o s = .ok a t) :
    Access cells (withObject A a) t := by
  unfold alloc at run
  split at run
  · rename_i objs hobjs
    cases run
    refine ⟨fun b hb => Or.inl (hs.handed b hb), fun b hb => Or.inl (hs.supplied b hb), ?_⟩
    intro node target hn he
    apply Or.inl
    cases he with
    | @obj b obj target ho hm =>
      rw [objAt_push hobjs] at ho
      split at ho
      · cases ho; exact safe _ hm
      · rename_i hne
        rcases hn with hn | hn
        · exact hs.closed _ _ hn (.obj ho hm)
        · cases hn; exact False.elim (hne rfl)
    | cell hc hm =>
      rcases hn with hn | hn
      · exact hs.closed _ _ hn (.cell hc hm)
      · cases hn
  · cases run

/-- Raw allocation preserves a fixed envelope containing every possible fresh object
outside the protected region, provided the new record's outgoing edges already lie in it. -/
theorem reachFrame_alloc {r R cells A} (o : Obj) (safe : ∀ node ∈ o.nodes, A node)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) :
    ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr) := by
  apply ReachFrame.of_frames (frames_alloc r R o)
  · intro s _ _ roots
    unfold alloc
    split <;> exact ⟨roots.queued, roots.errors⟩
  intro s hs hr
  cases run : alloc o s with
  | ok a t =>
    have ha := outside a (alloc_region run ▸ hr)
    have same : withObject A a = A := by
      funext node
      exact propext ⟨fun h => h.elim id (fun eq => eq ▸ ha), Or.inl⟩
    exact ⟨ha, same ▸ access_alloc hs safe run⟩
  | throw
  | unknown
  | fuel =>
    unfold alloc at run
    split at run <;> cases run <;> exact hs
  | violated _ =>
    unfold alloc at run
    split at run <;> cases run <;> exact hs

theorem reachFrame_allocSymbol {r R cells A}
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) :
    ReachFrame G r R cells A (SafeVal A) (allocSymbol : M W Val) :=
  (reachFrame_alloc _ (by simp [Obj.nodes]) outside).bind fun a _ =>
    reachFrame_pure r R cells A (Val.symbol (.fresh a)) (by simp [SafeVal, Val.nodes])

private def parentOf (proto : Option WVal) : M W (Option Addr) :=
  match proto with
  | none => pure (some objectProto)
  | some p => do
    return some (← requireObj "object prototype" (← fromW p))

private theorem frames_requireObj (r R) (v : Val) :
    Frames r R (requireObj "object prototype" v : M W Addr) := by
  cases v <;>
    first
    | exact frames_throwVal r R _
    | exact frames_pure r R _
    | exact frames_unknown r R _

private theorem parent_safe (r R cells A) (proto : Option WVal)
    (root : proto = none → A (.obj objectProto)) :
    ReachFrame G r R cells A (fun parent => ∀ a ∈ parent, A (.obj a)) (parentOf (W := W) proto) := by
  cases proto with
  | none => exact reachFrame_pure r R cells A _ (by simpa using root rfl)
  | some p =>
    apply (reachFrame_fromW r R cells A p).bind
    intro v hv
    have req :
      ReachFrame G r R cells A (fun a => A (.obj a))
        (requireObj "object prototype" v : M W Addr) := by
      apply ReachFrame.of_frames (frames_requireObj r R v)
      · intro s _ _ roots
        cases v <;> exact roots
      intro s hs hr
      cases v <;>
        first
        | exact hs
        | exact ⟨safeVal_obj.1 hv, hs⟩
        | exact ⟨by simp [SafeVal, Val.nodes], hs⟩
    exact req.bind fun a ha => reachFrame_pure r R cells A _ (by simpa using ha)

private theorem perform_newObject_eq (call : Call W) (construct : Val → List Val → M W Val)
    (code cells proto) :
    perform call construct code cells (.newObject proto) =
      (do
        let parent ← parentOf proto
        let a ← alloc { proto := parent, props := [] }
        let w ← toW (.obj a)
        pure (Told.value w)) := by
  have mapSome (m : M W Addr) : some <$> m = (m >>= fun a => pure (some a)) := rfl
  cases proto <;> simp only [perform, parentOf, mapSome, bind_assoc, pure_bind]

/-- Object.create returns a safe fresh object when it succeeds.
Its prototype can only be the supplied argument. -/
theorem reachFrame_objectCreate {r R cells A} (args : List Val)
    (prototype : SafeVal A (args.getD 0 .undef)) (outside : ∀ a : Addr, Runs G r a.region → A (.obj a)) :
    ReachFrame G r R cells A (SafeVal A) (objectCreate (W := W) args) := by
  have fresh (parent : Option Addr) (hp : ∀ a ∈ parent, A (.obj a)) :
    ReachFrame G r R cells A (SafeVal A)
      (Val.obj <$> alloc { proto := parent, props := [] } : M W Val) := by
    apply
      (reachFrame_alloc _ _ outside).bind
        (fun a ha => reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha))
    intro node hn
    cases parent with
    | none => simp [Obj.nodes] at hn
    | some a =>
      have eq : node = .obj a := by simpa [Obj.nodes] using hn
      exact eq ▸ hp a rfl
  have bad (why : String) : ReachFrame G r R cells A (SafeVal A) (throwErr .type why : M W Val) :=
    ReachFrame.of_frames (frames_throwVal r R _) (fun _ _ _ roots => roots) fun s hs _ => ⟨by simp [SafeVal, Val.nodes], hs⟩
  cases h : args.getD 0 .undef <;> simp only [objectCreate, h, requireObj, pure_bind]
  all_goals
    try
      first
      | exact fresh none (by simp)
      | exact bad _
      | exact reachFrame_unknown r R cells A _ _
  all_goals
    split <;>
      first
      | exact fresh none (by simp)
      | exact fresh _ (by simpa using (safeVal_obj.1 (h ▸ prototype)))
      | exact reachFrame_unknown r R cells A _ _

/-- The largest envelope excluding the protected region and the initializer's read cells.
Its closure under heap edges is still an obligation on the initial state. -/
def Unprotected (r : Nat) (R : Addr → Prop) : HeapNode → Prop
  | .obj a => a.region ≠ r
  | .cell a => a.region ≠ r ∧ ¬R a

theorem unprotected_away (r R) : Away r R (Unprotected r R) := by
  constructor
  · intro n hn
    cases n with
    | obj => exact hn
    | cell => exact hn.1
  · intro a h; exact h.2

/-- A default prototype is the intrinsic Object.prototype. An explicit prototype comes from a handle. -/
theorem perform_newObject (r R cells) {A} (call : Call W) (construct : Val → List Val → M W Val)
    (code proto) (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (root : proto = none → A (.obj objectProto)) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.newObject proto)) := by
  rw [perform_newObject_eq]
  refine (parent_safe r R cells A proto root).bind fun parent hp => ?_
  refine (reachFrame_alloc _ ?_ outside).bind fun a ha =>
    (reachFrame_toW r R cells A (.obj a) (safeVal_obj.2 ha)).bind fun w _ =>
      reachFrame_pure r R cells A (Told.value w) trivial
  cases parent <;> simp_all [Obj.nodes]

/-- Both callback forms inherit from Function.prototype and expose precisely the
supplied captures. A constructible callback also allocates an own prototype
inheriting from Object.prototype; the two fresh objects point to each other. -/
theorem perform_newFunction (r R cells) {A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code part name length constructible)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (functionRoot : A (.obj functionProto)) (objectRoot : A (.obj objectProto)) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.newFunction part name length constructible)) := by
  apply ReachFrame.ofSupplied
  intro supplied
  cases constructible with
  | false =>
    simp only [perform, makeOpaque, Bool.false_eq_true, ↓reduceIte, bind_assoc, pure_bind]
    refine (reachFrame_alloc _ ?_ outside).bind fun a ha =>
      (reachFrame_toW r R cells A (.obj a) (safeVal_obj.2 ha)).bind fun w _ =>
        reachFrame_pure r R cells A (Told.value w) trivial
    intro node hn
    simp [Obj.nodes, DisplayName.property, Property.nodes, Val.nodes] at hn
    refine hn.elim (fun h => h ▸ functionRoot) fun h => ?_
    obtain ⟨slot, hslot, eq⟩ := List.mem_filterMap.mp h
    cases slot with
    | none => simp at eq
    | some a =>
      simp at eq
      subst node
      exact supplied a hslot
  | true =>
    simp only [perform, makeOpaque, ↓reduceIte, addPrototype, bind_assoc, pure_bind]
    refine (reachFrame_alloc _ ?_ outside).bind fun a ha => ?_
    · intro node hn
      simp [Obj.nodes, DisplayName.property, Property.nodes, Val.nodes] at hn
      refine hn.elim (fun h => h ▸ functionRoot) fun h => ?_
      obtain ⟨slot, hslot, eq⟩ := List.mem_filterMap.mp h
      cases slot with
      | none => simp at eq
      | some a =>
        simp at eq
        subst node
        exact supplied a hslot
    refine (reachFrame_alloc _ ?_ outside).bind fun p hp => ?_
    · intro node hn
      simp [Obj.nodes, Property.nodes, Val.nodes] at hn
      rcases hn with rfl | rfl
      · exact objectRoot
      · exact ha
    refine (reachFrame_initializeObj away a ha _ ?_).bind fun _ _ =>
      (reachFrame_toW r R cells A (.obj a) (safeVal_obj.2 ha)).bind fun w _ =>
        reachFrame_pure r R cells A (Told.value w) trivial
    intro o node hn
    by_cases hnp : node = .obj p
    · exact Or.inr (hnp ▸ hp)
    · left
      simp_all [Obj.nodes, Property.nodes, Val.nodes]

end CoreJS

end

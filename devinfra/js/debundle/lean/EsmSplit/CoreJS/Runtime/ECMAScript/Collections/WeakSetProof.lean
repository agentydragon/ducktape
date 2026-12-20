module

public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace CoreJS

variable {W : World}

/-- Only the intrinsic new target may take the guarded allocation path. -/
theorem weakSet_other_target (other : M W Val) (target : Val) (arg : Val) (rest : List Val)
    (different : target ≠ .host "%WeakSet%") :
    constructHost other "%WeakSet%" target (arg :: rest) = other := by
  cases target <;> try rfl
  case host name =>
    have h : (name == "%WeakSet%") = false := by simpa using different
    change (if name == "%WeakSet%" then constructWeakSet arg else other) = other
    rw [h]
    rfl

/-- Once the intrinsic adder and iterator guards return their address
snapshot, the constructor allocates a fresh object. Membership through
the native method observes precisely that snapshot, without changing state. -/
theorem weakSet_construct_has (other : M W Val) (arg : Val) (rest : List Val)
    {s t u : State W} {keys : List Addr} {a : Addr}
    (snapshot : weakSetKeys arg s = .ok keys t)
    (made : constructHost other "%WeakSet%" (.host "%WeakSet%") (arg :: rest) s = .ok (.obj a) u) :
    t.objAt a = none ∧ Extends t u ∧
      ∀ key : Addr, CollectionCall.run .weakSetHas (.obj a) [.obj key] u =
        .ok (.bool (keys.contains key)) u := by
  change constructWeakSet arg s = .ok (.obj a) u at made
  unfold constructWeakSet at made
  rw [M.bind_apply, snapshot] at made
  change (alloc { collectionObject .weakSet with kind := .weakSet keys } >>=
    fun b => pure (Val.obj b)) t = .ok (.obj a) u at made
  obtain ⟨b, v, allocated, result⟩ := bind_ok made
  change Res.ok (Val.obj b) v = Res.ok (.obj a) u at result
  cases result
  refine ⟨(alloc_ok allocated).1, (alloc_ok allocated).2, ?_⟩
  intro key
  change weakSetHas (.obj _) (.obj key) _ = _
  simp only [weakSetHas, M.bind_apply, getNonProxyObj, alloc_objAt allocated]
  rfl

/-- A match cannot hide a difference in extensibility or in the private
membership snapshot, even when every visible property agrees. -/
theorem weakSet_match_rejects {a b : Obj}
    (different : a.extensible ≠ b.extensible ∨ a.weakSetData ≠ b.weakSetData) :
    StateMatch.objMatch a b = none := by
  cases StateMatch.objMatch a b with
  | none => rfl
  | some eq =>
    cases eq.down
    simp at different

/-- Changing integrity affects extensibility and descriptors, not the brand or keys. -/
theorem weakSet_integrity (o : Obj) :
    o.preventExtensions.weakSetData = o.weakSetData ∧
    o.seal.weakSetData = o.weakSetData ∧ o.freeze.weakSetData = o.weakSetData := by
  exact ⟨rfl, rfl, rfl⟩

end CoreJS

end

module

public import EsmSplit.CoreJS.CallbackHandle
public import EsmSplit.CoreJS.ClassOrigin
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Definition
public import EsmSplit.CoreJS.ThrowEquivalent

public section

namespace CoreJS.Error

open LinkedBehavior

variable {W : World}

/-- Allocation returns a canonical handle to a fresh heap object. Even an
earlier handoff of an Error with the same prototype and message keeps its
own slot and object. No premise on the contents of the old table is needed. -/
theorem perform_newError (call : Call W) (construct : Val → List Val → M W Val)
    (code : Nat) (cells : List (Option Addr)) (s : State W) {objs kind proto}
    (row : s.heap[s.region]? = some objs) (found : prototype? W.errorRealm kind = some proto)
    (message : Option JSString) :
    ∃ a k t, perform call construct code cells (.newError kind message) s = .ok (.value (.handle k)) t ∧
      s.objAt a = none ∧ CallbackHandle.Holds t k a (object proto message) ∧
      fromW (.handle k) t = .ok (.obj a) t ∧
      ∀ j b o, CallbackHandle.Holds s j b o → CallbackHandle.Holds t j b o ∧ b ≠ a ∧ j ≠ k := by
  have allocates : ∃ a u, alloc (object proto message) s = .ok a u := by simp [alloc, row]
  obtain ⟨a, u, step⟩ := allocates
  obtain ⟨fresh, ext⟩ := alloc_ok step
  obtain ⟨k, t, hand, held⟩ := CallbackHandle.handoff (alloc_objAt step)
  refine ⟨a, k, t, ?_, fresh, held, held.resolve, ?_⟩
  · simp only [perform, allocate, found, M.bind_apply, step]
    change (toW (.obj a) >>= fun value => pure (Told.value value)) u = _
    rw [M.bind_apply, hand]
    rfl
  · intro j b o old
    have prior : CallbackHandle.Holds u j b o :=
      ⟨by rw [ext.world]; exact old.1, ext.objs b o old.2⟩
    have different : b ≠ a := by
      rintro rfl
      rw [old.2] at fresh
      contradiction
    have kept := prior.after_handoff hand
    exact ⟨kept, different, kept.distinct held different⟩

/-- An engine throw allocates in the running region and keeps every earlier
object intact. Rethrowing this caught value does not allocate a second error. -/
theorem raiseNative_fresh (kind : NativeErrorKind) (s : State W) {objs proto} (message : String)
    (row : s.heap[s.region]? = some objs)
    (found : prototype? W.errorRealm (some kind) = some proto) :
    ∃ a t, (raiseNative kind message : M W Val) s = .throw (.obj a) t ∧
      a.region = s.region ∧ s.objAt a = none ∧
      t.objAt a = some (object proto (some (.text message))) ∧
      (∀ b o, s.objAt b = some o → t.objAt b = some o) ∧
      (throwVal (.obj a) : M W Val) t = .throw (.obj a) t := by
  have made : ∃ a t, alloc (object proto (some (.text message))) s = .ok a t := by
    simp [alloc, row]
  obtain ⟨a, t, step⟩ := made
  obtain ⟨fresh, kept⟩ := alloc_ok step
  refine ⟨a, t, ?_, alloc_region step, fresh, alloc_objAt step, kept.objs, rfl⟩
  simp only [raiseNative, found, M.bind_apply, step]
  rfl

theorem raiseType_fresh (s : State W) {objs proto} (message : String)
    (row : s.heap[s.region]? = some objs)
    (found : prototype? W.errorRealm (some .type) = some proto) :
    ∃ a t, (raiseType message : M W Val) s = .throw (.obj a) t ∧
      a.region = s.region ∧ s.objAt a = none ∧
      t.objAt a = some (object proto (some (.text message))) ∧
      (∀ b o, s.objAt b = some o → t.objAt b = some o) ∧
      (throwVal (.obj a) : M W Val) t = .throw (.obj a) t :=
  raiseNative_fresh .type s message row found

/-- Throwing the resolved identity exposes the live record in the existing
throw observation, including changes made by a catch before rethrow. -/
theorem thrown_view {s : State W} {a : Addr} {o : Obj} (atObj : s.objAt a = some o) :
    (Val.obj a).engineError = false ∧ View s (.obj a) (.obj a) = some (.inl o) := by
  have exposed : Exposed s (.obj a) (.obj a) := .thrown (by simp [Val.nodes])
  exact ⟨rfl, by simp [View, exposed, content, atObj]⟩

/-- A primitive descriptor fails before any field access, for every choice
of getter evaluator. The thrown value exposes a fresh object with the realm's
TypeError prototype. Existing objects, including that prototype, survive. -/
theorem toDesc_primitive_fresh (call : Call W) (value : Primitive) (s : State W) {objs proto}
    (row : s.heap[s.region]? = some objs)
    (found : prototype? W.errorRealm (some .type) = some proto) :
    ∃ a t, toDesc call value.val s = .throw (.obj a) t ∧
      a.region = s.region ∧ s.objAt a = none ∧
      View t (.obj a) (.obj a) = some (.inl (descriptorFailure proto)) ∧
      ∀ b o, s.objAt b = some o → t.objAt b = some o := by
  have made : ∃ a t, alloc (descriptorFailure proto) s = .ok a t := by simp [alloc, row]
  obtain ⟨a, t, step⟩ := made
  obtain ⟨fresh, kept⟩ := alloc_ok step
  refine ⟨a, t, ?_, alloc_region step, fresh, (thrown_view (alloc_objAt step)).2, kept.objs⟩
  have input : descriptorInput value.val s = .throw (.obj a) t := by
    cases value <;> simp only [Primitive.val, descriptorInput, rejectDescriptor, found, M.bind_apply, step] <;> rfl
  rw [toDesc, M.bind_apply, input]

end CoreJS.Error

end

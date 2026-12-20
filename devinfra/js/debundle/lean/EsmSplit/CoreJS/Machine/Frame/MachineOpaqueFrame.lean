module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.OpaqueClosureFrame

public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- Opaque execution has no private continuation. Its only normal result
is the end of the statement, with any thrown value still in the envelope. -/
theorem enterOpaque_reachFrame (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (h : Hooks W)
    (conversation : ConversationFramed G r R A h.converse)
    (env : Env) (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) (action : OpaqueRun) (safe : Env.Safe A env) :
    ReachFrame G r R cells A (fun next => next = (.ret (.flow .normal), []))
      (enter h (.stmt env (.opaque code decls funs free action))) := by
  let done : Next := (.ret (.flow .normal), [])
  have frame := opaque_reachFrame (cells := cells) away objects objectRoot functionRoot conversation
    env code decls funs free action safe (P := fun next => next = done) done rfl
  cases action <;> exact frame

/-- The step converts a throw into a raise control. Both controls resume
over precisely the original stack, including any pending handlers. -/
theorem stepOpaque_reachFrame (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (h : Hooks W)
    (conversation : ConversationFramed G r R A h.converse)
    (env : Env) (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) (action : OpaqueRun) (safe : Env.Safe A env) (stack : List Frame) :
    ReachFrame G r R cells A (fun c => c = (.ret (.flow .normal), stack) ∨
      ∃ v, SafeVal A v ∧ c = (.raise v, stack))
      (step h (.stmt env (.opaque code decls funs free action), stack)) := by
  let start := enter h (.stmt env (.opaque code decls funs free action))
  have next : ReachFrame G r R cells A (fun c => c = (.ret (.flow .normal), []) ∨
      ∃ v, SafeVal A v ∧ c = (.raise v, [])) (guarded start) := by
    unfold guarded start
    apply (enterOpaque_reachFrame away objects objectRoot functionRoot h conversation
      env code decls funs free action safe).request
    intro result ok
    cases result with
    | ok c => exact reachFrame_pure r R cells A c (.inl ok)
    | error v => exact reachFrame_pure r R cells A _ (.inr ⟨v, ok, rfl⟩)
  simp only [step, map_eq_pure_bind]
  apply next.bind
  rintro _ (rfl | ⟨v, safeValue, rfl⟩)
  · exact reachFrame_pure r R cells A _ (.inl rfl)
  · exact reachFrame_pure r R cells A _ (.inr ⟨v, safeValue, rfl⟩)

end CoreJS.Machine

end

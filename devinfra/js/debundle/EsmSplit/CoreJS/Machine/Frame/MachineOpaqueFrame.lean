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

end CoreJS.Machine

end

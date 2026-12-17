module

public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace CoreJS.CallbackChoices

open HoistedFunctionLink RetainedCallback

/-- Keep the first answer while calling the same slot again without arguments. -/
inductive Phase where
  | idle
  | writing (slot : Nat)
  | reading (slot : Nat) (raised : Bool) (answer : Primitive)
  | observed (slot : Nat) (value : Bool)

structure History where
  saved : List Nat
  phase : Phase

def request (slot : Nat) (args : List WVal) : Request :=
  .call (.handle slot) (.prim .undef) args

/-- The second call observes writes even if the first call threw. The host
then catches or propagates the original exception, retaining its payload. -/
def host (propagate : Bool) : World where
  σ := History
  init := ⟨[], .idle⟩
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "save" _ [.handle k] false, ⟨saved, .idle⟩ =>
      (.done (.prim .undef), ⟨saved ++ [k], .idle⟩)
    | .host "register" _ [.handle k] false, st =>
      (request k [.prim (.bool true)], ⟨st.saved, .writing k⟩)
    | .value (.prim p), ⟨saved, .writing k⟩ =>
      (request k [], ⟨saved, .reading k false p⟩)
    | .threw (.prim p), ⟨saved, .writing k⟩ =>
      (request k [], ⟨saved, .reading k true p⟩)
    | .value (.prim (.bool b)), ⟨saved, .reading k raised p⟩ =>
      (if raised && propagate then .throw (.prim p) else .done (.prim p), ⟨saved, .observed k b⟩)
    | _, st => (.unknown "unexpected registration step", st)

variable {propagate : Bool}

/-- The second call sees all the first call's writes, including writes
before a throw. Both calls must preserve the private registration phase. -/
theorem deliverTwice {s mid t : State (host propagate)} {k n : Nat} {raised b : Bool} {p : Primitive}
    (first : perform (Machine.call (n + 2)) (fun f => Machine.construct (n + 2) f f) hostCode []
        (request k [.prim (.bool true)])
        (withHostState s ⟨s.world.state.saved, .writing k⟩) =
      if raised then .throw p.val mid else .ok (.value (.prim p)) mid)
    (active : mid.world.state = ⟨s.world.state.saved, .writing k⟩)
    (second : invokeMachine (n + 1) k (withHostState mid ⟨s.world.state.saved, .reading k raised p⟩) =
      .ok (.value (.prim (.bool b))) t)
    (pending : t.world.state = ⟨s.world.state.saved, .reading k raised p⟩) :
    MachineReply k (n + 3) (.host "register" (.prim .undef) [.handle k] false) s
      (if raised && propagate then .error p.val else .ok p.val)
      (withHostState t ⟨s.world.state.saved, .observed k b⟩) := by
  let answer : Except Val Told := if raised then .error p.val else .ok (.value (.prim p))
  let event := if raised then Told.threw (.prim p) else Told.value (.prim p)
  have report : toldOf answer mid = .ok event mid := by cases raised <;> cases p <;> rfl
  refine .call (entered := withHostState s ⟨s.world.state.saved, .writing k⟩)
    (receiver := .prim .undef) (args := [.prim (.bool true)]) rfl ?_ report ?_
  · unfold request at first
    cases raised <;> simp only [attempt, first, answer, Bool.false_eq_true, ↓reduceIte]
  refine .call (entered := withHostState mid ⟨s.world.state.saved, .reading k raised p⟩)
    (receiver := .prim .undef) (args := []) (result := .ok (.value (.prim (.bool b))))
    (next := t) ?_ ?_ rfl ?_
  · rw [talk_apply, active]
    cases raised <;> rfl
  · unfold invokeMachine at second
    simp only [attempt, second]
  split
  · next abrupt =>
      refine .threw (raw := .prim p) ?_ rfl
      rw [talk_apply, pending]
      simp only [host, abrupt, ↓reduceIte, withHostState]
  · next normal =>
      refine .done (raw := .prim p) ?_ rfl
      rw [talk_apply, pending]
      simp only [host, normal]
      rfl

end CoreJS.CallbackChoices

end

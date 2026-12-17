module

public import EsmSplit.CoreJS.RetainedCallback

@[expose] public section

/-! One host can call a registered reader repeatedly before registration
returns, then use the same handle after its owner writes the live cell.
We check this family of conversations at the CoreJS host boundary.
Whether a browser requests these calls is a deployment assumption. -/

namespace CoreJS.CallbackReentry

open RetainedCallback

def ask (slot : Nat) : Request := .call (.handle slot) (.prim .undef) []

/-- Reentry consumes one conversation step. The next host decision sees
the actual callback reply and its entire successor state. -/
theorem converse_call {W : World} {s mid t : State W} {msg reply : Told} {slot fuel : Nat}
    (request : talk msg s = .ok (ask slot) mid)
    (called : invokeMachine fuel slot mid = .ok reply t) :
    Machine.converse (fuel + 1) hostCode [] msg s = Machine.converse fuel hostCode [] reply t := by
  rw [Machine.converse]
  simp only [conversationStep, M.bind_apply, request, ask]
  change ((attempt (invokeMachine fuel slot) >>= fun ans =>
    toldOf ans >>= Machine.converse fuel hostCode []) mid) = _
  simp only [M.bind_apply, attempt, called]
  rfl

/-- The host keeps its saved slot, number of outstanding repeat calls,
and replies in delivery order. It reenters JS before returning from
registration. A later delivery uses only the slot saved at registration. -/
structure Delivery where
  slot : Nat
  remaining : Nat
  replies : List Bool

def host (extra : Nat) : World where
  σ := Option Delivery
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, _ => (ask k, some ⟨k, extra, []⟩)
    | .host "later" _ [] false, some ⟨k, 0, vs⟩ => (ask k, some ⟨k, 0, vs⟩)
    | .value (.prim (.bool v)), some ⟨k, n + 1, vs⟩ => (ask k, some ⟨k, n, vs ++ [v]⟩)
    | .value (.prim (.bool v)), some ⟨k, 0, vs⟩ => (.done (.prim (.bool v)), some ⟨k, 0, vs ++ [v]⟩)
    | _, st => (.unknown "unexpected callback protocol", st)

variable {extra : Nat}

def Reads (s : State (host extra)) (k : Nat) (v : Bool) : Prop :=
  ∀ state n, invokeMachine (n + 7) k (withHostState s state) =
    .ok (.value (.prim (.bool v))) (withHostState s state)

/-- Each repeat consumes another unit of fuel. No completed conversation
or list of host answers is assumed. -/
theorem deliver {s : State (host extra)} {k : Nat} {v : Bool} (reads : Reads s k v)
    (n count : Nat) (msg : Told) (state : Option Delivery) (vs : List Bool)
    (next : talk msg (withHostState s state) =
      .ok (ask k) (withHostState s (some ⟨k, count, vs⟩))) :
    Machine.converse (n + count + 8) hostCode [] msg (withHostState s state) =
      .ok (.bool v) (withHostState s (some ⟨k, 0, vs ++ List.replicate (count + 1) v⟩)) := by
  induction count generalizing msg state vs with
  | zero => exact (converse_call next (reads _ n)).trans rfl
  | succ count ih =>
    refine (converse_call next (reads _ (n + count + 1))).trans ?_
    have rest := ih (.value (.prim (.bool v))) (some ⟨k, count + 1, vs⟩) (vs ++ [v]) rfl
    simpa only [List.append_assoc, List.singleton_append, List.replicate_succ] using rest

def run (unit : LinkedUnit) (extra n : Nat) (early : Bool) : Res (host extra) Val :=
  (do
    let arg ← register unit
    let write : M (host extra) Unit := writeVar owner "value" (.bool true)
    if early then write
    let _ ← Machine.converse (n + extra + 8) hostCode [] (.host "register" (.prim .undef) [arg] false)
    unless early do write
    Machine.converse (n + 8) hostCode [] (.host "later" (.prim .undef) [] false))
    (initialState (host extra) 2 [])

/-- The final reply agrees in both orders. Every reentrant read during
registration exposes whether the write has already run. -/
theorem repeated_reads {unit : LinkedUnit} (same : SameUnit original unit)
    (extra n : Nat) (early : Bool) :
    ∃ t, run unit extra n early = .ok (.bool true) t ∧ t.world.handed[0]? = some ⟨2, 0⟩ ∧
      t.world.state = some ⟨0, 0, List.replicate (extra + 1) early ++ [true]⟩ := by
  obtain ⟨_, s, sent, held, seen⟩ := ordered_hoist_host (host extra) same
  let t := s.assign ⟨1, 0⟩ (.bool true)
  have before : Reads s 0 false := fun st i => (seen st i).1
  have after : Reads t 0 true := fun st i => (seen st i).2.2
  have submit {u : State (host extra)} {b : Bool} (reads : Reads u 0 b) :
      Machine.converse (n + extra + 8) hostCode [] (.host "register" (.prim .undef) [.handle 0] false) u =
        .ok (.bool b) (withHostState u (some ⟨0, 0, List.replicate (extra + 1) b⟩)) :=
    deliver reads n extra _ u.world.state [] rfl
  have later (vs : List Bool) := deliver after n 0 (.host "later" (.prim .undef) [] false)
    (some ⟨0, 0, vs⟩) vs rfl
  refine ⟨withHostState t (some ⟨0, 0, List.replicate (extra + 1) early ++ [true]⟩), ?_, held, rfl⟩
  cases early
  · simp only [run, M.bind_apply, sent, Bool.false_eq_true, ↓reduceIte, submit before]
    erw [(seen (some ⟨0, 0, List.replicate (extra + 1) false⟩) n).2.1]
    exact later (List.replicate (extra + 1) false)
  · have write : writeVar owner "value" (.bool true) s = .ok () t := (seen s.world.state n).2.1
    simp only [run, M.bind_apply, sent, ↓reduceIte, write, submit after]
    exact later (List.replicate (extra + 1) true)

/-- A host need only remember its first reentrant result to distinguish
the two orders, even though a later call alone would miss the change. -/
def firstReply : Res (host extra) Val → Option Bool
  | .ok _ t => t.world.state.bind fun d => d.replies.head?
  | _ => none

theorem early_write_detected (extra n : Nat) :
    firstReply (run original extra n false) ≠ firstReply (run original extra n true) := by
  have same : SameUnit original original := ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨s, source, _, before⟩ := repeated_reads same extra n false
  obtain ⟨t, mutant, _, after⟩ := repeated_reads same extra n true
  simp [source, mutant, firstReply, before, after, List.replicate_succ]

end CoreJS.CallbackReentry

end

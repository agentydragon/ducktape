module

public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World} {k n m : Nat} {msg pending : Told} {s t : State w} {events : List (Told × Request)}

variable {issue : Nat → Request → M w Told}

/-- Pause just before the next host decision. Every event in the prefix
has already called the handed slot and reported its value or exception.
The remaining fuel, outgoing message and entire successor state are explicit. -/
inductive CallbackPrefixFor (issue : Nat → Request → M w Told) (k : Nat) :
    Nat → Told → State w → List (Told × Request) → Nat → Told → State w → Prop where
  | here {n : Nat} {msg : Told} {s : State w} : CallbackPrefixFor issue k n msg s [] n msg s
  | call {n msg s receiver args entered result next event sent rest m pending t}
      (ask : talk msg s = .ok (.call (.handle k) receiver args) entered)
      (called : attempt (issue n
        (.call (.handle k) receiver args)) entered = .ok result next)
      (reported : toldOf result next = .ok event sent)
      (more : CallbackPrefixFor issue k n event sent rest m pending t) :
      CallbackPrefixFor issue k (n + 1) msg s ((msg, .call (.handle k) receiver args) :: rest) m pending t

abbrev CallbackPrefix := CallbackPrefixFor (w := w) machineRequest

theorem CallbackPrefixFor.remaining (steps : CallbackPrefixFor issue k n msg s events m pending t)
    (resume : Nat → Told → M w Val)
    (step : ∀ n msg, resume (n + 1) msg =
      conversationStep (fun run => run) attempt (issue n) (resume n) msg) :
    resume n msg s = resume m pending t := by
  induction steps with
  | here => rfl
  | call ask called reported _ ih =>
    rw [step]
    simp only [conversationStep, M.bind_apply, ask, called, reported, ih]

namespace CallbackPrefix

theorem residual (steps : CallbackPrefix k n msg s events m pending t) :
    Machine.converse n hostCode [] msg s = Machine.converse m hostCode [] pending t := by
  exact steps.remaining (fun i => Machine.converse i hostCode []) (fun _ _ => rfl)

theorem finish {tail : List (Told × Request)}
    (steps : CallbackPrefixFor issue k n msg s events m pending t)
    (ending : VisibleFor issue k m pending t tail) :
    VisibleFor issue k n msg s (events ++ tail) := by
  induction steps with
  | here => exact ending
  | call ask called reported _ ih => exact .call ask called reported (ih ending)

/-- A cut at the same number of deliveries has one history and one
residual conversation, even if there is no terminal host reply. -/
theorem unique {other : List (Told × Request)} {fuel : Nat} {event : Told} {u : State w}
    (left : CallbackPrefixFor issue k n msg s events m pending t)
    (right : CallbackPrefixFor issue k n msg s other fuel event u)
    (count : events.length = other.length) :
    events = other ∧ m = fuel ∧ pending = event ∧ t = u := by
  induction left generalizing other fuel event u with
  | here => cases right <;> simp_all
  | call ask called reported _ ih =>
    cases right with
    | here => simp at count
    | call other ran sent more =>
      rw [ask] at other
      cases other
      rw [called] at ran
      cases ran
      rw [reported] at sent
      cases sent
      obtain ⟨same, rest⟩ := ih more (Nat.succ.inj count)
      exact ⟨congrArg (List.cons _) same, rest⟩

open RetainedCallback

/-- This host keeps calling its sole handed slot. It has no terminal decision. -/
def again : World where
  σ := Unit
  init := ()
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun _ st => (.call (.handle 0) (.prim .undef) [], st)

theorem noReply {s t : State again} {reply : Except Val Val} :
    ¬ MachineReply 0 n msg s reply t := by
  intro steps
  induction steps with
  | done answer _ | threw answer _ => cases answer
  | call _ _ _ _ ih => exact ih

/-- Every finite length is witnessed by successful deliveries of a
hoisted closure. No proof of equal exhaustion is used. -/
theorem ongoing :
    ∃ s : State again, register original (initialState again 2 []) = .ok (.handle 0) s ∧
      ∀ count, let initial := Told.host "register" (.prim .undef) [.handle 0] false
        let ask := Request.call (.handle 0) (.prim .undef) []
        let value := Told.value (.prim (.bool false))
        CallbackPrefix 0 (count + 8) initial s
          ((initial, ask) :: List.replicate count (value, ask)) 7 value s := by
  obtain ⟨_, s, sent, _, seen⟩ := ordered_hoist_host again (moved := original)
    ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  refine ⟨s, sent, ?_⟩
  let ask := Request.call (.handle 0) (.prim .undef) []
  let value := Told.value (.prim (.bool false))
  have call (i : Nat) : attempt (machineRequest (i + 7) ask) s =
      .ok (.ok value) s := by
    have run : invokeMachine (i + 7) 0 s = .ok value s := (seen s.world.state i).1
    unfold invokeMachine at run
    simp only [machineRequest, attempt, ask, run]
  have repeats (i : Nat) : CallbackPrefix 0 (i + 7) value s (List.replicate i (value, ask)) 7 value s := by
    induction i with
    | zero => exact .here
    | succ i ih =>
      rw [List.replicate_succ]
      exact .call rfl (call i) rfl ih
  exact fun count => .call rfl (call count) rfl (repeats count)

end CallbackPrefix

end CoreJS.HoistedFunctionLink

end

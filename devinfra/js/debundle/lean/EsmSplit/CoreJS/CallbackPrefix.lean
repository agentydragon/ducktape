module

public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World} {k n m : Nat} {msg pending : Told} {s t : State w} {events : List (Told × Request)}

/-- Pause just before the next host decision. Every event in the prefix
has already called the handed slot and reported its value or exception.
The remaining fuel, outgoing message and entire successor state are explicit. -/
inductive CallbackPrefix (k : Nat) :
    Nat → Told → State w → List (Told × Request) → Nat → Told → State w → Prop where
  | here {n : Nat} {msg : Told} {s : State w} : CallbackPrefix k n msg s [] n msg s
  | call {n msg s receiver args entered result next event sent rest m pending t}
      (ask : talk msg s = .ok (.call (.handle k) receiver args) entered)
      (called : attempt (perform (callFn n) (construct n) hostCode []
        (.call (.handle k) receiver args)) entered = .ok result next)
      (reported : toldOf result next = .ok event sent)
      (more : CallbackPrefix k n event sent rest m pending t) :
      CallbackPrefix k (n + 1) msg s ((msg, .call (.handle k) receiver args) :: rest) m pending t

namespace CallbackPrefix

theorem residual (steps : CallbackPrefix k n msg s events m pending t) :
    converse n hostCode [] msg s = converse m hostCode [] pending t := by
  induction steps with
  | here => rfl
  | call ask called reported _ ih =>
    rw [converse]
    unfold construct at called
    simp only [conversationStep, M.bind_apply, ask, called, reported, ih]

theorem finish {tail : List (Told × Request)}
    (steps : CallbackPrefix k n msg s events m pending t) (ending : Visible k m pending t tail) :
    Visible k n msg s (events ++ tail) := by
  induction steps with
  | here => exact ending
  | call ask called reported _ ih => exact .call ask called reported (ih ending)

/-- A cut at the same number of deliveries has one history and one
residual conversation, even if there is no terminal host reply. -/
theorem unique {other : List (Told × Request)} {fuel : Nat} {event : Told} {u : State w}
    (left : CallbackPrefix k n msg s events m pending t) (right : CallbackPrefix k n msg s other fuel event u)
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
    ¬ RetainedReply 0 n msg s reply t := by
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
        CallbackPrefix 0 (count + 5) initial s
          ((initial, ask) :: List.replicate count (value, ask)) 4 value s := by
  have same : SameUnit original original := ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨_, s, sent, _, seen⟩ := ordered_hoist_host again same
  refine ⟨s, sent, ?_⟩
  let ask := Request.call (.handle 0) (.prim .undef) []
  let value := Told.value (.prim (.bool false))
  have call (i : Nat) : attempt (perform (callFn (i + 4)) (construct (i + 4)) hostCode [] ask) s =
      .ok (.ok value) s := by
    have run : invoke (i + 4) 0 s = .ok value s := (seen s.world.state i).1
    unfold invoke at run
    simp only [attempt, ask, run]
  have repeats (i : Nat) : CallbackPrefix 0 (i + 4) value s (List.replicate i (value, ask)) 4 value s := by
    induction i with
    | zero => exact .here
    | succ i ih =>
      rw [List.replicate_succ]
      exact .call rfl (call i) rfl ih
  exact fun count => .call rfl (call count) rfl (repeats count)

end CallbackPrefix

/-- A finite prefix takes both ordered schedules to the same outgoing
message, state and continuation. The residual conversation is still open. -/
theorem OrderedLinks.callbackPrefix {source candidate : Program} {display : Display} {id : Nat}
    {c : OpenCall w} {name : String} {a : Addr} {handed : State w}
    (links : OrderedLinks source candidate) (hit : Reaches source display callFn (n + 1) id c s)
    (callee : c.callee = .host name) (args : c.args = [.obj a]) (route : hostFallback s name a)
    (sent : toW (.obj a) s = .ok (.handle k) handed)
    (steps : CallbackPrefix k n (.host name (.prim .undef) [.handle k] false) handed events m pending t) :
    Reaches candidate display callFn (n + 1) id c s ∧
      let remaining := (converse m hostCode [] pending >>= c.resume) t
      runProgram w display (n + 3) source = remaining ∧ runProgram w display (n + 3) candidate = remaining := by
  obtain ⟨_, _, actual, _, before, after⟩ := links.hostDispatch hit callee args route
  rw [sent] at actual
  cases actual
  refine ⟨links.openCall hit, ?_⟩
  simp only [before, after, M.bind_apply, steps.residual, and_self]

end CoreJS.HoistedFunctionLink

end

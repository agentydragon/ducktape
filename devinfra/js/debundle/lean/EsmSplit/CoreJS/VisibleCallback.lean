module

public import EsmSplit.CoreJS.Callback.CallbackHandle
public import EsmSplit.CoreJS.ThrowingRegistration

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World} {k n : Nat} {msg : Told} {s t : State w} {reply : Except Val Val}

/-- Evidence for one host reply, with any finite number of calls back into
the handed object. Each step uses the actual host decision and request interpreter.
A callback exception is reported to the host, which can catch or rethrow it.
A failed conversion, refusal or exhausted bound supplies no evidence. -/
inductive ReplyFor (issue : Nat → Request → M w Told) (slot : Nat) : Nat → Told → State w → Except Val Val → State w → Prop where
  | done {n msg s raw mid v t}
      (answer : talk msg s = .ok (.done raw) mid) (decoded : fromW raw mid = .ok v t) :
      ReplyFor issue slot (n + 1) msg s (.ok v) t
  | threw {n msg s raw mid e t}
      (answer : talk msg s = .ok (.throw raw) mid) (decoded : fromW raw mid = .ok e t) :
      ReplyFor issue slot (n + 1) msg s (.error e) t
  | call {n msg s receiver args entered result next event sent reply t}
      (ask : talk msg s = .ok (.call (.handle slot) receiver args) entered)
      (called : attempt (issue n
        (.call (.handle slot) receiver args)) entered = .ok result next)
      (reported : toldOf result next = .ok event sent)
      (rest : ReplyFor issue slot n event sent reply t) :
      ReplyFor issue slot (n + 1) msg s reply t

abbrev machineRequest (n : Nat) : Request → M w Told :=
  perform (Machine.call n) (fun f => Machine.construct n f f) hostCode []

abbrev MachineReply := ReplyFor (w := w) machineRequest

variable {issue : Nat → Request → M w Told}

theorem ReplyFor.finish {slot n : Nat} {msg : Told} {s t : State w} {reply : Except Val Val}
    (resume : Nat → Told → M w Val)
    (step : ∀ n msg, resume (n + 1) msg =
      conversationStep (fun run => run) attempt (issue n) (resume n) msg)
    (steps : ReplyFor issue slot n msg s reply t) :
    resume n msg s = match (generalizing := false) reply with
      | .ok v => .ok v t
      | .error e => .throw e t := by
  induction steps with
  | done answer decoded =>
    rw [step]
    simp only [conversationStep, M.bind_apply, answer, decoded]
  | threw answer decoded =>
    rw [step]
    simp only [conversationStep, M.bind_apply, answer, decoded, throwVal]
  | call ask called reported _ ih =>
    rw [step]
    simp only [conversationStep, M.bind_apply, ask, called, reported, ih]

theorem MachineReply.converse {slot n : Nat} {msg : Told} {s t : State w} {reply : Except Val Val}
    (steps : MachineReply slot n msg s reply t) :
    Machine.converse n hostCode [] msg s = match (generalizing := false) reply with
      | .ok v => .ok v t
      | .error e => .throw e t := by
  exact ReplyFor.finish (fun i => Machine.converse i hostCode []) (fun _ _ => rfl) steps

open RetainedCallback ThrowingRegistration

namespace MachineReply

/-- Call the reader immediately and acknowledge either value with undefined.
The host keeps the supplied slot. -/
def acknowledge : World :=
  { host with talk := fun
    | .host "register" _ [.handle k] false, _ => (.call (.handle k) (.prim .undef) [], some k)
    | .value (.prim (.bool _)), st => (.done (.prim .undef), st)
    | msg, st => host.talk msg st }

/-- Register the same hoisted closure before or after the owner writes.
Both registrations return undefined. Invoking the saved slot in their
respective successor states distinguishes them. -/
theorem sameReturn (n : Nat) :
    ∃ s : State acknowledge, let t := s.assign ⟨1, 0⟩ (.bool true)
      let reply := fun u => MachineReply 0 (n + 8) (.host "register" (.prim .undef) [.handle 0] false)
        u (.ok .undef) (withHostState u (some 0))
      register original (initialState acknowledge 2 []) = .ok (.handle 0) s ∧
      writeVar owner "value" (.bool true) s = .ok () t ∧ reply s ∧ reply t ∧
      invokeMachine (n + 7) 0 (withHostState s (some 0)) =
        .ok (.value (.prim (.bool false))) (withHostState s (some 0)) ∧
      invokeMachine (n + 7) 0 (withHostState t (some 0)) =
        .ok (.value (.prim (.bool true))) (withHostState t (some 0)) := by
  obtain ⟨_, s, sent, _, seen⟩ := ordered_hoist_host acknowledge (moved := original)
    ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  have deliver {u : State acknowledge} {b : Bool}
      (call : invokeMachine (n + 7) 0 (withHostState u (some 0)) =
        .ok (.value (.prim (.bool b))) (withHostState u (some 0))) :
      MachineReply 0 (n + 8) (.host "register" (.prim .undef) [.handle 0] false)
        u (.ok .undef) (withHostState u (some 0)) := by
    refine .call (entered := withHostState u (some 0)) (next := withHostState u (some 0))
      (result := .ok (.value (.prim (.bool b)))) (receiver := .prim .undef) (args := [])
      rfl ?_ rfl (.done rfl rfl)
    unfold invokeMachine at call
    simp only [machineRequest, attempt, call]
  have reads := seen (some 0) n
  exact ⟨s, sent, (seen s.world.state n).2.1, deliver reads.1, deliver reads.2.2, reads.1, reads.2.2⟩

end MachineReply

/-- The outer registration dialogue, in order. Each pair records the
message delivered to the host and its actual request, including the
receiver, argument values and handle identities. A callback's own nested
conversations are inside `perform` and are not flattened here. -/
inductive VisibleFor (issue : Nat → Request → M w Told) (k : Nat) : Nat → Told → State w → List (Told × Request) → Prop where
  | done {n msg s raw mid v t}
      (answer : talk msg s = .ok (.done raw) mid) (decoded : fromW raw mid = .ok v t) :
      VisibleFor issue k (n + 1) msg s [(msg, .done raw)]
  | threw {n msg s raw mid e t}
      (answer : talk msg s = .ok (.throw raw) mid) (decoded : fromW raw mid = .ok e t) :
      VisibleFor issue k (n + 1) msg s [(msg, .throw raw)]
  | call {n msg s receiver args entered result next event sent rest}
      (ask : talk msg s = .ok (.call (.handle k) receiver args) entered)
      (called : attempt (issue n
        (.call (.handle k) receiver args)) entered = .ok result next)
      (reported : toldOf result next = .ok event sent)
      (more : VisibleFor issue k n event sent rest) :
      VisibleFor issue k (n + 1) msg s ((msg, .call (.handle k) receiver args) :: rest)

/-- A witness cannot omit a repeated delivery or reorder two requests,
even if the replies and final states coincide. -/
theorem VisibleFor.unique {xs ys : List (Told × Request)}
    (left : VisibleFor issue k n msg s xs) (right : VisibleFor issue k n msg s ys) : xs = ys := by
  induction left generalizing ys with
  | done answer _ | threw answer _ =>
    cases right with
    | done other _ | threw other _ | call other _ _ _ =>
      rw [answer] at other
      cases other <;> rfl
  | call ask called reported _ ih =>
    cases right with
    | done other _ | threw other _ => rw [ask] at other; cases other
    | call other ran sent more =>
      rw [ask] at other
      cases other
      rw [called] at ran
      cases ran
      rw [reported] at sent
      cases sent
      rw [ih more]

theorem ReplyFor.visible (steps : ReplyFor issue k n msg s reply t) :
    ∃ events, VisibleFor issue k n msg s events := by
  induction steps with
  | done answer decoded => exact ⟨_, .done answer decoded⟩
  | threw answer decoded => exact ⟨_, .threw answer decoded⟩
  | call ask called reported _ ih =>
    obtain ⟨_, more⟩ := ih
    exact ⟨_, .call ask called reported more⟩

abbrev Visible := VisibleFor (w := w) machineRequest

namespace Visible

open RetainedCallback

/-- A host may request a second delivery and then forget its choice. -/
def repeatHost : World where
  σ := Bool × Nat
  init := (false, 0)
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle slot] false, (twice, _) =>
      (.call (.handle slot) (.prim .undef) [], (twice, slot))
    | .value _, (true, slot) => (.call (.handle slot) (.prim .undef) [], (false, slot))
    | .value v, (false, slot) => (.done v, (false, slot))
    | _, st => (.unknown "unexpected delivery", st)

/-- A real hoisted reader, identical final states and identical results.
The extra call is observable only in the dialogue. -/
theorem extraDelivery (n : Nat) :
    ∃ s : State repeatHost, let start := fun twice => withHostState s (twice, 0)
      let initial := Told.host "register" (.prim .undef) [.handle 0] false
      let ask := Request.call (.handle 0) (.prim .undef) []
      let seen := Told.value (.prim (.bool false))
      let finish := Request.done (.prim (.bool false))
      let once := [(initial, ask), (seen, finish)]
      let twice := [(initial, ask), (seen, ask), (seen, finish)]
      register original (initialState repeatHost 2 []) = .ok (.handle 0) s ∧
      (∀ b, Machine.converse (n + 9) hostCode [] initial (start b) = .ok (.bool false) (start false)) ∧
      Visible 0 (n + 9) initial (start false) once ∧ Visible 0 (n + 9) initial (start true) twice ∧
      ¬ Visible 0 (n + 9) initial (start true) once := by
  obtain ⟨_, s, sent, _, seen⟩ := ordered_hoist_host repeatHost (moved := original)
    ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  let start := fun b => withHostState s (b, 0)
  let initial := Told.host "register" (.prim .undef) [.handle 0] false
  let ask := Request.call (.handle 0) (.prim .undef) []
  let value := Told.value (.prim (.bool false))
  let finish := Request.done (.prim (.bool false))
  have call (b : Bool) (m : Nat) :
      attempt (machineRequest (m + 7) ask) (start b) =
        .ok (.ok value) (start b) := by
    have run := (seen (b, 0) m).1
    unfold invokeMachine at run
    simp only [machineRequest, attempt, ask, start, run, value]
  have twice : Visible 0 (n + 9) initial (start true)
      [(initial, ask), (value, ask), (value, finish)] :=
    .call rfl (call true (n + 1)) rfl (.call rfl (call false n) rfl (.done rfl rfl))
  refine ⟨s, sent, ?_, .call rfl (call false (n + 1)) rfl (.done rfl rfl), twice, ?_⟩
  · intro b
    have steps : MachineReply 0 (n + 9) initial (start b) (.ok (.bool false)) (start false) := by
      refine .call rfl (call b (n + 1)) rfl ?_
      cases b
      · exact .done rfl rfl
      · exact .call rfl (call false n) rfl (.done rfl rfl)
    exact steps.converse
  · intro once
    have lengths := congrArg List.length (twice.unique once)
    exact absurd lengths (show (3 : Nat) ≠ 2 by decide)

end Visible

end CoreJS.HoistedFunctionLink

end

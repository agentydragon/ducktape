module

public import EsmSplit.CoreJS.HostDispatchClient

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World} {k n : Nat} {msg : Told} {s t : State w} {reply : Except Val Val}

/-- The outer registration dialogue, in order. Each pair records the
message delivered to the host and its actual request, including the
receiver, argument values and handle identities. A callback's own nested
conversations are inside `perform` and are not flattened here. -/
inductive Visible (k : Nat) : Nat → Told → State w → List (Told × Request) → Prop where
  | done {n msg s raw mid v t}
      (answer : talk msg s = .ok (.done raw) mid) (decoded : fromW raw mid = .ok v t) :
      Visible k (n + 1) msg s [(msg, .done raw)]
  | threw {n msg s raw mid e t}
      (answer : talk msg s = .ok (.throw raw) mid) (decoded : fromW raw mid = .ok e t) :
      Visible k (n + 1) msg s [(msg, .throw raw)]
  | call {n msg s receiver args entered result next event sent rest}
      (ask : talk msg s = .ok (.call (.handle k) receiver args) entered)
      (called : attempt (perform (callFn n) (construct n) hostCode []
        (.call (.handle k) receiver args)) entered = .ok result next)
      (reported : toldOf result next = .ok event sent)
      (more : Visible k n event sent rest) :
      Visible k (n + 1) msg s ((msg, .call (.handle k) receiver args) :: rest)

/-- A witness cannot omit a repeated delivery or reorder two requests,
even if the replies and final states coincide. -/
theorem Visible.unique {xs ys : List (Told × Request)}
    (left : Visible k n msg s xs) (right : Visible k n msg s ys) : xs = ys := by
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

theorem RetainedReply.visible (steps : RetainedReply k n msg s reply t) :
    ∃ events, Visible k n msg s events := by
  induction steps with
  | done answer decoded => exact ⟨_, .done answer decoded⟩
  | threw answer decoded => exact ⟨_, .threw answer decoded⟩
  | call ask called reported _ ih =>
    obtain ⟨_, more⟩ := ih
    exact ⟨_, .call ask called reported more⟩

/-- Match the actual list at the reached call for every completed retained
reply. Both schedules reach the same handoff, and the list is unique there.
No completion of the initializer's continuation is needed. -/
theorem OrderedLinks.visibleCallback {source candidate : Program} {display : Display}
    {id : Nat} {c : OpenCall w} {name : String} {a : Addr} {o : Obj}
    (links : OrderedLinks source candidate)
    (hit : Reaches source display callFn (n + 1) id c s)
    (callee : c.callee = .host name) (args : c.args = [.obj a])
    (route : hostFallback s name a) (allocated : s.objAt a = some o) :
    Reaches candidate display callFn (n + 1) id c s ∧
    ∃ slot handed, toW (.obj a) s = .ok (.handle slot) handed ∧ CallbackHandle.Holds handed slot a o ∧
      let initial := Told.host name (.prim .undef) [.handle slot] false
      ∀ answer final, RetainedReply slot n initial handed answer final →
        ∃ events, Visible slot n initial handed events ∧
          (∀ other, Visible slot n initial handed other → events = other) ∧
          let outcome := match answer with
            | .ok v => c.resume v final
            | .error e => .throw e final
          runProgram w display (n + 3) source = outcome ∧ runProgram w display (n + 3) candidate = outcome := by
  obtain ⟨slot, handed, sent, _, before, after⟩ := links.hostDispatch hit callee args route
  obtain ⟨_, _, same, held⟩ := CallbackHandle.handoff allocated
  rw [sent] at same
  cases same
  refine ⟨links.openCall hit, slot, handed, sent, held, ?_⟩
  intro initial answer final steps
  obtain ⟨events, seen⟩ := steps.visible
  refine ⟨events, seen, fun _ => seen.unique, ?_⟩
  rw [before, after, M.bind_apply, steps.converse]
  cases answer <;> exact ⟨rfl, rfl⟩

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
      (∀ b, converse (n + 6) hostCode [] initial (start b) = .ok (.bool false) (start false)) ∧
      Visible 0 (n + 6) initial (start false) once ∧ Visible 0 (n + 6) initial (start true) twice ∧
      ¬ Visible 0 (n + 6) initial (start true) once := by
  have same : SameUnit original original := ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨_, s, sent, _, seen⟩ := ordered_hoist_host repeatHost same
  let start := fun b => withHostState s (b, 0)
  let initial := Told.host "register" (.prim .undef) [.handle 0] false
  let ask := Request.call (.handle 0) (.prim .undef) []
  let value := Told.value (.prim (.bool false))
  let finish := Request.done (.prim (.bool false))
  have call (b : Bool) (m : Nat) :
      attempt (perform (callFn (m + 4)) (construct (m + 4)) hostCode [] ask) (start b) =
        .ok (.ok value) (start b) := by
    have run := (seen (b, 0) m).1
    unfold invoke at run
    simp only [attempt, ask, start, run, value]
  have twice : Visible 0 (n + 6) initial (start true)
      [(initial, ask), (value, ask), (value, finish)] :=
    .call rfl (call true (n + 1)) rfl (.call rfl (call false n) rfl (.done rfl rfl))
  refine ⟨s, sent, ?_, .call rfl (call false (n + 1)) rfl (.done rfl rfl), twice, ?_⟩
  · intro b
    have steps : RetainedReply 0 (n + 6) initial (start b) (.ok (.bool false)) (start false) := by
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

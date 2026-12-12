module

public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace CoreJS.CallbackObjectReply

open CallbackHandle HoistedFunctionLink RetainedCallback

/-- Save the callback and forward its answer. The host may catch a
thrown object as a value or propagate the same object. -/
def host (propagate : Bool) : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, _ => (.call (.handle k) (.prim .undef) [], some k)
    | .value v, st => (.done v, st)
    | .threw e, st => (if propagate then .throw e else .done e, st)
    | _, st => (.unknown "unexpected callback step", st)

variable {propagate raised : Bool} {s t : State (host propagate)} {k n : Nat}
  {a b : Addr} {o payload : Obj}

/-- Normal returns cross the boundary in `perform`. Throws cross later in
`toldOf`. Both hand over the payload in the state left by the actual call.
Assume the callback's slot still denotes its object after the call. -/
theorem forward (held : s.world.handed[k]? = some a)
    (called : callFn (n + 1) (.obj a) .undef [] (withHostState s (some k)) =
      if raised then .throw (.obj b) t else .ok (.obj b) t)
    (kept : Holds t k a o) (allocated : t.objAt b = some payload) :
    ∃ j sent, toW (.obj b) t = .ok (.handle j) sent ∧ Holds sent k a o ∧ Holds sent j b payload ∧
      (k = j ↔ a = b) ∧
      let initial := Told.host "register" (.prim .undef) [.handle k] false
      let report := if raised then Told.threw (.handle j) else .value (.handle j)
      let answer := if raised && propagate then Request.throw (.handle j) else .done (.handle j)
      Visible k (n + 2) initial s [(initial, .call (.handle k) (.prim .undef) []), (report, answer)] ∧
      RetainedReply k (n + 2) initial s (if raised && propagate then .error (.obj b) else .ok (.obj b)) sent := by
  obtain ⟨j, sent, hand, delivered⟩ := handoff allocated
  have saved := kept.after_handoff hand
  refine ⟨j, sent, hand, saved, delivered, saved.sameSlot_iff delivered, ?_⟩
  let entered := withHostState s (some k)
  have resolve : fromW (.handle k) entered = .ok (.obj a) entered := by
    simp [fromW, entered, withHostState, held]
  have dispatch : invoke (n + 1) k entered =
      if raised then .throw (.obj b) t else .ok (.value (.handle j)) sent := by
    change ((fromW (.handle k) >>= fun fn => callFn (n + 1) fn .undef [] >>= fun v =>
      toW v >>= fun out => pure (Told.value out)) entered) = _
    simp only [M.bind_apply, resolve]
    rw [called]
    cases raised <;> simp only [Bool.false_eq_true, ↓reduceIte, hand] <;> rfl
  let req := Request.call (.handle k) (.prim .undef) []
  let result : Except Val Told := if raised then .error (.obj b) else .ok (.value (.handle j))
  let after := if raised then t else sent
  have performed : attempt (perform (callFn (n + 1)) (construct (n + 1)) hostCode [] req) entered =
      .ok result after := by
    unfold invoke at dispatch
    cases raised <;> simp only [attempt, req, dispatch, result, after, Bool.false_eq_true, ↓reduceIte]
  have reported : toldOf result after =
      .ok (if raised then .threw (.handle j) else .value (.handle j)) sent := by
    cases raised
    · rfl
    · simp only [result, after, ↓reduceIte, toldOf, M.bind_apply, hand]
      rfl
  constructor <;> refine .call rfl performed reported ?_
  all_goals
    cases raised <;> cases propagate
    · exact .done rfl delivered.resolve
    · exact .done rfl delivered.resolve
    · exact .done rfl delivered.resolve
    · exact .threw rfl delivered.resolve

end CoreJS.CallbackObjectReply

end

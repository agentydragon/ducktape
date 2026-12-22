module

public import EsmSplit.CoreJS.RetainedCallback

@[expose] public section

/-! The throwing path in `operations/fixtures/callback_registration`, with
booleans for the two counter values and a string for the exception. This
checks one host protocol at the `Machine.converse` boundary. Whether a browser
retains and later calls the reader remains a deployment assumption. -/

namespace CoreJS.ThrowingRegistration

open RetainedCallback

/-- The host saves the supplied handle before throwing. A later request
uses only that saved handle and forwards the callback's actual answer. -/
def host : World where
  σ := Option Nat
  init := none
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "register" _ [.handle k] false, _ =>
      (.throw (.prim (.str "registration failed")), some k)
    | .host "recall" _ [] false, some k => (.call (.handle k) (.prim .undef) [], some k)
    | .value v, st => (.done v, st)
    | _, st => (.unknown "unexpected host request", st)

/-- Continue at the host boundary just after `toW` hands over the reader.
The mutant moves the owner's write ahead of the registration conversation. -/
def startup (unit : LinkedUnit) (early : Bool) : Res host Unit :=
  (do
    let arg ← register unit
    let submit : M host Unit :=
      discard (Machine.converse 1 hostCode [] (.host "register" (.prim .undef) [arg] false))
    let advance : M host Unit := writeVar owner "value" (.bool true)
    if early then advance >>= fun _ => submit else submit >>= fun _ => advance) (initialState host 2 [])

/-- No handle argument is supplied by the caller. Only the host's saved
slot determines which closure the request interpreter will call. -/
def callSaved (fuel : Nat) : M host Val :=
  Machine.converse fuel hostCode [] (.host "recall" (.prim .undef) [] false)

theorem recall_saved {s : State host} {k : Nat} {v : Primitive} {n : Nat}
    (saved : s.world.state = some k)
    (reply : invokeMachine (n + 7) k s = .ok (.value (.prim v)) s) :
    callSaved (n + 8) s = .ok v.val s := by
  have ask : talk (.host "recall" (.prim .undef) [] false) s =
      .ok (.call (.handle k) (.prim .undef) []) s := by
    rw [talk_apply, saved]
    change Res.ok (Request.call (.handle k) (.prim .undef) []) (withHostState s (some k)) = _
    rw [← saved]
    rfl
  unfold callSaved Machine.converse
  simp only [conversationStep, M.bind_apply, ask]
  change ((attempt (invokeMachine (n + 7) k) >>= fun ans =>
    toldOf ans >>= Machine.converse (n + 7) hostCode []) s) = _
  simp only [M.bind_apply, attempt, reply]
  cases v <;> rfl

/-- Both orders throw the same string and retain the same reader. Only
the early write reaches the cell. Each recall starts in the actual throw
state and preserves it, so the same host request can be repeated. -/
theorem retained_after_throw {unit : LinkedUnit} (same : SameUnit original unit) :
    ∃ s : State host, let t := s.assign ⟨1, 0⟩ (.bool true)
      s.world.state = some 0 ∧ s.world.handed[0]? = some ⟨2, 0⟩ ∧
      startup unit false = .throw (.str "registration failed") s ∧
      startup unit true = .throw (.str "registration failed") t ∧
      ∀ n, callSaved (n + 8) s = .ok (.bool false) s ∧ callSaved (n + 8) t = .ok (.bool true) t := by
  obtain ⟨_, s, sent, held, seen⟩ := ordered_hoist_host host same
  refine ⟨withHostState s (some 0), rfl, held, ?_, ?_, fun n => ?_⟩
  · simp only [startup, M.bind_apply, sent]
    rfl
  · have write : writeVar owner "value" (.bool true) s = .ok () (s.assign ⟨1, 0⟩ (.bool true)) :=
      (seen s.world.state 0).2.1
    simp only [startup, M.bind_apply, sent, ↓reduceIte, write]
    rfl
  · have both := seen (some 0) n
    exact ⟨recall_saved rfl both.1, recall_saved rfl both.2.2⟩

/-- Keep only the exception and the later callback result. The host need
not inspect either heap to detect a reordered write. -/
def observe (fuel : Nat) : Res host Unit → Option (Val × Val)
  | .throw reason s =>
    match callSaved fuel s with
    | .ok v _ => some (reason, v)
    | _ => none
  | _ => none

theorem early_write_detected (n : Nat) :
    observe (n + 8) (startup original false) ≠ observe (n + 8) (startup original true) := by
  have same : SameUnit original original := ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
  obtain ⟨s, _, _, source, mutant, replies⟩ := retained_after_throw same
  rw [source, mutant]
  simp [observe, (replies n).1, (replies n).2]

end CoreJS.ThrowingRegistration

end

module

public import EsmSplit.CoreJS.Machine

@[expose] public section

namespace EsmSplit.Approaches.Operations.DecisionWorld

open CoreJS

/-- Three distinct ambient functions. The decision calls the registered
handle with the supplied number and expects that same number back. -/
structure Spec where
  registerName : String
  decideName : String
  reportName : String
  argument : Float
  refusal : JSString

def Spec.valid (s : Spec) : Bool :=
  s.registerName != s.decideName && s.registerName != s.reportName && s.decideName != s.reportName

inductive Reply where
  | grant | deny | refuse
  deriving Repr, DecidableEq

def Reply.answer (r : Reply) (s : Spec) : Request :=
  match r with
  | .grant => .done (.prim (.bool true))
  | .deny => .done (.prim (.bool false))
  | .refuse => .throw (.prim (.str s.refusal))

/-- Only the callback's successful return unlocks the decision. A malformed
message poisons the phase, including an extra message after reporting. -/
inductive Phase where
  | initial
  | registered (slot : Nat)
  | calling (slot : Nat)
  | answered (slot : Nat)
  | reported (slot : Nat) (value : Float)
  | invalid
  deriving DecidableEq

def registration (s : Spec) (k : Nat) : Told :=
  .host s.registerName (.prim .undef) [.handle k] false

def decision (s : Spec) : Told :=
  .host s.decideName (.prim .undef) [.prim (.num s.argument)] false

def callback (s : Spec) (k : Nat) : Request :=
  .call (.handle k) (.prim .undef) [.prim (.num s.argument)]

def returned (s : Spec) : Told := .value (.prim (.num s.argument))

def report (s : Spec) (n : Float) : Told :=
  .host s.reportName (.prim .undef) [.prim (.num n)] false

def invalid : Request × Phase := (.unknown "unexpected decision interaction", .invalid)

def advance (s : Spec) (r : Reply) (msg : Told) (phase : Phase) : Request × Phase :=
  if s.valid then
    match phase, msg with
    | .initial, .host name (.prim .undef) [.handle k] false =>
      if name = s.registerName then (.done (.prim .undef), .registered k) else invalid
    | .registered k, .host name (.prim .undef) [.prim (.num n)] false =>
      if name = s.decideName ∧ n = s.argument then (callback s k, .calling k) else invalid
    | .calling k, .value (.prim (.num n)) =>
      if n = s.argument then (r.answer s, .answered k) else invalid
    | .answered k, .host name (.prim .undef) [.prim (.num n)] false =>
      if name = s.reportName then (.done (.prim .undef), .reported k n) else invalid
    | _, _ => invalid
  else invalid

abbrev world (s : Spec) (r : Reply) : World where
  σ := Phase
  init := .initial
  step := fun _ _ _ _ => (.unknown "unexpected primitive call", .invalid)
  hostRef := fun
    | .binding name, phase =>
      if s.valid && [s.registerName, s.decideName, s.reportName].contains name then
        some (.identity name, phase)
      else none
    | _, _ => none
  talk := advance s r

variable {s : Spec} {r : Reply} {k : Nat}

theorem register_step (ok : s.valid) :
    (world s r).talk (registration s k) .initial = (.done (.prim .undef), .registered k) := by
  simp [world, advance, registration, ok]

theorem decide_step (ok : s.valid) :
    (world s r).talk (decision s) (.registered k) = (callback s k, .calling k) := by
  simp [world, advance, decision, ok]

theorem return_step (ok : s.valid) :
    (world s r).talk (returned s) (.calling k) = (r.answer s, .answered k) := by
  simp [world, advance, returned, ok]

theorem report_step (ok : s.valid) (n : Float) :
    (world s r).talk (report s n) (.answered k) = (.done (.prim .undef), .reported k n) := by
  simp [world, advance, report, ok]

/-- Varying the world changes only the response to a completed call. -/
theorem answers_iff (ok : s.valid) (k : Nat) (q : Request) :
    (∃ r, (world s r).talk (returned s) (.calling k) = (q, .answered k)) ↔
      q = .done (.prim (.bool true)) ∨ q = .done (.prim (.bool false)) ∨
        q = .throw (.prim (.str s.refusal)) := by
  simp [world, advance, returned, ok]
  constructor
  · rintro ⟨r, rfl⟩
    cases r <;> simp [Reply.answer]
  · rintro (rfl | rfl | rfl)
    · exact ⟨.grant, rfl⟩
    · exact ⟨.deny, rfl⟩
    · exact ⟨.refuse, rfl⟩

/-- The only successful transitions of the world's message handler. -/
inductive Step (s : Spec) (r : Reply) : Phase → Told → Request → Phase → Prop where
  | register (k : Nat) : Step s r .initial (registration s k) (.done (.prim .undef)) (.registered k)
  | decide (k : Nat) : Step s r (.registered k) (decision s) (callback s k) (.calling k)
  | answer (k : Nat) : Step s r (.calling k) (returned s) (r.answer s) (.answered k)
  | reportValue (k : Nat) (n : Float) : Step s r (.answered k) (report s n) (.done (.prim .undef)) (.reported k n)

/-- Invert the actual world handler, including all malformed receivers,
argument lists, out-of-order calls and missing callback returns. -/
theorem classify (s : Spec) (r : Reply) (msg : Told) (phase : Phase) :
    advance s r msg phase = invalid ∨
      Step s r phase msg (advance s r msg phase).1 (advance s r msg phase).2 := by
  unfold advance
  split
  · split
    · split
      · next same => subst_vars; exact .inr (.register _)
      · exact .inl rfl
    · split
      · next same => obtain ⟨rfl, rfl⟩ := same; exact .inr (.decide _)
      · exact .inl rfl
    · split
      · next same => subst_vars; exact .inr (.answer _)
      · exact .inl rfl
    · split
      · next same => subst_vars; exact .inr (.reportValue _ _)
      · exact .inl rfl
    · exact .inl rfl
  · exact .inl rfl

theorem malformed {msg : Told} {phase : Phase}
    (bad : ∀ q next, ¬ Step s r phase msg q next) :
    (world s r).talk msg phase = invalid := by
  exact (classify s r msg phase).resolve_right (bad _ _)

theorem invalid_absorbing (msg : Told) :
    (world s r).talk msg .invalid = invalid := by
  apply malformed
  intro q next step
  cases step

theorem reported_inv {msg phase q n}
    (seen : (world s r).talk msg phase = (q, .reported k n)) :
    phase = .answered k ∧ msg = report s n ∧ q = .done (.prim .undef) := by
  change advance s r msg phase = _ at seen
  rcases classify s r msg phase with bad | step
  · rw [seen] at bad
    cases bad
  · rw [seen] at step
    cases step
    exact ⟨rfl, rfl, rfl⟩

theorem answered_inv {msg phase q}
    (seen : (world s r).talk msg phase = (q, .answered k)) :
    phase = .calling k ∧ msg = returned s ∧ q = r.answer s := by
  change advance s r msg phase = _ at seen
  rcases classify s r msg phase with bad | step
  · rw [seen] at bad
    cases bad
  · rw [seen] at step
    cases step
    exact ⟨rfl, rfl, rfl⟩

def atPhase (a : State (world s r)) (phase : Phase) : State (world s r) :=
  { a with world := { a.world with state := phase } }

def result {w : World} (s : Spec) (r : Reply) (a : State w) : Res w Val :=
  match r with
  | .grant => .ok (.bool true) a
  | .deny => .ok (.bool false) a
  | .refuse => .throw (.str s.refusal) a

private theorem result_inj {w} {a b : State w} :
    result s r a = result s r b ↔ a = b := by
  cases r <;> simp [result]

private theorem invalid_conversation {a b : State (world s r)} {msg : Told} {n : Nat}
    (bad : advance s r msg a.world.state = invalid) :
    Machine.converse true (n + 1) hostCode [] msg a ≠ result s r b := by
  have talkBad : talk msg a = .ok invalid.1 (atPhase a .invalid) := by
    rw [talk_apply]
    simp only [world, bad, invalid, atPhase]
  rw [Machine.converse]
  simp only [conversationStep, M.bind_apply, talkBad, invalid, worldUnknown]
  cases r <;> intro h <;> cases h

private theorem after_value {a b : State (world s r)} {v : WVal} {n : Nat}
    (ok : s.valid) (done : b.world.state = .answered k) :
    Machine.converse true (n + 1) hostCode [] (.value v) a = result s r b ↔
      a.world.state = .calling k ∧ v = .prim (.num s.argument) ∧ atPhase a (.answered k) = b := by
  have finish {i} (called : a.world.state = .calling i) :
      Machine.converse true (n + 1) hostCode [] (returned s) a =
        result s r (atPhase a (.answered i)) := by
    have answer : talk (returned s) a = .ok (r.answer s) (atPhase a (.answered i)) := by
      rw [talk_apply, called, return_step ok]
      rfl
    rw [Machine.converse]
    simp only [conversationStep, M.bind_apply, answer]
    cases r <;> rfl
  constructor
  · intro run
    rcases classify s r (.value v) a.world.state with bad | step
    · exact (invalid_conversation bad run).elim
    generalize phase : a.world.state = st at step
    generalize (advance s r (.value v) st).1 = request at step
    generalize (advance s r (.value v) st).2 = next at step
    cases step
    rw [← show returned s = Told.value (.prim (.num s.argument)) from rfl, finish phase,
      result_inj] at run
    have same := congrArg (fun t => t.world.state) run
    rw [done] at same
    cases same
    exact ⟨rfl, rfl, run⟩
  · rintro ⟨phase, rfl, rfl⟩
    exact finish phase

private theorem number_of_toW {w} {v : Val} {a b : State w} {n : Float}
    (encoded : toW v a = .ok (.prim (.num n)) b) : v = .num n ∧ a = b := by
  cases v <;> simp [toW, pure] at encoded
  · exact ⟨by rw [encoded.1], encoded.2⟩
  · rename_i sym
    cases sym <;> cases encoded
  · split at encoded <;> cases encoded

private theorem after_throw {a b : State (world s r)} {v : Val} {n : Nat} :
    (toldOf (.error v) >>= Machine.converse true (n + 1) hostCode []) a ≠ result s r b := by
  simp only [toldOf, M.bind_apply]
  cases encode : toW v a with
  | ok w t =>
    apply invalid_conversation (msg := .threw w) (a := t)
    simp [advance]
  | throw =>
    cases v <;> simp [toW, pure] at encode
    · rename_i sym
      cases sym <;> cases encode
    · split at encode <;> cases encode
  | _ => cases r <;> intro h <;> cases h

/-- The real host request at one less unit of conversation fuel. -/
def deliver (s : Spec) (k n : Nat) {w} : M w Told :=
  perform (Machine.call true n) (fun fn args => Machine.construct true n fn fn args)
    hostCode [] (callback s k)

private theorem deliver_iff {w} {a b : State w} {n : Nat} :
    deliver s k n a = .ok (returned s) b ↔
      ∃ addr, a.world.handed[k]? = some addr ∧
        Machine.call true n (.obj addr) .undef [.num s.argument] a = .ok (.num s.argument) b := by
  change ((fromW (.handle k) >>= fun fn =>
    Machine.call true n fn .undef [.num s.argument] >>= fun v =>
      toW v >>= fun out => pure (Told.value out)) a = _) ↔ _
  constructor
  · intro sent
    rw [M.bind_apply] at sent
    cases held : a.world.handed[k]? with
    | none => simp [fromW, held] at sent
    | some addr =>
      refine ⟨addr, rfl, ?_⟩
      simp only [fromW, held, M.bind_apply] at sent
      cases call : Machine.call true n (.obj addr) .undef [.num s.argument] a with
      | ok v t =>
        simp only [call] at sent
        cases encoded : toW v t <;> simp [encoded, pure, returned] at sent
        obtain ⟨rfl, rfl⟩ := sent
        obtain ⟨rfl, rfl⟩ := number_of_toW encoded
        rfl
      | _ => simp [call] at sent
  · rintro ⟨addr, held, call⟩
    rw [M.bind_apply]
    simp only [fromW, held, M.bind_apply, call]
    rfl

/-- The value supplied to the host comes only from the retained handle.
The evaluator must resolve its address and call that object successfully.
A missing slot, callback throw or evaluator stop cannot reach the answer. -/
theorem decision_iff {a b : State (world s r)} (n : Nat)
    (ok : s.valid) (saved : a.world.state = .registered k) (done : b.world.state = .answered k) :
    Machine.converse true (n + 2) hostCode [] (decision s) a = result s r b ↔
      ∃ addr t, a.world.handed[k]? = some addr ∧
        Machine.call true (n + 1) (.obj addr) .undef [.num s.argument] (atPhase a (.calling k)) =
          .ok (.num s.argument) t ∧
        t.world.state = .calling k ∧ atPhase t (.answered k) = b := by
  have ask : talk (decision s) a = .ok (callback s k) (atPhase a (.calling k)) := by
    rw [talk_apply, saved, decide_step ok]
    rfl
  rw [Machine.converse]
  simp only [conversationStep, M.bind_apply, ask, callback]
  let entered := atPhase a (.calling k)
  change ((attempt (deliver s k (n + 1)) >>= fun ans =>
    toldOf ans >>= Machine.converse true (n + 1) hostCode []) entered = _) ↔ _
  rw [M.attempt_bind_apply]
  constructor
  · cases delivered : deliver s k (n + 1) entered with
    | ok msg t =>
      have shape : ∃ v, msg = .value v := by
        unfold deliver callback perform requestCall at delivered
        simp only [M.bind_apply] at delivered
        repeat' split at delivered <;> try cases delivered
        exact ⟨_, rfl⟩
      obtain ⟨v, rfl⟩ := shape
      change Machine.converse true (n + 1) hostCode [] (.value v) t = _ → _
      intro h
      obtain ⟨phase, rfl, final⟩ := (after_value ok done).mp h
      obtain ⟨addr, held, call⟩ := deliver_iff.mp delivered
      exact ⟨addr, t, held, call, phase, final⟩
    | throw => exact fun h => (after_throw h).elim
    | _ => cases r <;> intro h <;> cases h
  · rintro ⟨addr, t, held, call, phase, final⟩
    have ran : deliver s k (n + 1) entered = .ok (returned s) t :=
      deliver_iff.mpr ⟨addr, held, call⟩
    rw [ran]
    exact (after_value ok done).mpr ⟨phase, rfl, final⟩

/-- A successful report on the machine can only follow an answer. Recover
the slot and number from the actual final state of the conversation. -/
theorem report_iff {a b : State (world s r)} {n : Nat} {value observed : Float}
    (ok : s.valid) (seen : b.world.state = .reported k observed) :
    Machine.converse true (n + 1) hostCode [] (report s value) a = .ok .undef b ↔
      a.world.state = .answered k ∧ value = observed ∧ atPhase a (.reported k value) = b := by
  have distinct : s.reportName ≠ s.decideName := by
    simp [Spec.valid] at ok
    exact Ne.symm ok.2
  cases phase : a.world.state with
  | answered i =>
    have answer : talk (report s value) a = .ok (.done (.prim .undef)) (atPhase a (.reported i value)) := by
      rw [talk_apply, phase, report_step ok]
      rfl
    rw [Machine.converse]
    simp only [conversationStep, M.bind_apply, answer]
    change Res.ok Val.undef (atPhase a (.reported i value)) = .ok .undef b ↔ _
    simp only [Res.ok.injEq, true_and, Phase.answered.injEq]
    constructor
    · rintro rfl
      change Phase.reported i value = .reported k observed at seen
      obtain ⟨rfl, rfl⟩ := Phase.reported.inj seen
      exact ⟨rfl, rfl, rfl⟩
    · rintro ⟨rfl, rfl, rfl⟩
      rfl
  | _ =>
    have bad : talk (report s value) a = .ok invalid.1 (atPhase a .invalid) := by
      rw [talk_apply, phase]
      simp [world, advance, ok, report, distinct, invalid, atPhase]
    rw [Machine.converse]
    simp [conversationStep, M.bind_apply, bad, invalid, worldUnknown]

/-- Local work between decision and report may change cells and jobs.
Only its preservation of the host phase is needed here. -/
theorem callback_of_report {a b c d : State (world s r)} {n m : Nat} {v observed : Float}
    (ok : s.valid) (saved : a.world.state = .registered k)
    (decided : Machine.converse true (n + 2) hostCode [] (decision s) a = result s r b)
    (kept : c.world.state = b.world.state)
    (reported : Machine.converse true (m + 1) hostCode [] (report s v) c = .ok .undef d)
    (seen : d.world.state = .reported k observed) :
    v = observed ∧ ∃ addr t, a.world.handed[k]? = some addr ∧
      Machine.call true (n + 1) (.obj addr) .undef [.num s.argument] (atPhase a (.calling k)) =
        .ok (.num s.argument) t ∧
      t.world.state = .calling k ∧ atPhase t (.answered k) = b := by
  obtain ⟨answered, same, _⟩ := (report_iff ok seen).mp reported
  exact ⟨same, (decision_iff n ok saved (kept.symm.trans answered)).mp decided⟩

end EsmSplit.Approaches.Operations.DecisionWorld

end

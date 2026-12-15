module

public import EsmSplit.CoreJS.World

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

end EsmSplit.Approaches.Operations.DecisionWorld

end

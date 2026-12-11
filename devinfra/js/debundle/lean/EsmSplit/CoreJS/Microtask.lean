module

public import EsmSplit.CoreJS.LinkedBehavior

@[expose] public section

namespace CoreJS.Microtask

/-- A host removes the next queued callback from its private state. The associated
handle is resolved through the CoreJS heap when the callback actually runs. -/
abbrev Take (w : World) := w.σ → Option (WVal × w.σ)

/-- A microtask's normal return value is discarded. If it throws, hand its
exception to the host using the same object table as synchronous callbacks. -/
def invoke {w : World} (fuel : Nat) (callback : WVal) : M w (Except WVal Unit) := do
  let result ← attempt (do
    let f ← fromW callback
    discard <| callFn fuel f .undef []
    pure ())
  match result with
  | .ok () => return .ok ()
  | .error e => return .error (← toW e)

structure Delivery where
  callback : WVal
  result : Except WVal Unit

/-- Dequeue before invoking the callback, so a nested enqueue sees the correct queue. -/
def runOne {w : World} (take : Take w) (fuel : Nat) : M w (Option Delivery) := fun s =>
  match take s.world.state with
  | none => .ok none s
  | some (callback, privateState) =>
    (do
      let result ← invoke fuel callback
      return some (Delivery.mk callback result)) { s with world := {s.world with state := privateState} }

/-- Only an actual completed callback witnesses delivery. -/
def Step {w : World} (take : Take w) (s : State w) (event : Delivery) (t : State w) : Prop :=
  ∃ fuel, runOne take fuel s = .ok (some event) t

/-- The states in a nonterminating sequence of completed deliveries form a
single run. Separate executable prefixes could choose incompatible histories. -/
def Infinite {w : World} (take : Take w) (s : State w) (events : Nat → Delivery) : Prop :=
  ∃ states : Nat → State w, states 0 = s ∧ ∀ n, Step take (states n) (events n) (states (n + 1))

inductive Finite {w : World} (take : Take w) : State w → List Delivery → State w → Prop where
  | nil (s) : Finite take s [] s
  | cons {s t final event rest} : Step take s event t → Finite take t rest final →
      Finite take s (event :: rest) final

/-- A normally initialized module has the same possible callback histories
and states in both layouts. The world and dequeue rule are shared throughout. -/
theorem afterStartup {worlds : World → Prop} {source candidate : Program}
    (same : LinkedBehavior.NormalEquivalent worlds source candidate) {w : World} (allowed : worlds w)
    (display : Display) (take : Take w) :
    (∀ events final,
      (∃ s, Ends w display source (.ok () s) ∧ Finite take s events final) ↔
      (∃ s, Ends w display candidate (.ok () s) ∧ Finite take s events final)) ∧
    (∀ events,
      (∃ s, Ends w display source (.ok () s) ∧ Infinite take s events) ↔
      (∃ s, Ends w display candidate (.ok () s) ∧ Infinite take s events)) := by
  constructor
  · intro events final
    exact exists_congr fun s => and_congr_left fun _ => same w allowed display s
  · intro events
    exact exists_congr fun s => and_congr_left fun _ => same w allowed display s

end CoreJS.Microtask

end

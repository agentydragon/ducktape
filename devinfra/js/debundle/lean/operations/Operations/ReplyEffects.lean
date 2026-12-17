module

public import Operations.ProtocolBranching

@[expose] public section

namespace EsmSplit.Approaches.Operations.ProtocolBranching

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {p q : Program} {w : World} {d : Display} {n : Nat} {spec : Protocol} {r : Reply}

/-- One deterministic implementation per alternative. The observation
and required event are independent of the actual dispatch result. -/
structure Handlers where
  world : Reply → World
  decEq : (reply : Reply) → DecidableEq (world reply).σ
  events : (reply : Reply) → (world reply).σ → List String
  expected : Reply → String

/-- An old state-preserving case is the same observation when dispatch
has no effects. No event is required for this compatibility result. -/
theorem Certificate.unchanged (cert : Certificate p q w d n spec)
    (allowed : r ∈ spec.allowed) (handled : Handles cert.toRequest r cert.atCall) :
    MatchesReply cert.toRequest cert.atCall r ∧
    Machine.runProgram w d (n+15) p = finish cert.site cert.atCall r ∧
    Machine.runProgram w d (n+15) q = finish cert.other cert.atCall r :=
  ⟨cert.complete r allowed, handled.runs⟩

variable {h : Handlers}

structure Effect (p q : Program) (h : Handlers) (d : Display) (n : Nat)
    (spec : Protocol) (r : Reply) where
  request : Request p q (h.world r) d n spec
  after : State (h.world r)
  dispatched : Handles request r after
  event : h.events r after.world.state =
    h.events r request.atCall.world.state ++ [h.expected r]
  observed : MatchesReply request after r

def Effect.reverse (e : Effect p q h d n spec r) : Effect q p h d n spec r :=
  ⟨e.request.reverse, e.after, e.dispatched, e.event, e.observed.symm⟩

/-- Extract the post-state from the actual machine call. -/
def dispatch (req : Request p q w d n spec) (r : Reply) :
    Except String (Σ after : State w, PLift (Handles req r after)) := do
  match actual : Machine.call (MachineSites.Kind.lexical.dispatch n)
      (.host spec.operation) spec.receiver spec.arguments req.atCall with
  | .ok v after =>
    if same : r = .returned v then
      return ⟨after, ⟨by subst r; exact actual⟩⟩
    throw "unexpected return"
  | .throw e after =>
    if same : r = .raised e then
      return ⟨after, ⟨by subst r; exact actual⟩⟩
    throw "unexpected throw"
  | .fuel => throw "dispatch exhausted fuel"
  | _ => throw "dispatch stopped"

def checkEffect (cut : ExchangeCut.Checked p q) (h : Handlers) (d : Display) (n count : Nat)
    (spec : Protocol) (r : Reply) : Except String (Effect p q h d n spec r) :=
  letI : DecidableEq (h.world r).σ := h.decEq r
  do
    let req ← locate cut (h.world r) d n count spec
    let ⟨after, ⟨ran⟩⟩ ← dispatch req r
    let .isTrue event := (inferInstance : Decidable
      (h.events r after.world.state = h.events r req.atCall.world.state ++ [h.expected r]))
      | throw "missing dispatch event"
    let ⟨observed⟩ ← checkReplies req after [r]
    return ⟨req, after, ran, event, observed r (by simp)⟩

def checkEach (cut : ExchangeCut.Checked p q) (h : Handlers) (d : Display) (n count : Nat)
    (spec : Protocol) : (cases : List Reply) →
    Except String (PLift (∀ r ∈ cases, Nonempty (Effect p q h d n spec r)))
  | [] => .ok ⟨by simp⟩
  | r :: rest => do
    let e ← checkEffect cut h d n count spec r
    let ⟨tail⟩ ← checkEach cut h d n count spec rest
    return ⟨by
      intro a mem
      rcases List.mem_cons.mp mem with rfl | later
      · exact ⟨e⟩
      · exact tail a later⟩

def checkEffects (cut : ExchangeCut.Checked p q) (h : Handlers) (d : Display) (n count : Nat)
    (spec : Protocol) (cases : List Reply) :
    Except String (PLift (∀ r ∈ spec.allowed, Nonempty (Effect p q h d n spec r))) := do
  if spec.allowed.isEmpty then throw "empty protocol"
  let .isTrue coverage := (inferInstance : Decidable (spec.allowed.Perm cases)) | throw "incomplete protocol"
  let ⟨done⟩ ← checkEach cut h d n count spec cases
  return ⟨fun r mem => done r (coverage.mem_iff.mp mem)⟩

theorem installedEffects {state : GraphState} {actual : Except String Program}
    {output : Program}
    (files : state.CertifiedOutput actual output)
    (all : ∀ r ∈ spec.allowed, Nonempty (Effect state.installed state.layout.installed h state.startupDisplay n spec r)) :
    ∀ r ∈ spec.allowed,
      Nonempty (Effect state.installed output h state.startupDisplay n spec r) ∧
      Nonempty (Effect output state.installed h state.startupDisplay n spec r) ∧
      Observed (Machine.runProgram (h.world r) state.startupDisplay (n+15) state.installed) ∧
      Machine.runProgram (h.world r) state.startupDisplay (n+15) state.installed =
        Machine.runProgram (h.world r) state.startupDisplay (n+15) output := by
  rw [files.target]
  intro reply allowed
  obtain ⟨e⟩ := all reply allowed
  obtain ⟨left, right⟩ := e.dispatched.runs
  rw [left, right]
  exact ⟨⟨e⟩, ⟨e.reverse⟩, e.observed.2⟩

end EsmSplit.Approaches.Operations.ProtocolBranching

end

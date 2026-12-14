module

public import Operations.ReplyTree

@[expose] public section

namespace EsmSplit.Approaches.Operations.TreePrefix

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

abbrev Host := Family (List Reply)

/-- The declaration supplies expectations, never states or continuations. -/
inductive Route where
  | pending (spec : Protocol)
  | last (spec : Protocol) (reply : Reply) (event : String)
  | more (spec : Protocol) (value : Val) (event : String) (tail : Route)

def Route.spec : Route → Protocol
  | .pending s | .last s .. | .more s .. => s

def Route.replies : Route → List Reply
  | .pending _ => []
  | .last _ r _ => [r]
  | .more _ v _ t => .returned v :: t.replies

def Route.frontier : Route → Option Protocol
  | .pending s => some s
  | .last .. => none
  | .more _ _ _ t => t.frontier

structure Frame where
  here : Point
  operation : String
  receiver : Val
  arguments : List Val
  answer : Option (Reply × Snapshot)

abbrev Trace := List Frame

variable {p q : Program} {host : Host} {path : List Reply} {d : Display} {n : Nat} {spec : Protocol}

def frame (c : Cursor p q (host.world path) d n spec) (result : Option (Reply × Snapshot)) : Frame :=
  ⟨point c, spec.operation, spec.receiver, spec.arguments, result⟩

def Responds (c : Cursor p q (host.world path) d n spec) (r : Reply)
    (event : String) (after : State (host.world path)) : Prop :=
  Handles c.toRequest r after ∧ after.world.state = c.atCall.world.state ++ [event]

/-- Every subsequent cursor comes from the preceding dispatch and the
intervening unit. No suffix evaluation is required at a pending call. -/
def Follows : (route : Route) → Cursor p q (host.world path) d n route.spec → Trace → Prop
  | .pending _, c, xs => xs = [frame c none]
  | .last _ r event, c, xs =>
    ∃ after, Responds c r event after ∧ xs = [frame c (some (r, snapshot after))] ∧
      Observed (finish c.call after r)
  | .more _ v event tail, c, xs =>
    ∃ after, Responds c (.returned v) event after ∧
      ∃ (next : Child c v after tail.spec) (ys : Trace),
        xs = frame c (some (.returned v, snapshot after)) :: ys ∧ Follows tail next.toCursor ys

def respond (c : Cursor p q (host.world path) d n spec) (r : Reply) (event : String) :
    Except String (Σ after, PLift (Responds c r event after)) := do
  let ⟨after, ⟨ran⟩⟩ ← dispatch c.toRequest r
  let .isTrue effect := (inferInstance : Decidable
    (after.world.state = c.atCall.world.state ++ [event])) | throw "wrong dispatch effect"
  return ⟨after, ⟨ran, effect⟩⟩

def walk (cut : ExchangeCut.Checked p q) :
    (route : Route) → (c : Cursor p q (host.world path) d n route.spec) →
    Except String (Σ xs, PLift (Follows route c xs))
  | .pending _, c => .ok ⟨[frame c none], ⟨rfl⟩⟩
  | .last _ r event, c => do
    let ⟨after, ⟨ran⟩⟩ ← respond c r event
    let ⟨done⟩ ← checkReplies c.call after [r]
    return ⟨[frame c (some (r, snapshot after))], ⟨after, ran, rfl, done r (by simp)⟩⟩
  | .more _ v event tail, c => do
    let ⟨after, ⟨ran⟩⟩ ← respond c (.returned v) event
    let next ← child cut c ran.1 tail.spec
    let ⟨ys, ⟨rest⟩⟩ ← walk cut tail next.toCursor
    return ⟨frame c (some (.returned v, snapshot after)) :: ys, ⟨after, ran, next, ys, rfl, rest⟩⟩

/-- A matching suspension is a prefix observation, not evidence of
completed startup. Only a closed leaf transfers a terminal result. -/
def Correspond (p q : Program) (w : World) (d : Display) (n : Nat) : Option Protocol → Prop
  | some s => Nonempty (ProtocolBranching.Request p q w d n s) ∧
      Nonempty (ProtocolBranching.Request q p w d n s)
  | none =>
    let run := runProgram w d (n + 4)
    Observed (run p) ∧ Observed (run q) ∧ ∀ result, run p = result ↔ run q = result

theorem Follows.observe {route : Route} {xs : Trace}
    {c : Cursor p q (host.world path) d n route.spec} (ok : Follows route c xs) :
    Correspond p q (host.world path) d n route.frontier := by
  induction route generalizing xs with
  | pending s =>
    exact ⟨⟨c.toRequest⟩, ⟨⟨c.site, c.rest, c.atCall, c.operation, c.receiver, c.arguments,
      c.target, c.source⟩⟩⟩
  | last s r e =>
    obtain ⟨_, ⟨ran, _⟩, _, observed⟩ := ok
    obtain ⟨left, right⟩ := ran.runs
    exact ⟨left.symm ▸ observed, right.symm ▸ observed, fun _ =>
      ⟨(right.trans left.symm).trans, (left.trans right.symm).trans⟩⟩
  | more s v e tail ih =>
    obtain ⟨_, _, next, ys, _, valid⟩ := ok
    exact ih (c := next.toCursor) valid

end EsmSplit.Approaches.Operations.TreePrefix

end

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

/-- Expanded nodes always have children. A pending node names the
request we must reach, without promising to handle any of its replies. -/
structure Choice where
  spec : Protocol
  event : Reply → String
  nonempty : spec.allowed ≠ []

inductive Tree where
  | pending (s : Protocol)
  | last (choice : Choice)
  | more (choice : Choice) (next : Val → Tree)

def Tree.routes : Tree → List Route
  | .pending s => [.pending s]
  | .last c => c.spec.allowed.map fun r => .last c.spec r (c.event r)
  | .more c next => c.spec.allowed.flatMap fun r => match r with
    | .raised _ => [.last c.spec r (c.event r)]
    | .returned v => (next v).routes.map fun tail => .more c.spec v (c.event r) tail

def SameCall (a b : Frame) : Prop :=
  a.here = b.here ∧ a.operation = b.operation ∧ a.receiver = b.receiver ∧ a.arguments = b.arguments

/-- Compare through the first differing reply, including the call
where replies diverge. Equal answers also require equal post-states. -/
def Agree : Trace → Trace → Prop
  | [], [] => True
  | a :: xs, b :: ys => SameCall a b ∧ match a.answer, b.answer with
    | some (r, s), some (t, u) => r = t → s = u ∧ Agree xs ys
    | none, none => Agree xs ys
    | _, _ => False
  | _, _ => False

def agree : (xs ys : Trace) → Except String (PLift (Agree xs ys))
  | [], [] => .ok ⟨trivial⟩
  | a :: xs, b :: ys => do
    let some ⟨same⟩ := pointEq a.here b.here | throw "different checkpoints"
    let .isTrue req := (inferInstance : Decidable
      (a.operation = b.operation ∧ a.receiver = b.receiver ∧ a.arguments = b.arguments))
      | throw "different requests"
    let call : SameCall a b := ⟨same, req⟩
    match ha : a.answer, hb : b.answer with
    | some (r, s), some (t, u) =>
      if h : r = t then
        let some ⟨post⟩ := snapshotEq s u | throw "different reply states"
        let ⟨tail⟩ ← agree xs ys
        return ⟨by rw [Agree, ha, hb]; exact ⟨call, fun _ => ⟨post, tail⟩⟩⟩
      else
        return ⟨by rw [Agree, ha, hb]; exact ⟨call, fun eq => False.elim (h eq)⟩⟩
    | none, none =>
      let ⟨tail⟩ ← agree xs ys
      return ⟨by rw [Agree, ha, hb]; exact ⟨call, tail⟩⟩
    | _, _ => throw "different frontiers"
  | _, _ => throw "different lengths"

def Valid (p q : Program) (host : Host) (d : Display) (n : Nat) (route : Route) (xs : Trace) : Prop :=
  ∃ c : Cursor p q (host.world route.replies) d n route.spec, Follows route c xs

def runRoute (cut : ExchangeCut.Checked p q) (host : Host) (d : Display) (n count : Nat) (route : Route) :
    Except String (Σ xs, PLift (Valid p q host d n route xs)) := do
  let c ← root cut (host.world route.replies) d n count route.spec
  let ⟨xs, ⟨ran⟩⟩ ← walk cut route c
  return ⟨xs, ⟨c, ran⟩⟩

def compareRest {β : Type} {rel : β → β → Prop}
    (compare : (x y : β) → Except String (PLift (rel x y)))
    (x : β) : (rest : List β) → Except String (PLift (∀ y ∈ rest, rel x y))
  | [] => .ok ⟨by simp⟩
  | y :: ys => do
    let ⟨first⟩ ← compare x y
    let ⟨tail⟩ ← compareRest compare x ys
    return ⟨by
      intro z mem
      rcases List.mem_cons.mp mem with rfl | later
      · exact first
      · exact tail z later⟩

def collect {α β : Type} {rel : β → β → Prop} {valid : α → β → Prop}
    (compare : (x y : β) → Except String (PLift (rel x y)))
    (one : (r : α) → Except String (Σ x, PLift (valid r x))) :
    (routes : List α) → Except String (Σ traces : List β, PLift (traces.Pairwise rel ∧
      ∀ route ∈ routes, ∃ xs ∈ traces, valid route xs))
  | [] => .ok ⟨[], ⟨by simp⟩⟩
  | r :: rs => do
    let ⟨x, ⟨ok⟩⟩ ← one r
    let ⟨xs, ⟨shared, all⟩⟩ ← collect compare one rs
    let ⟨same⟩ ← compareRest compare x xs
    return ⟨x :: xs, ⟨List.pairwise_cons.mpr ⟨same, shared⟩, by
      intro route mem
      rcases List.mem_cons.mp mem with rfl | later
      · exact ⟨x, by simp, ok⟩
      · obtain ⟨y, member, valid⟩ := all route later
        exact ⟨y, List.mem_cons_of_mem _ member, valid⟩⟩⟩

def Covered (p q : Program) (host : Host) (d : Display) (n : Nat) (routes : List Route) : Prop :=
  ∃ traces : List Trace, traces.Pairwise Agree ∧
    ∀ route ∈ routes, ∃ xs ∈ traces, Valid p q host d n route xs

def check (cut : ExchangeCut.Checked p q) (host : Host) (d : Display) (n count : Nat)
    (tree : Tree) (cases : List (List Reply)) :
    Except String (PLift (Covered p q host d n tree.routes)) := do
  unless cases.Perm (tree.routes.map Route.replies) do throw "incomplete tree"
  let ⟨traces, ⟨all⟩⟩ ← collect agree (runRoute cut host d n count) tree.routes
  return ⟨traces, all⟩

theorem Covered.installed {state : GraphState} {actual : Except String Program} {routes : List Route}
    (all : Covered state.installed state.layout.installed host state.startupDisplay n routes)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output) :
    Covered state.installed output host state.startupDisplay n routes ∧
    ∀ route ∈ routes, Correspond state.installed output (host.world route.replies)
      state.startupDisplay n route.frontier := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  refine ⟨all, ?_⟩
  intro route mem
  obtain ⟨_, _, valid⟩ := all
  obtain ⟨_, _, _, ran⟩ := valid route mem
  exact ran.observe

end EsmSplit.Approaches.Operations.TreePrefix

end

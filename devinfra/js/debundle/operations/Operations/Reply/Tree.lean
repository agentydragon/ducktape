module

public import Operations.Reply.Effects
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

/-! Shared cursors and state comparisons for direct host calls.
`TreePrefix` checks every route of a finite tree, including two-call
protocols. Retained conversations use these same reached call sites. -/

namespace EsmSplit.Approaches.Operations.ReplyTree

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching

variable {p q : Program} {w : World} {d : Display} {n : Nat} {spec : Protocol}

structure Cursor (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol)
    extends ProtocolBranching.Request p q w d n spec

def root (cut : ExchangeCut.Checked p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n count : Nat) (spec : Protocol) : Except String (Cursor p q w d n spec) := do
  return ⟨← ProtocolBranching.locate cut w d n count spec⟩

/-- Each machine assigns the reply and runs one intervening unit in
its own scope before reading the next request. -/
def Successor (a b : Site w n) (v : Val) (after : State w) : Prop :=
  ∃ found, MachineSites.locate n 1 a.rest (a.after v after) .lexical = .ok found ∧ b = found.cut

structure Child (first : Cursor p q w d n spec) (v : Val) (after : State w)
    (next : Protocol) extends Cursor p q w d n next where
  sourceStep : Successor first.site site v after
  targetStep : Successor first.other other v after

theorem Cursor.resume (first : Cursor p q w d n spec) {v : Val} {after : State w}
    (reply : Handles first.toRequest (.returned v) after)
    (a : MachineSites.Found n first.site.rest (first.site.after v after) .lexical)
    (b : MachineSites.Found n first.other.rest (first.other.after v after) .lexical) :
    MachineSites.Reached p d a.cut ∧ MachineSites.Reached q d b.cut :=
  ⟨.next first.source (reply.production first.left) a,
    .next first.target (reply.production first.right) b⟩

def child [DecidableEq w.σ] (cut : ExchangeCut.Checked p q) (first : Cursor p q w d n spec)
    {v : Val} {after : State w} (reply : Handles first.toRequest (.returned v) after)
    (next : Protocol) : Except String (Child first v after next) := do
  match left : MachineSites.locate n 1 first.site.rest (first.site.after v after) .lexical,
      right : MachineSites.locate n 1 first.other.rest (first.other.after v after) .lexical with
  | .ok a, .ok b =>
    have hits := first.resume reply a b
    let ⟨req, x, y⟩ ← pairSites cut next a.cut b.cut hits.1 hits.2
    return ⟨⟨req⟩, ⟨a, left, x⟩, ⟨b, right, y⟩⟩
  | .error e, _ | _, .error e => throw e

/-- Only the host conversation varies. Its entire state is an event
list. In particular there is no hidden mutable selector in a snapshot. -/
structure Family (ι : Type) where
  resolve : HostRef → List String → Option (HostValue × List String)
  talk : ι → Told → List String → CoreJS.Request × List String

abbrev Family.world {ι : Type} (driver : Family ι) (path : ι) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := driver.resolve
  talk := driver.talk path

-- Reindex for comparison only. All fields, including the host state,
-- are compared; no reindexed state is used for execution.
abbrev Snapshot := State World.probe × List String

variable {ι : Type} {family : Family ι} {path : ι}

def snapshot (s : State (family.world path)) : Snapshot :=
  (⟨s.heap, s.cells, s.region, s.out, s.jobs, s.microtaskErrors, ⟨(), s.world.handed⟩, s.display⟩, s.world.state)

def snapshotEq : SyntaxMatch.MatchEq Snapshot
  | (x, xs), (y, ys) => do
    let ⟨a⟩ ← StateMatch.probe x y
    let ⟨b⟩ ← SyntaxMatch.scalarEq xs ys
    return ⟨a ▸ b ▸ rfl⟩

structure Point where
  id : Nat
  result : Addr
  state : Snapshot
  suffix : List LinkedUnit
  targetSuffix : List LinkedUnit

def point (c : Cursor p q (family.world path) d n spec) : Point :=
  ⟨c.atCall.region - 1, c.site.result, snapshot c.atCall, c.site.rest, c.other.rest⟩

def unitEq : SyntaxMatch.MatchEq LinkedUnit
  | (i, s, e), (j, t, f) => do
    let ⟨ids⟩ ← SyntaxMatch.scalarEq i j
    let ⟨stmts⟩ ← SyntaxMatch.stmtEq s t
    let ⟨envs⟩ ← SyntaxMatch.scalarEq e f
    return ⟨ids ▸ stmts ▸ envs ▸ rfl⟩

def pointEq : SyntaxMatch.MatchEq Point
  | ⟨i, a, s, us, xs⟩, ⟨j, b, t, vs, ys⟩ => do
    let ⟨ids⟩ ← SyntaxMatch.scalarEq i j
    let ⟨cells⟩ ← SyntaxMatch.scalarEq a b
    let ⟨states⟩ ← snapshotEq s t
    let ⟨units⟩ ← SyntaxMatch.listEq unitEq us vs
    let ⟨target⟩ ← SyntaxMatch.listEq unitEq xs ys
    return ⟨ids ▸ cells ▸ states ▸ units ▸ target ▸ rfl⟩

/-- A common certified value for all alternatives. The first member
sets the reference, and every remaining member must match it. -/
def uniform {α β : Type} (eq : SyntaxMatch.MatchEq β) (P : α → β → Prop)
    (one : (a : α) → Except String (Σ b : β, PLift (P a b))) :
    (xs : List α) → Except String (Σ b : β, PLift (∀ a ∈ xs, P a b))
  | [] => .error "empty alternatives"
  | [a] => do
    let ⟨b, ⟨ok⟩⟩ ← one a
    return ⟨b, ⟨by simpa using ok⟩⟩
  | a :: x :: xs => do
    let ⟨b, ⟨ok⟩⟩ ← one a
    let ⟨other, ⟨rest⟩⟩ ← uniform eq P one (x :: xs)
    let some ⟨same⟩ := eq b other | throw "siblings diverged before their choice"
    return ⟨other, ⟨by
      intro y mem
      rcases List.mem_cons.mp mem with rfl | later
      · exact same ▸ ok
      · exact rest y later⟩⟩

end EsmSplit.Approaches.Operations.ReplyTree

end

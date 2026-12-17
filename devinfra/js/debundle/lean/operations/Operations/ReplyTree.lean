module

public import Operations.ReplyEffects
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

/-! Shared cursors and state comparisons for direct host calls.
`TreePrefix` checks every route of a finite tree, including two-call
protocols. Retained conversations use these same reached call sites. -/

namespace EsmSplit.Approaches.Operations.ReplyTree

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching

variable {p q : Program} {w : World} {d : Display} {n : Nat} {spec : Protocol}

/-- Keep the source cursor as well as the matching suspension. It is
the only way to reach a child, by resuming this initializer. -/
structure Cursor (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol)
    extends ProtocolBranching.Request p q w d n spec where
  unit : LinkedUnit
  before : State w
  position : AfterPrefix p d callFn n (unit :: rest) before
  direct : directInitializer? before unit = some site
  region : atCall = { before with region := site.id + 1 }

def suspendAt (cut : ExchangeCut.Checked p q) (spec : Protocol)
    {unit : LinkedUnit} {rest : List LinkedUnit} {s : State w}
    (position : AfterPrefix p d callFn n (unit :: rest) s) :
    Except String { c : Cursor p q w d n spec // c.unit = unit ∧ c.rest = rest ∧ c.before = s } := do
  match found : directInitializer? s unit with
  | none => throw "expected a direct initializer"
  | some site =>
    let .isTrue request := (inferInstance : Decidable
      (site.callee = .host spec.operation ∧ spec.receiver = .undef ∧ [site.argument] = spec.arguments))
      | throw "request mismatch"
    let .isTrue outside := (inferInstance : Decidable (site.id ∉ cut.left.map LinkedUnit.id))
      | throw "call inside exchange"
    have hit := position.reaches found
    return ⟨⟨⟨site, rest, { s with region := site.id + 1 }, request.1, request.2.1,
      request.2.2, hit, cut.reaches outside hit⟩, unit, s, position, found, rfl⟩, rfl, rfl, rfl⟩

def root (cut : ExchangeCut.Checked p q) (w : World) (d : Display) (n count : Nat) (spec : Protocol) :
    Except String (Cursor p q w d n spec) := do
  let linked := cut.pair.before.forWorld w d
  let .isTrue initial := (inferInstance : Decidable (linked.ready.region = 0)) | throw "not at root"
  let ⟨s, ⟨before⟩⟩ ← PrefixOutcomes.advance p w d n count (executableUnits linked) linked.ready
    (.start linked initial)
  match shape : (executableUnits linked).drop count with
  | [] => throw "missing root"
  | u :: rest =>
    have cursor : AfterPrefix p d callFn n (u :: rest) s := shape ▸ before
    return (← suspendAt cut spec cursor).val

/-- One intervening unit runs after the actual first reply. It can
read the result and change the operand of the next request. -/
structure Child (first : Cursor p q w d n spec) (v : Val) (after : State w)
    (next : Protocol) extends Cursor p q w d n next where
  middle : LinkedUnit
  remaining : first.rest = middle :: unit :: rest
  ran : DirectCallSchedule.run callFn (n + 4) [middle]
    { after.assign first.site.result v with region := 0 } = .ok () before

theorem Cursor.resume (first : Cursor p q w d n spec) {v : Val} {after : State w}
    (reply : Handles first.toRequest (.returned v) after) :
    AfterPrefix p d callFn n first.rest { after.assign first.site.result v with region := 0 } := by
  unfold Handles at reply
  rw [first.receiver, ← first.arguments, ← first.operation, first.region] at reply
  apply first.position.resume first.direct
  simp only [OpenCall.invoke, TerminalCall.pending, M.bind_apply, reply, Reply.result]
  rfl

def child (cut : ExchangeCut.Checked p q) (first : Cursor p q w d n spec)
    {v : Val} {after : State w} (reply : Handles first.toRequest (.returned v) after)
    (next : Protocol) : Except String (Child first v after next) := do
  match shape : first.rest with
  | middle :: u :: rest =>
    have pos := first.resume reply
    have ready : AfterPrefix p d callFn n (middle :: u :: rest)
        { after.assign first.site.result v with region := 0 } := shape ▸ pos
    match ran : DirectCallSchedule.run callFn (n + 4) [middle]
        { after.assign first.site.result v with region := 0 } with
    | .ok () mid =>
      let ⟨cursor, unitEq, restEq, beforeEq⟩ ← suspendAt cut next (ready.runUnit ran)
      return ⟨cursor, middle, by rw [unitEq, restEq]; exact shape, by rw [beforeEq]; exact ran⟩
    | _ => throw "intervening unit did not complete"
  | _ => throw "missing child"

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

def point (c : Cursor p q (family.world path) d n spec) : Point :=
  ⟨c.site.id, c.site.result, snapshot c.atCall, c.rest⟩

def unitEq : SyntaxMatch.MatchEq LinkedUnit
  | (i, s, e), (j, t, f) => do
    let ⟨ids⟩ ← SyntaxMatch.scalarEq i j
    let ⟨stmts⟩ ← SyntaxMatch.stmtEq s t
    let ⟨envs⟩ ← SyntaxMatch.scalarEq e f
    return ⟨ids ▸ stmts ▸ envs ▸ rfl⟩

def pointEq : SyntaxMatch.MatchEq Point
  | ⟨i, a, s, us⟩, ⟨j, b, t, vs⟩ => do
    let ⟨ids⟩ ← SyntaxMatch.scalarEq i j
    let ⟨cells⟩ ← SyntaxMatch.scalarEq a b
    let ⟨states⟩ ← snapshotEq s t
    let ⟨units⟩ ← SyntaxMatch.listEq unitEq us vs
    return ⟨ids ▸ cells ▸ states ▸ units ▸ rfl⟩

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

module

public import Operations.ReplyEffects
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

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

/-- A returned root value selects a nonempty child protocol. A raised
root value ends the path and has no child. -/
structure Plan where
  first : Protocol
  next : Val → Protocol
  rootEvent : Reply → String
  childEvent : Val → Reply → String

abbrev Path := Reply × Option Reply

def Plan.children (plan : Plan) : Reply → List (Option Reply)
  | .raised _ => [none]
  | .returned v => (plan.next v).allowed.map some

def Plan.paths (plan : Plan) : List Path :=
  plan.first.allowed.flatMap fun r => (plan.children r).map fun b => (r, b)

/-- Only the host conversation varies. Its entire state is an event
list. In particular there is no hidden mutable selector in a snapshot. -/
structure Family (ι : Type) where
  resolve : HostRef → List String → Option (HostValue × List String)
  talk : ι → Told → List String → CoreJS.Request × List String

abbrev Driver := Family Path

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

structure Shared where
  initial : Point
  after : Snapshot
  next : Option Point

def sharedEq : SyntaxMatch.MatchEq Shared
  | ⟨i, a, s⟩, ⟨j, b, t⟩ => do
    let ⟨x⟩ ← pointEq i j
    let ⟨y⟩ ← snapshotEq a b
    let ⟨z⟩ ← SyntaxMatch.optionEq pointEq s t
    return ⟨x ▸ y ▸ z ▸ rfl⟩

variable {driver : Driver} {plan : Plan}

/-- A path is tied to both linked programs at each actual call. If
dispatch raises at the root, the shared continuation is never run. -/
def PathProof (p q : Program) (driver : Driver) (plan : Plan) (d : Display) (n : Nat)
    (r : Reply) (b : Option Reply) (key : Shared) : Prop :=
  ∃ (first : Cursor p q (driver.world (r, b)) d n plan.first) (after : State (driver.world (r, b))),
    point first = key.initial ∧ snapshot after = key.after ∧
    Handles first.toRequest r after ∧
    after.world.state = first.atCall.world.state ++ [plan.rootEvent r] ∧
    Observed (finish first.call after r) ∧
    match (generalizing := false) r, b with
    | .raised _, none => key.next = none
    | .returned v, some answer =>
      ∃ (second : Child first v after (plan.next v)) (last : State (driver.world (r, b))),
        some (point second.toCursor) = key.next ∧
        Handles second.toRequest answer last ∧
        last.world.state = second.atCall.world.state ++ [plan.childEvent v answer] ∧
        Observed (finish second.call last answer)
    | _, _ => False

def runPath (cut : ExchangeCut.Checked p q) (driver : Driver) (plan : Plan) (d : Display)
    (n count : Nat) (r : Reply) (b : Option Reply) :
    Except String (Σ key, PLift (PathProof p q driver plan d n r b key)) := do
  let first ← root cut (driver.world (r, b)) d n count plan.first
  let ⟨after, ⟨response⟩⟩ ← dispatch first.toRequest r
  let .isTrue event := (inferInstance : Decidable
    (after.world.state = first.atCall.world.state ++ [plan.rootEvent r]))
    | throw "wrong root effect"
  let ⟨done⟩ ← checkReplies first.call after [r]
  match hr : r, hb : b with
  | .raised e, none =>
    return ⟨⟨point first, snapshot after, none⟩, ⟨by
      subst r b
      exact ⟨first, after, rfl, rfl, response, event, done _ (by simp), rfl⟩⟩⟩
  | .returned v, some answer =>
    have returned : Handles first.toRequest (.returned v) after :=
      Eq.trans response (congrArg (fun x => Reply.result x after) hr)
    let second ← child cut first returned (plan.next v)
    let ⟨last, ⟨reply⟩⟩ ← dispatch second.toRequest answer
    let .isTrue effect := (inferInstance : Decidable
      (last.world.state = second.atCall.world.state ++ [plan.childEvent v answer]))
      | throw "wrong child effect"
    let ⟨observed⟩ ← checkReplies second.call last [answer]
    return ⟨⟨point first, snapshot after, some (point second.toCursor)⟩, ⟨by
      subst r b
      exact ⟨first, after, rfl, rfl, response, event, done _ (by simp),
        second, last, rfl, reply, effect, observed answer (by simp)⟩⟩⟩
  | _, _ => throw "invalid path"

def Branch (p q : Program) (driver : Driver) (plan : Plan) (d : Display) (n : Nat)
    (r : Reply) (initial : Point) : Prop :=
  ∃ key : Shared, key.initial = initial ∧
    ∀ b ∈ plan.children r, PathProof p q driver plan d n r b key

def Covered (p q : Program) (driver : Driver) (plan : Plan) (d : Display) (n : Nat) : Prop :=
  ∃ initial, ∀ r ∈ plan.first.allowed, Branch p q driver plan d n r initial

def check (cut : ExchangeCut.Checked p q) (driver : Driver) (plan : Plan) (d : Display)
    (n count : Nat) (cases : List Path) : Except String (PLift (Covered p q driver plan d n)) := do
  unless cases.Perm plan.paths do throw "incomplete tree"
  let ⟨initial, all⟩ ← uniform pointEq (Branch p q driver plan d n) (fun r => do
    let ⟨key, ⟨siblings⟩⟩ ← uniform sharedEq (PathProof p q driver plan d n r)
      (runPath cut driver plan d n count r) (plan.children r)
    return ⟨key.initial, ⟨⟨key, rfl, siblings⟩⟩⟩) plan.first.allowed
  return ⟨⟨initial, all.down⟩⟩

theorem Covered.runs (all : Covered p q driver plan d n)
    {r b} (parent : r ∈ plan.first.allowed) (branch : b ∈ plan.children r) :
    let w := driver.world (r, b)
    Observed (runProgram w d (n + 4) p) ∧ runProgram w d (n + 4) p = runProgram w d (n + 4) q := by
  obtain ⟨_, roots⟩ := all
  obtain ⟨_, _, siblings⟩ := roots r parent
  obtain ⟨_, _, _, _, reply, _, done, _⟩ := siblings b branch
  obtain ⟨left, right⟩ := reply.runs
  exact ⟨left.symm ▸ done, left.trans right.symm⟩

/-- The decoded installation inherits both sets of reached calls and
the common sibling checkpoints. Transfer every observation in either
direction, without requiring successful evaluation on the target. -/
theorem Covered.installed {state : GraphState} {actual : Except String Program}
    (all : Covered state.installed state.layout.installed driver plan state.startupDisplay n)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output) :
    Covered state.installed output driver plan state.startupDisplay n ∧
    ∀ r ∈ plan.first.allowed, ∀ b ∈ plan.children r,
      let run := runProgram (driver.world (r, b)) state.startupDisplay (n + 4)
      Observed (run state.installed) ∧ Observed (run output) ∧
      ∀ result, run state.installed = result ↔ run output = result := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  refine ⟨all, ?_⟩
  intro r parent b branch
  obtain ⟨done, same⟩ := all.runs parent branch
  exact ⟨done, same ▸ done, fun result => ⟨same.symm.trans, same.trans⟩⟩

end EsmSplit.Approaches.Operations.ReplyTree

end

module

public import Operations.AwaitDelivery
public import Operations.DecisionWorld
public import Operations.MachineSites
public import Operations.PublicIdentity
public import Operations.ReplyTree

@[expose] public section

/-! A choice of reply must not select the state in which that choice is
made. Compare the reached registration, its result, the decision and the
return from the retained callback. Different replies may then take different
paths through the same suspended continuation. -/

namespace EsmSplit.Approaches.Operations.DecisionPrefix

open CoreJS CoreJS.LinkedBehavior DecisionWorld AwaitDelivery
open PublicIdentity (requireFact)

variable {s : Spec} {r : Reply} {p : Program} {d : Display} {n gap : Nat}

/-- The client proves that the actual decision initializer dispatches to
the conversation, ruling out intrinsic handlers for the chosen name. -/
def Dispatch (s : Spec) (n : Nat) : Prop :=
  ∀ (r : Reply) (a : State (world s r)),
    Machine.call true (n+3) (.host s.decideName) .undef [.num s.argument] a =
      Machine.converse true (n+2) hostCode [] (decision s) a

/-- Discharge dispatch for the fixture's ambient name with any numeric
argument. The host primitive table is checked separately by the caller. -/
theorem Dispatch.decide (name : s.decideName = "decide")
    (external : worldFunction s.decideName = none) (n : Nat) : Dispatch s n := by
  intro r a
  rw [name] at external
  have untyped : "decide".startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have fallback : hostAnswers a "decide" .undef [.num s.argument] = false := by
    simp only [hostAnswers, untyped, worldArgs, external]
    rfl
  rw [decision, name, Machine.call] <;> try decide
  change (if hostAnswers a "decide" .undef [.num s.argument] then
    hostCall "decide" .undef [.num s.argument]
    else Machine.converse true (n+2) hostCode []
      (.host "decide" (.prim .undef) [.prim (.num s.argument)] false)) a = _
  rw [fallback]
  rfl

/-- Keep all fields, including the host phase and handle table. This
change of index is only for comparison, never for execution. -/
abbrev Snapshot (s : Spec) := State (world s .grant)

def snapshot (a : State (world s r)) : Snapshot s :=
  ⟨a.heap, a.cells, a.region, a.out, a.jobs, a.microtaskErrors,
    ⟨a.world.state, a.world.handed⟩, a.display⟩

structure Point (s : Spec) where
  atCall : Snapshot s
  result : Addr
  rest : List LinkedUnit

def point (c : MachineSites.Cut (world s r) n) : Point s :=
  ⟨snapshot c.atCall, c.result, c.rest⟩

structure History (s : Spec) where
  ids : Ids
  registration : Point s
  registered : Snapshot s
  decision : Point s
  returned : Snapshot s

/-- The general code matcher does not handle saved machine frames.
Compare both handlers allocated by the observer's await, including their
environments and remaining statements. Other frame shapes fail closed. -/
def codeEq : SyntaxMatch.MatchEq Code
  | .awaitContinuation [.exprStmt, .stmtsRest e us] p r,
    .awaitContinuation [.exprStmt, .stmtsRest f vs] q t => do
    let ⟨env⟩ ← SyntaxMatch.scalarEq e f
    let ⟨body⟩ ← SyntaxMatch.listEq SyntaxMatch.stmtEq us vs
    let ⟨promise⟩ ← SyntaxMatch.scalarEq p q
    let ⟨kind⟩ ← SyntaxMatch.scalarEq r t
    return ⟨env ▸ body ▸ promise ▸ kind ▸ rfl⟩
  | a, b => StateMatch.codeMatch a b

def objectEq : SyntaxMatch.MatchEq Obj := fun a b => do
  let ⟨code⟩ ← SyntaxMatch.optionEq codeEq a.code b.code
  let ⟨rest⟩ ← StateMatch.objMatch {a with code := none} {b with code := none}
  return ⟨congr (congrArg (fun (o : Obj) c => {o with code := c}) rest) code⟩

def stateEq : SyntaxMatch.MatchEq (Snapshot s) := by
  letI : DecidableEq (world s .grant).σ := inferInstanceAs (DecidableEq Phase)
  exact fun a b => do
    let ⟨heap⟩ ← StateMatch.arrayMatch (StateMatch.arrayMatch objectEq) a.heap b.heap
    let ⟨rest⟩ ← StateMatch.state {a with heap := #[]} {b with heap := #[]}
    return ⟨congr (congrArg (fun (x : Snapshot s) h => {x with heap := h}) rest) heap⟩

def pointEq : SyntaxMatch.MatchEq (Point s)
  | ⟨a, i, us⟩, ⟨b, j, vs⟩ => do
    let ⟨state⟩ ← stateEq a b
    let ⟨dest⟩ ← SyntaxMatch.scalarEq i j
    let ⟨rest⟩ ← SyntaxMatch.listEq ReplyTree.unitEq us vs
    return ⟨state ▸ dest ▸ rest ▸ rfl⟩

def historyEq : SyntaxMatch.MatchEq (History s)
  | ⟨i, a, b, c, e⟩, ⟨j, f, g, h, u⟩ => do
    let ⟨ids⟩ ← SyntaxMatch.scalarEq i j
    let ⟨first⟩ ← pointEq a f
    let ⟨registered⟩ ← stateEq b g
    let ⟨second⟩ ← pointEq c h
    let ⟨returned⟩ ← stateEq e u
    return ⟨ids ▸ first ▸ registered ▸ second ▸ returned ▸ rfl⟩

/-- Both the exported writer and the paused observer still capture the
same live cell while the decision is outstanding. -/
structure Pending (i : Ids) (v : Val) (a : State (world s r)) : Prop where
  publicCells : Public i v a
  captures : Saved i a
  pending : (a.objAt i.promise).bind Obj.promise = some (.pending [])
  queue : a.jobs.toList = [job i.handler]

def checkPending (i : Ids) (v : Val) (a : State (world s r)) :
    Except String (PLift (Pending i v a)) := do
  let ⟨cells⟩ ← checkPublic i v a
  let ⟨captures⟩ ← saved i a
  let ⟨pending⟩ ← requireFact ((a.objAt i.promise).bind Obj.promise = some (.pending []))
    "observer promise is not pending"
  let ⟨queue⟩ ← requireFact (a.jobs.toList = [job i.handler]) "different pending reaction"
  return ⟨cells, captures, pending, queue⟩

/-- A branch ends immediately before the host consumes the callback
return. The answer equation also ties this cut to the real continuation. -/
structure Branch (p : Program) (d : Display) (s : Spec) (r : Reply) (n gap : Nat) where
  ids : Ids
  register : MachineSites.Cursor p (world s r) d n
  registered : State (world s r)
  decide : MachineSites.Cursor p (world s r) d n
  prior : Val
  returned : State (world s r)
  linked : Linked (world s r) p ids
  initial : register.cut.atCall.world.state = .initial
  sent : register.cut.callee = .host s.registerName ∧ register.cut.argument = .obj ids.callback
  exported : (register.cut.atCall.cellAt ids.send).bind Binding.value = some (.obj ids.callback)
  accepted : register.cut.production = .ok .undef registered
  savedSlot : registered.world.state = .registered ids.slot
  retained : PublicIdentity.Held registered ids.slot ids.callback
  next : register.next gap = .ok decide
  request : decide.cut.callee = .host s.decideName ∧ decide.cut.argument = .num s.argument
  phase : decide.cut.atCall.world.state = .registered ids.slot
  waiting : Pending ids prior decide.cut.atCall
  invoked : Machine.call true (n+1) (.obj ids.callback) .undef [.num s.argument]
    (atPhase decide.cut.atCall (.calling ids.slot)) = .ok (.num s.argument) returned
  calling : returned.world.state = .calling ids.slot
  written : Pending ids (.num s.argument) returned
  answer : decide.cut.production = result s r (atPhase returned (.answered ids.slot))

def Branch.history (a : Branch p d s r n gap) : History s :=
  ⟨a.ids, point a.register.cut, snapshot a.registered, point a.decide.cut, snapshot a.returned⟩

theorem Branch.resume (a : Branch p d s r n gap) :
    beforeJobs (world s r) d (n+15) p =
      a.decide.cut.resume (result s r (atPhase a.returned (.answered a.ids.slot))) := by
  rw [a.decide.reached.before, a.answer]

def answer (s : Spec) (r : Reply) (res : Res (world s r) Val) :
    Except String { t // res = result s r t } :=
  match r, res with
  | .grant, .ok (.bool true) t => .ok ⟨t, rfl⟩
  | .deny, .ok (.bool false) t => .ok ⟨t, rfl⟩
  | .refuse, .throw (.str e) t =>
    if h : e = s.refusal then .ok ⟨t, by rw [h]; rfl⟩ else .error "wrong refusal"
  | _, _ => .error "missing decision answer"

def view (s : Spec) (r : Reply) : Projection (world s r) where
  answered := fun | .answered k => some k | _ => none
  reported := fun | .reported k n => some (k, .num n) | _ => none

/-- The callback's return state is recoverable from the completed decision:
the final host step changes only the phase. No second call is needed. -/
theorem recover (route : Dispatch s n) (valid : s.valid) (i : Ids)
    (c : MachineSites.Cut (world s r) n) (t : State (world s r))
    (request : c.callee = .host s.decideName ∧ c.argument = .num s.argument)
    (phase : c.atCall.world.state = .registered i.slot)
    (held : c.atCall.world.handed[i.slot]? = some i.callback)
    (produced : c.production = result s r t) (done : t.world.state = .answered i.slot) :
    Machine.call true (n+1) (.obj i.callback) .undef [.num s.argument]
      (atPhase c.atCall (.calling i.slot)) = .ok (.num s.argument) (atPhase t (.calling i.slot)) := by
  unfold MachineSites.Cut.production at produced
  rw [request.1, request.2, route] at produced
  obtain ⟨addr, u, found, call, calling, rfl⟩ := (decision_iff n valid phase done).mp produced
  rw [held] at found
  cases found
  have restore : atPhase (atPhase u (.answered i.slot)) (.calling i.slot) = u := by
    simp [atPhase, ← calling]
  rw [restore]
  exact call

def inspect (route : Dispatch s n) (gap : Nat)
    (a : MachineSites.Cursor p (world s r) d n) : Except String (Branch p d s r n gap) := do
  let ⟨valid⟩ ← requireFact (s.valid = true) "ambiguous decision bindings"
  match accepted : a.cut.production with
  | .ok .undef registered =>
    match next : a.next gap with
    | .ok b =>
      let ⟨request⟩ ← b.cut.expect (.host s.decideName) (.num s.argument)
      let ⟨t, produced⟩ ← answer s r b.cut.production
      let ⟨i, linked⟩ ← linkedIds p (view s r) t
      let ⟨initial⟩ ← requireFact (a.cut.atCall.world.state = Phase.initial) "unexpected prior interaction"
      let ⟨sent⟩ ← a.cut.expect (.host s.registerName) (.obj i.callback)
      let ⟨exported⟩ ← requireFact
        ((a.cut.atCall.cellAt i.send).bind Binding.value = some (.obj i.callback)) "different exported callback"
      let ⟨slot⟩ ← requireFact (registered.world.state = Phase.registered i.slot) "wrong registration slot"
      let ⟨held⟩ ← requireFact (PublicIdentity.retained registered i.slot i.callback = true)
        "registration did not retain the public callback"
      let ⟨phase⟩ ← requireFact (b.cut.atCall.world.state = Phase.registered i.slot) "lost registration"
      let ⟨done⟩ ← requireFact (t.world.state = Phase.answered i.slot) "wrong decision slot"
      let some prior := (b.cut.atCall.cellAt i.current).bind Binding.value | throw "uninitialized live cell"
      let ⟨waiting⟩ ← checkPending i prior b.cut.atCall
      let u := atPhase t (.calling i.slot)
      let ⟨written⟩ ← checkPending i (.num s.argument) u
      have call := recover route valid i b.cut t request phase waiting.publicCells.1 produced done
      have restore : atPhase u (.answered i.slot) = t := by simp [u, atPhase, ← done]
      return ⟨i, a, registered, b, prior, u, linked, initial, sent, exported, accepted, slot,
        PublicIdentity.retained_held held, next, request, phase, waiting, call, rfl, written,
        by rw [restore]; exact produced⟩
    | .error why => throw why
  | _ => throw "registration did not return undefined"

/-- The same history witnesses *every* branch, including a host throw.
Indexing the program by reply also permits checking adversarial families.
A single installed program uses the constant family. -/
def Shared (program : Reply → Program) (d : Display) (s : Spec) (n gap : Nat) : Prop :=
  ∃ h : History s, ∀ r, ∃ a : Branch (program r) d s r n gap, a.history = h

/-- In particular the incoming value of the mutable export cannot
depend on which answer will follow, even if the callback overwrites it. -/
theorem Shared.beforeAnswer {program : Reply → Program} (shared : Shared program d s n gap)
    (r t : Reply) : ∃ (a : Branch (program r) d s r n gap) (b : Branch (program t) d s t n gap),
      a.history = b.history ∧ a.prior = b.prior := by
  obtain ⟨h, all⟩ := shared
  obtain ⟨a, left⟩ := all r
  obtain ⟨b, right⟩ := all t
  have same := left.trans right.symm
  refine ⟨a, b, same, ?_⟩
  have cell := congrArg (fun x => x.decision.atCall.cellAt x.ids.current) same
  change a.decide.cut.atCall.cellAt a.ids.current = b.decide.cut.atCall.cellAt b.ids.current at cell
  rw [a.waiting.publicCells.2.2.2.2, b.waiting.publicCells.2.2.2.2] at cell
  simpa using cell

def check {program : Reply → Program} (route : Dispatch s n) (gap : Nat)
    (start : (r : Reply) → Except String (MachineSites.Cursor (program r) (world s r) d n)) :
    Except String (PLift (Shared program d s n gap)) := do
  let one (r : Reply) : Except String (Σ h : History s,
      PLift (∃ a : Branch (program r) d s r n gap, a.history = h)) := do
    let a ← inspect route gap (← start r)
    return ⟨a.history, ⟨a, rfl⟩⟩
  let ⟨h, ⟨all⟩⟩ ← ReplyTree.uniform historyEq
    (fun r h => ∃ a : Branch (program r) d s r n gap, a.history = h)
    one [.grant, .deny, .refuse]
  return ⟨h, fun r => all r (by cases r <;> simp)⟩

end EsmSplit.Approaches.Operations.DecisionPrefix

end

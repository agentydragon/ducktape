module

public import Operations.Machine.DirectCall
public import Operations.TreePrefix
public import EsmSplit.CoreJS.Callback.CallbackHandle
public import EsmSplit.CoreJS.Modules.EntryExports

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReentryPaths

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

/-- One retained boolean delivery, followed by a host decision. The
callback writes its argument before returning false or throwing. -/
structure Contract where
  callback : Addr
  slot : Nat
  live : Addr

def Contract.message (k : Contract) : Told :=
  .host "register" (.prim .undef) [.handle k.slot] false

def Contract.ask (k : Contract) (arg : Bool) : CoreJS.Request :=
  .call (.handle k.slot) (.prim .undef) [.prim (.bool arg)]

def report (arg : Bool) : Told :=
  if arg then .threw (.prim (.str "delivery")) else .value (.prim (.bool false))

variable {p q : Program} {h : TreePrefix.Host} {path : List Reply} {d : Display}
  {k : Contract} {n : Nat} {arg : Bool}

def AtBoundary (k : Contract) (o : Obj) (s : State (h.world path)) (v : Val) (log : List String) : Prop :=
  CallbackHandle.Holds s k.slot k.callback o ∧
  s.cellAt k.live = some ⟨some v, true⟩ ∧ s.world.state = log

def boundary (k : Contract) (o : Obj) (s : State (h.world path)) (v : Val) (log : List String) :
    Except String (PLift (AtBoundary k o s v log)) := do
  let .isTrue same := (inferInstance : Decidable
    (s.world.handed.findIdx? (· == k.callback) = some k.slot ∧
      s.cellAt k.live = some ⟨some v, true⟩ ∧ s.world.state = log))
    | throw "wrong slot, live cell or history"
  match found : s.objAt k.callback with
  | none => throw "missing callback"
  | some obj =>
    let some ⟨eq⟩ := StateMatch.objMatch obj o | throw "changed callback"
    return ⟨⟨same.1, eq ▸ found⟩, same.2⟩

/-- Each program reaches the same evaluated call. Its own remaining
units must agree with the shared continuation on every possible reply. -/
structure Shared (p q : Program) (w : World) (d : Display) (n : Nat) (k : Contract) (op : String) where
  site : MachineSites.Cut w n .lexical
  left : MachineSites.Reached p d site
  other : MachineSites.Cut w n .lexical
  target : MachineSites.Reached q d other
  same : other.production = site.production
  right : MachineDirectCall.Reached q d site
  operation : site.callee = .host op
  argument : site.argument = .obj k.callback

def share {w : World} [DecidableEq w.σ] (k : Contract) (op : String)
    (a b : MachineSites.Cut w n .lexical)
    (left : MachineSites.Reached p d a) (right : MachineSites.Reached q d b) :
    Except String { c : Shared p q w d n k op // c.site = a ∧ c.other = b } := do
  let ⟨⟨callee, arg⟩⟩ ← a.expect (.host op) (.obj k.callback)
  let ⟨⟨callee', arg'⟩⟩ ← b.expect (.host op) (.obj k.callback)
  let some ⟨state⟩ := StateMatch.state a.atCall b.atCall | throw "different call states"
  have same : b.production = a.production := by
    simp only [MachineSites.Cut.production, callee, arg, callee', arg', state]
  let ⟨matched⟩ ← MachineDirectCall.compareCuts a b right
  return ⟨⟨a, left, b, right, same, matched, callee, arg⟩, rfl, rfl⟩

def registration (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ]
    (d : Display) (n count : Nat) (k : Contract) :
    Except String (Shared p q w d n k "register") := do
  let ⟨a, left⟩ ← MachineDirectCall.locate (pair.before.forWorld w d) n count
  let ⟨b, right⟩ ← MachineDirectCall.locate (pair.after.forWorld w d) n count
  return (← share k "register" a b left right).val

variable {w : World} {op : String}

def Shared.point (c : Shared p q (h.world path) d n k op) : Point :=
  ⟨c.site.atCall.region - 1, c.site.result, snapshot c.site.atCall, c.site.rest, c.other.rest⟩

def completed (site : MachineSites.Cut w n .lexical) (r : Res w Val) :=
  MachineSites.checkpoint (n + 15) (site.resume r)

theorem Shared.runs (c : Shared p q w d n k op) {r : Res w Val} (ran : c.site.production = r) :
    Machine.runProgram w d (n + 15) p = completed c.site r ∧
    Machine.runProgram w d (n + 15) q = completed c.site r := by
  rw [MachineCheckpoint.finish, MachineCheckpoint.finish, c.left.before, c.right.before, ran]
  exact ⟨rfl, rfl⟩

structure Handoff (c : Shared p q (h.world path) d n k "register") where
  obj : Obj
  fallback : hostFallback c.site.atCall "register" k.callback
  allocated : c.site.atCall.objAt k.callback = some obj
  handed : State (h.world path)
  sent : toW (.obj k.callback) c.site.atCall = .ok (.handle k.slot) handed
  initial : AtBoundary k obj handed .null []
variable {c : Shared p q (h.world path) d n k "register"}

def handoff (c : Shared p q (h.world path) d n k "register") :
    Except String (Handoff c) := do
  let .isTrue route := (inferInstance : Decidable (hostFallback c.site.atCall "register" k.callback = true))
    | throw "not a retained host call"
  match found : c.site.atCall.objAt k.callback with
  | none => throw "missing callback allocation"
  | some obj =>
    let ⟨slot, handed, ⟨sent, _⟩⟩ := CallbackHandle.send c.site.atCall k.callback
    let .isTrue same := (inferInstance : Decidable (slot = k.slot)) | throw "wrong handed slot"
    let ⟨initial⟩ ← boundary k obj handed .null []
    return ⟨obj, route, found, handed, same ▸ sent, initial⟩

/-- One actual conversation tick, starting from any prior report. -/
structure Step (k : Contract) (obj : Obj) (n : Nat) (msg : Told) (s : State (h.world path))
    (prior : Val) (log : List String) (arg : Bool) where
  entered : State (h.world path)
  asked : talk msg s = .ok (k.ask arg) entered
  before : AtBoundary k obj entered prior log
  result : Except Val Told
  next : State (h.world path)
  called : attempt (perform (Machine.call n) (fun f => Machine.construct n f f) hostCode []
    (k.ask arg)) entered = .ok result next
  reported : toldOf result next = .ok (report arg) next
  written : AtBoundary k obj next (.bool arg) log

theorem Step.retained {obj : Obj} {msg : Told} {s : State (h.world path)} {prior : Val}
    {log : List String} (e : Step k obj n msg s prior log arg) :
    Machine.converse (n + 1) hostCode [] msg s =
      Machine.converse n hostCode [] (report arg) e.next := by
  rw [Machine.converse]
  have called := e.called
  unfold Contract.ask at called
  simp only [conversationStep, M.bind_apply, e.asked, Contract.ask, called, e.reported]

def step (k : Contract) (obj : Obj) (n : Nat) (msg : Told) (s : State (h.world path))
    (prior : Val) (log : List String) (arg : Bool) :
    Except String (Step k obj n msg s prior log arg) := do
  match ask : talk msg s with
  | .ok (.call (.handle j) (.prim .undef) [.prim (.bool b)]) entered =>
    let .isTrue request := (inferInstance : Decidable (j = k.slot ∧ b = arg))
      | throw "wrong callback or argument"
    have asked : talk msg s = .ok (k.ask arg) entered := by
      rw [request.1, request.2] at ask
      exact ask
    let ⟨before⟩ ← boundary k obj entered prior log
    match ran : attempt (perform (Machine.call n) (fun f => Machine.construct n f f) hostCode [] (k.ask arg)) entered with
    | .ok result next =>
      let ⟨written⟩ ← boundary k obj next (.bool arg) log
      let valid ← (show Except String (PLift (toldOf result next = .ok (report arg) next)) from
        match arg, result with
        | false, .ok (.value (.prim (.bool false))) => .ok ⟨rfl⟩
        | true, .error (.str "delivery") => .ok ⟨rfl⟩
        | _, _ => .error "wrong callback outcome")
      return ⟨entered, asked, before,
        result, next, ran, valid.down, written⟩
    | _ => throw "callback did not complete"
  | _ => throw "expected retained callback"

structure Delivery (c : Shared p q (h.world path) d n k "register") (arg : Bool)
    extends Handoff c where
  tick : Step k obj (n + 3) k.message handed .null ["register"] arg

def deliver (c : Shared p q (h.world path) d n k "register") (arg : Bool) :
    Except String (Delivery c arg) := do
  let sent ← handoff c
  let tick ← step k sent.obj (n + 3) k.message sent.handed .null ["register"] arg
  return ⟨sent, tick⟩

def decision (close : Bool) : Reply :=
  if close then .raised (.str "closed") else .returned (.bool true)

def history (close : Bool) := ["register", if close then "closed" else "handled"]

/-- The handoff already fixes the production call's argument and state.
Consume the checked dialogue directly, including a retained callback throw. -/
theorem Handoff.dispatch (sent : Handoff c) :
    c.site.production = Machine.converse (n + 4) hostCode [] k.message sent.handed :=
  MachineDirectCall.dispatch c.operation c.argument sent.fallback sent.sent

theorem Handoff.handles (sent : Handoff c) {r : Res (h.world path) Val}
    (ran : Machine.converse (n + 4) hostCode [] k.message sent.handed = r) :
    c.site.production = r :=
  sent.dispatch.trans ran

def decisionRequest (close : Bool) : CoreJS.Request :=
  if close then .throw (.prim (.str "closed")) else .done (.prim (.bool true))

/-- Require the next host action itself, excluding any extra deliveries. -/
def terminal (msg : Told) (s : State (h.world path)) (close : Bool) :
    Except String (Σ t, PLift (talk msg s = .ok (decisionRequest close) t)) :=
  match close, talk msg s with
  | false, .ok (.done (.prim (.bool true))) t => .ok ⟨t, ⟨rfl⟩⟩
  | true, .ok (.throw (.prim (.str "closed"))) t => .ok ⟨t, ⟨rfl⟩⟩
  | _, .ok (.done _) _ => .error "unexpected return"
  | _, .ok (.throw _) _ => .error "unexpected throw"
  | _, .ok (.unknown _) _ => .error "unanswered report"
  | _, _ => .error "unexpected conversation end"

theorem terminalResult (n : Nat) {msg : Told} {s t : State (h.world path)} {close : Bool}
    (answer : talk msg s = .ok (decisionRequest close) t) :
    Machine.converse (n + 1) hostCode [] msg s = (decision close).result t := by
  rw [Machine.converse]
  cases close <;> simp only [conversationStep, M.bind_apply, answer, decisionRequest,
    Bool.false_eq_true, ↓reduceIte] <;> rfl

def Decided (e : Delivery c arg) (close : Bool) (after : State (h.world path)) : Prop :=
  talk (report arg) e.tick.next = .ok (decisionRequest close) after ∧
  c.site.production = (decision close).result after ∧
  AtBoundary k e.obj after (.bool arg) (history close)

def decideHost (e : Delivery c arg) (close : Bool) :
    Except String (Σ after, PLift (Decided e close after)) := do
  let ⟨after, ⟨last⟩⟩ ← terminal (report arg) e.tick.next close
  let ⟨valid⟩ ← boundary k e.obj after (.bool arg) (history close)
  have ran := e.tick.retained.trans (terminalResult (n + 2) last)
  return ⟨after, ⟨last, e.toHandoff.handles ran, valid⟩⟩

/-- The selector belongs to the driver, never to the mutable host state. -/
def pathFor (arg : Bool) (close : Bool) (answer : Option Reply) :=
  [.returned (.bool arg), decision close] ++ answer.toList

def accept := Reply.returned (.str "accepted")
def expired := Reply.raised (.str "expired")
def answers := [some accept, some expired, none]

/-- A reached request and its associated state. Registration compares
the handoff. Confirmation compares the preceding registration result. -/
abbrev Checkpoint := Point × Snapshot

def checkpointEq : SyntaxMatch.MatchEq Checkpoint
  | (c, s), (u, t) => do
    let ⟨a⟩ ← pointEq c u
    let ⟨b⟩ ← snapshotEq s t
    return ⟨a ▸ b ▸ rfl⟩

structure Prefix where
  start : Checkpoint
  entered : Snapshot
  reported : Snapshot

def Delivery.key (e : Delivery c arg) : Prefix :=
  ⟨(c.point, snapshot e.handed), snapshot e.tick.entered, snapshot e.tick.next⟩

def prefixEq : SyntaxMatch.MatchEq Prefix
  | ⟨a, u, v⟩, ⟨b, x, y⟩ => do
    let ⟨same⟩ ← checkpointEq a b
    let ⟨entered⟩ ← snapshotEq u x
    let ⟨ran⟩ ← snapshotEq v y
    return ⟨same ▸ entered ▸ ran ▸ rfl⟩

def Halt (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (arg : Bool) (key : Prefix) : Prop :=
  let w := h.world (pathFor arg true none)
  ∃ (c : Shared p q w d n k "register") (e : Delivery c arg) (after : State w),
    e.key = key ∧ Decided e true after

def checkObserved {w : World} : (r : Res w Unit) → Except String (PLift (Observed r))
  | .ok () s => InteractiveCall.checkEnded (.ok () s)
  | .throw v s => InteractiveCall.checkEnded (.throw v s)
  | .fuel => .error "reply exhausted fuel"
  | .unknown _ _ => .error "unanswered reply branch"
  | .violated _ => .error "reply violated a premise"

def Complete (p q : Program) (w : World) (d : Display) (n : Nat) : Prop :=
  let run := Machine.runProgram w d (n + 15)
  Observed (run p) ∧ Observed (run q) ∧ ∀ result, run p = result ↔ run q = result

def Correspond (p q : Program) (w : World) (d : Display) (n : Nat) (k : Contract) : Option Reply → Prop
  | none => Nonempty (Shared p q w d n k "confirm")
  | some _ => Complete p q w d n

def response (site : MachineSites.Cut w n .lexical) (r : Reply) :
    Except String (Σ t, PLift (site.production = r.result t)) := do
  match ran : site.production with
  | .ok v t =>
    if same : r = .returned v then return ⟨t, ⟨by subst r; exact ran⟩⟩
    throw "unexpected return"
  | .throw e t =>
    if same : r = .raised e then return ⟨t, ⟨by subst r; exact ran⟩⟩
    throw "unexpected throw"
  | .fuel => throw "dispatch exhausted fuel"
  | _ => throw "dispatch stopped"

def confirmationEvent (r : Reply) := if r == accept then "accepted" else "expired"

def Answered (site : MachineSites.Cut (h.world path) n .lexical) : Option Reply → Prop
  | none => True
  | some r => ∃ t, site.production = r.result t ∧
      t.world.state = site.atCall.world.state ++ [confirmationEvent r] ∧
      Observed (completed site (r.result t))

def answerAt (site : MachineSites.Cut (h.world path) n .lexical) :
    (answer : Option Reply) → Except String (PLift (Answered site answer))
  | none => .ok ⟨trivial⟩
  | some r => do
    let ⟨t, ⟨ran⟩⟩ ← response site r
    let .isTrue effect := (inferInstance : Decidable
      (t.world.state = site.atCall.world.state ++ [confirmationEvent r])) | throw "wrong dispatch effect"
    let ⟨done⟩ ← checkObserved (completed site (r.result t))
    return ⟨t, ran, effect, done⟩

/-- A successful registration initializes the result in each program.
Execute exactly one intervening unit on each side before confirmation. -/
def Confirmation (c : Shared p q (h.world path) d n k "register") (o : Obj)
    (after : State (h.world path)) (v : Val) (log : List String) (answer : Option Reply)
    (shared : Checkpoint) : Prop :=
  c.site.production = .ok (.bool true) after ∧
  ∃ (a : MachineSites.Found n c.site.rest (c.site.after (.bool true) after) .lexical)
    (b : MachineSites.Found n c.other.rest (c.other.after (.bool true) after) .lexical)
    (next : Shared p q (h.world path) d n k "confirm"),
    a.pre.length = 1 ∧ b.pre.length = 1 ∧ next.site = a.cut ∧ next.other = b.cut ∧
    AtBoundary k o next.site.atCall v log ∧ hostFallback next.site.atCall "confirm" k.callback ∧
    shared = (next.point, snapshot after) ∧ Answered next.site answer

def confirm (c : Shared p q (h.world path) d n k "register") (o : Obj)
    {after : State (h.world path)} (returned : c.site.production = .ok (.bool true) after)
    (v : Val) (log : List String) (answer : Option Reply) :
    Except String (Σ shared, PLift (Confirmation c o after v log answer shared)) := do
  let a ← MachineSites.locate n 1 c.site.rest (c.site.after (.bool true) after) .lexical
  let b ← MachineSites.locate n 1 c.other.rest (c.other.after (.bool true) after) .lexical
  let .isTrue count := (inferInstance : Decidable (a.pre.length = 1 ∧ b.pre.length = 1))
    | throw "missing intervening unit"
  let ⟨next, first, second⟩ ← share k "confirm" a.cut b.cut
    (.next c.left returned a) (.next c.target (c.same.trans returned) b)
  let ⟨valid⟩ ← boundary k o next.site.atCall v log
  let .isTrue fallback := (inferInstance : Decidable (hostFallback next.site.atCall "confirm" k.callback = true))
    | throw "not a host confirmation"
  let ⟨ran⟩ ← answerAt next.site answer
  return ⟨(next.point, snapshot after), ⟨returned, a, b, next, count.1, count.2, first, second,
    valid, fallback, rfl, ran⟩⟩

theorem Confirmation.observe {o : Obj} {after : State (h.world path)} {v log answer shared}
    (ok : Confirmation c o after v log answer shared) :
    Correspond p q (h.world path) d n k answer := by
  obtain ⟨_, _, _, next, _, _, _, _, _, _, _, ran⟩ := ok
  cases answer with
  | none => exact ⟨next⟩
  | some r =>
    obtain ⟨_, actual, _, observed⟩ := ran
    obtain ⟨left, right⟩ := next.runs actual
    simp only [Correspond, Complete]
    rw [left, right]
    exact ⟨observed, observed, fun _ => Iff.rfl⟩

def Continued (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (arg : Bool) (key : Prefix) (answer : Option Reply) (shared : Checkpoint) : Prop :=
  let w := h.world (pathFor arg false answer)
  ∃ (c : Shared p q w d n k "register") (e : Delivery c arg) (after : State w),
    e.key = key ∧ Decided e false after ∧
    Confirmation c e.obj after (.bool arg) (history false) answer shared

def halt (cut : CheckedProbePair p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) (arg : Bool) :
    Except String (Σ key, PLift (Halt p q h d n k arg key)) := do
  let c ← registration cut (h.world (pathFor arg true none)) d n count k
  let e ← deliver c arg
  let ⟨after, ⟨ok⟩⟩ ← decideHost e true
  return ⟨e.key, ⟨c, e, after, rfl, ok⟩⟩

def resume (cut : CheckedProbePair p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) (arg : Bool) (key : Prefix) (answer : Option Reply) :
    Except String (Σ shared, PLift (Continued p q h d n k arg key answer shared)) := do
  let c ← registration cut (h.world (pathFor arg false answer)) d n count k
  let e ← deliver c arg
  let some ⟨same⟩ := prefixEq e.key key | throw "different callback prefix"
  let ⟨after, ⟨ok⟩⟩ ← decideHost e false
  let ⟨shared, ⟨ran⟩⟩ ← confirm c e.obj ok.2.1 (.bool arg) (history false) answer
  return ⟨shared, ⟨c, e, after, same, ok, ran⟩⟩

def Branch (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (arg : Bool) (start : Checkpoint) : Prop :=
  ∃ key : Prefix, key.start = start ∧ Halt p q h d n k arg key ∧
    ∃ shared, ∀ a ∈ answers, Continued p q h d n k arg key a shared

def Covered (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract) : Prop :=
  ∃ start, ∀ arg : Bool, Branch p q h d n k arg start

def check (cut : CheckedProbePair p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) :
    Except String (PLift (Covered p q h d n k)) := do
  let ⟨start, ⟨all⟩⟩ ← uniform checkpointEq (Branch p q h d n k) (fun arg => do
    let ⟨key, ⟨closed⟩⟩ ← halt cut h d n count k arg
    let ⟨shared, ⟨rest⟩⟩ ← uniform checkpointEq (Continued p q h d n k arg key)
      (resume cut h d n count k arg key) answers
    return ⟨key.start, ⟨key, rfl, closed, shared, rest⟩⟩) [false, true]
  return ⟨start, fun arg => all arg (by cases arg <;> simp)⟩

/-- A second mutable export with the same current value is insufficient. -/
def Aliases (k : Contract) (cells : EntryExports.Bindings) : Prop :=
  ("live", k.live) ∈ cells ∧ ("current", k.live) ∈ cells

def aliases (k : Contract) (cells : EntryExports.Bindings) : Except String (PLift (Aliases k cells)) := do
  let .isTrue same := (inferInstance : Decidable
    (("live", k.live) ∈ cells ∧ ("current", k.live) ∈ cells)) | throw "substituted live alias"
  return ⟨same⟩

def Published (p : Program) (owner : String) (k : Contract) : Prop :=
  ∃ link : CheckedLink p World.probe [], ∃ cells,
    EntryExports.resolve owner link.linked = .ok cells ∧ Aliases k cells

/-- Resolve the actual handed slot again after startup. Read the same
public cell before and after delivery, including on a callback throw. -/
def later (slot : Nat) (cell : Addr) (fuel : Nat) (args : List Val) :
    M w (Val × Except Val Val × Val) := do
  let before ← readCell cell
  let callback ← fromW (.handle slot)
  let result ← attempt (Machine.call fuel callback .undef args)
  let after ← readCell cell
  return (before, result, after)

def observe (p : Program) (display : Display) (fuel slot : Nat) (cell : Addr)
    (budget : Nat) (args : List Val) : Option (Res w (Val × Except Val Val × Val)) :=
  match Machine.runProgram w display fuel p with
  | .ok () s | .throw _ s => some (later slot cell budget args s)
  | _ => none

theorem Covered.installed {state : GraphState} {actual : Except String Program}
    (all : Covered state.installed state.layout.installed h state.startupDisplay n k)
    {output : Program}
    (files : state.CertifiedOutput actual output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : Aliases k cells) :
    Published state.installed original.name k ∧ Published output original.name k ∧
    Covered state.installed output h state.startupDisplay n k ∧
    ∀ arg : Bool,
      (let w := h.world (pathFor arg true none)
       ∃ t : State w, t.cellAt k.live = some ⟨some (.bool arg), true⟩ ∧
         t.world.state = history true ∧
         ∀ p ∈ [state.installed, output],
           Machine.runProgram w state.startupDisplay (n + 15) p = .throw (.str "closed") t ∧
           ∀ budget args, observe p state.startupDisplay (n + 15) k.slot k.live budget args =
             some (later k.slot k.live budget args t)) ∧
      ∀ a ∈ answers, Correspond state.installed output (h.world (pathFor arg false a))
        state.startupDisplay n k a := by
  rw [files.target]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  refine ⟨⟨pair.before, cells, resolved, same⟩, ⟨pair.after, table, right,
    perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩, all, ?_⟩
  intro arg
  obtain ⟨_, branches⟩ := all
  obtain ⟨_, _, closed, _, rest⟩ := branches arg
  constructor
  · obtain ⟨c, _, after, _, _, handled, _, written, log⟩ := closed
    obtain ⟨l, r⟩ := c.runs handled
    refine ⟨after, written, log, ?_⟩
    intro p mem
    have run : Machine.runProgram (h.world (pathFor arg true none)) state.startupDisplay (n + 15) p =
        .throw (.str "closed") after := by
      simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
      rcases mem with rfl | rfl
      · exact l
      · exact r
    refine ⟨run, ?_⟩
    intro budget args
    unfold observe
    rw [run]
  · intro a allowed
    obtain ⟨_, _, _, _, _, valid⟩ := rest a allowed
    exact valid.observe

end EsmSplit.Approaches.Operations.ReentryPaths

end

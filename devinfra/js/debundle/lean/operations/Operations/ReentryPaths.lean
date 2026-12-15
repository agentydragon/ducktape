module

public import Operations.TreePrefix
public import Operations.RetainedAlias

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReentryPaths

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree

/-- One retained boolean delivery, followed by a host decision. The
callback writes its argument before returning false or throwing. -/
structure Contract where
  callback : Addr
  slot : Nat
  live : Addr

def Contract.registration (k : Contract) : Protocol :=
  ⟨"register", .undef, [.obj k.callback], [.returned (.bool true), .raised (.str "closed")]⟩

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

structure Handoff (c : Cursor p q (h.world path) d n k.registration) where
  obj : Obj
  fallback : hostFallback c.atCall "register" k.callback
  allocated : c.atCall.objAt k.callback = some obj
  handed : State (h.world path)
  sent : toW (.obj k.callback) c.atCall = .ok (.handle k.slot) handed
  initial : AtBoundary k obj handed .null []
variable {c : Cursor p q (h.world path) d n k.registration}

def handoff (c : Cursor p q (h.world path) d n k.registration) :
    Except String (Handoff c) := do
  let .isTrue route := (inferInstance : Decidable (hostFallback c.atCall "register" k.callback = true))
    | throw "not a retained host call"
  match found : c.atCall.objAt k.callback with
  | none => throw "missing callback allocation"
  | some obj =>
    let ⟨slot, handed, ⟨sent, _⟩⟩ := handoffWitness found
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
  called : attempt (perform (callFn n) (construct n) hostCode [] (k.ask arg)) entered = .ok result next
  reported : toldOf result next = .ok (report arg) next
  written : AtBoundary k obj next (.bool arg) log

theorem Step.retained {obj : Obj} {msg : Told} {s t : State (h.world path)} {prior : Val}
    {log : List String} {reply : Except Val Val} (e : Step k obj n msg s prior log arg)
    (rest : RetainedReply k.slot n (report arg) e.next reply t) :
    RetainedReply k.slot (n + 1) msg s reply t :=
  .call e.asked e.called e.reported rest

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
    match ran : attempt (perform (callFn n) (construct n) hostCode [] (k.ask arg)) entered with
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

structure Delivery (c : Cursor p q (h.world path) d n k.registration) (arg : Bool)
    extends Handoff c where
  tick : Step k obj n k.message handed .null ["register"] arg

theorem Delivery.retained (e : Delivery c arg) {reply : Except Val Val} {t : State (h.world path)}
    (rest : RetainedReply k.slot n (report arg) e.tick.next reply t) :
    RetainedReply k.slot (n + 1) k.message e.handed reply t :=
  e.tick.retained rest

def deliver (c : Cursor p q (h.world path) d n k.registration) (arg : Bool) :
    Except String (Delivery c arg) := do
  let sent ← handoff c
  let tick ← step k sent.obj n k.message sent.handed .null ["register"] arg
  return ⟨sent, tick⟩

def decision (close : Bool) : Reply :=
  if close then .raised (.str "closed") else .returned (.bool true)

def outcome (close : Bool) : Except Val Val :=
  if close then .error (.str "closed") else .ok (.bool true)

def history (close : Bool) := ["register", if close then "closed" else "handled"]

theorem snapshot_injective {x y : State (h.world path)} (eq : snapshot x = snapshot y) : x = y := by
  rcases x with ⟨_, _, _, _, _, errorsX, ⟨_, _⟩, _⟩
  rcases y with ⟨_, _, _, _, _, errorsY, ⟨_, _⟩, _⟩
  simp only [snapshot, Prod.mk.injEq, State.mk.injEq] at eq
  grind

def Decided (e : Delivery c arg) (close : Bool) (after : State (h.world path)) : Prop :=
  RetainedReply k.slot (n + 1) k.message e.handed (outcome close) after ∧
  Handles c.toRequest (decision close) after ∧
  AtBoundary k e.obj after (.bool arg) (history close)

/-- The retained conversation and the ordinary outer dispatch must
produce the same state, including the callback's write on failure. -/
def decideHost {c : Cursor p q (h.world path) d (n + 1) k.registration} (e : Delivery c arg) (close : Bool) :
    Except String (Σ after, PLift (Decided e close after)) := do
  let ⟨after, ⟨handled⟩⟩ ← dispatch c.toRequest (decision close)
  let ⟨valid⟩ ← boundary k e.obj after (.bool arg) (history close)
  match answer : talk (report arg) e.tick.next with
  | .ok (.done (.prim (.bool true))) t =>
    let .isTrue yes := (inferInstance : Decidable (close = false)) | throw "expected host throw"
    let some ⟨eq⟩ := snapshotEq (snapshot t) (snapshot after) | throw "different dispatch state"
    have same := snapshot_injective eq
    return ⟨after, ⟨by
      rw [yes]
      rw [same] at answer
      exact e.retained (.done answer rfl), handled, valid⟩⟩
  | .ok (.throw (.prim (.str "closed"))) t =>
    let .isTrue no := (inferInstance : Decidable (close = true)) | throw "unexpected host throw"
    let some ⟨eq⟩ := snapshotEq (snapshot t) (snapshot after) | throw "different dispatch state"
    have same := snapshot_injective eq
    return ⟨after, ⟨by
      rw [no]
      rw [same] at answer
      exact e.retained (.threw answer rfl), handled, valid⟩⟩
  | _ => throw "missing host decision"

/-- The selector belongs to the driver, never to the mutable host state. -/
def pathFor (arg : Bool) (close : Bool) (answer : Option Reply) :=
  [.returned (.bool arg), decision close] ++ answer.toList

def accept := Reply.returned (.str "accepted")
def expired := Reply.raised (.str "expired")
def answers := [some accept, some expired, none]

def Contract.confirm (k : Contract) : Protocol :=
  ⟨"confirm", .undef, [.obj k.callback], [accept, expired]⟩

def Contract.route (k : Contract) : Option Reply → TreePrefix.Route
  | none => .pending k.confirm
  | some r => .last k.confirm r (if r == accept then "accepted" else "expired")

structure Prefix where
  start : Point
  handed : Snapshot
  entered : Snapshot
  reported : Snapshot

def Delivery.key (e : Delivery c arg) : Prefix :=
  ⟨point c, snapshot e.handed, snapshot e.tick.entered, snapshot e.tick.next⟩

def prefixEq : SyntaxMatch.MatchEq Prefix
  | ⟨a, b, u, v⟩, ⟨i, j, x, y⟩ => do
    let ⟨same⟩ ← pointEq a i
    let ⟨sent⟩ ← snapshotEq b j
    let ⟨entered⟩ ← snapshotEq u x
    let ⟨ran⟩ ← snapshotEq v y
    return ⟨same ▸ sent ▸ entered ▸ ran ▸ rfl⟩

def Halt (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (arg : Bool) (key : Prefix) : Prop :=
  let w := h.world (pathFor arg true none)
  ∃ (c : Cursor p q w d n k.registration) (e : Delivery c arg) (after : State w),
    e.key = key ∧ Decided e true after

def Continued (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (arg : Bool) (key : Prefix) (answer : Option Reply) (shared : Shared) : Prop :=
  let w := h.world (pathFor arg false answer)
  ∃ (c : Cursor p q w d n k.registration) (e : Delivery c arg) (after : State w),
    e.key = key ∧ Decided e false after ∧
    ∃ (next : Child c (.bool true) after (k.route answer).spec) (xs : TreePrefix.Trace),
      AtBoundary k e.obj next.atCall (.bool arg) (history false) ∧
      hostFallback next.atCall "confirm" k.callback ∧
      shared = ⟨point c, snapshot after, some (point next.toCursor)⟩ ∧
      TreePrefix.Follows (k.route answer) next.toCursor xs

def halt (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) (arg : Bool) :
    Except String (Σ key, PLift (Halt p q h d (n + 1) k arg key)) := do
  let c ← root cut (h.world (pathFor arg true none)) d (n + 1) count k.registration
  let e ← deliver c arg
  let ⟨after, ⟨ok⟩⟩ ← decideHost e true
  return ⟨e.key, ⟨c, e, after, rfl, ok⟩⟩

def resume (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) (arg : Bool) (key : Prefix) (answer : Option Reply) :
    Except String (Σ shared, PLift (Continued p q h d (n + 1) k arg key answer shared)) := do
  let c ← root cut (h.world (pathFor arg false answer)) d (n + 1) count k.registration
  let e ← deliver c arg
  let some ⟨same⟩ := prefixEq e.key key | throw "different callback prefix"
  let ⟨after, ⟨ok⟩⟩ ← decideHost e false
  have returned : Handles c.toRequest (.returned (.bool true)) after := ok.2.1
  let next ← child cut c returned (k.route answer).spec
  let ⟨valid⟩ ← boundary k e.obj next.atCall (.bool arg) (history false)
  let .isTrue fallback := (inferInstance : Decidable (hostFallback next.atCall "confirm" k.callback = true))
    | throw "not a host confirmation"
  let ⟨xs, ⟨ran⟩⟩ ← TreePrefix.walk cut (k.route answer) next.toCursor
  return ⟨⟨point c, snapshot after, some (point next.toCursor)⟩,
    ⟨c, e, after, same, ok, next, xs, valid, fallback, rfl, ran⟩⟩

abbrev Start := Point × Snapshot

def starts : SyntaxMatch.MatchEq Start
  | (c, s), (u, t) => do
    let ⟨a⟩ ← pointEq c u
    let ⟨b⟩ ← snapshotEq s t
    return ⟨a ▸ b ▸ rfl⟩

def Branch (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (arg : Bool) (start : Start) : Prop :=
  ∃ key : Prefix, (key.start, key.handed) = start ∧ Halt p q h d n k arg key ∧
    ∃ shared, ∀ a ∈ answers, Continued p q h d n k arg key a shared

def Covered (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract) : Prop :=
  ∃ start, ∀ arg : Bool, Branch p q h d n k arg start

def check (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) :
    Except String (PLift (Covered p q h d (n + 1) k)) := do
  let ⟨start, ⟨all⟩⟩ ← uniform starts (Branch p q h d (n + 1) k) (fun arg => do
    let ⟨key, ⟨closed⟩⟩ ← halt cut h d n count k arg
    let ⟨shared, ⟨rest⟩⟩ ← uniform sharedEq (Continued p q h d (n + 1) k arg key)
      (resume cut h d n count k arg key) answers
    return ⟨(key.start, key.handed), ⟨key, rfl, closed, shared, rest⟩⟩) [false, true]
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

theorem Covered.installed {state : GraphState} {actual : Except String Program}
    (all : Covered state.installed state.layout.installed h state.startupDisplay n k)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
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
           runProgram w state.startupDisplay (n + 4) p = .throw (.str "closed") t ∧
           ∀ budget args, RetainedAlias.observe p state.startupDisplay (n + 4) k.slot k.live budget args =
             some (RetainedAlias.later k.slot k.live budget args t)) ∧
      ∀ a ∈ answers, TreePrefix.Correspond state.installed output (h.world (pathFor arg false a))
        state.startupDisplay n (k.route a).frontier := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  refine ⟨⟨pair.before, cells, resolved, same⟩, ⟨pair.after, table, right,
    perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩, all, ?_⟩
  intro arg
  obtain ⟨_, branches⟩ := all
  obtain ⟨_, _, closed, _, rest⟩ := branches arg
  constructor
  · obtain ⟨c, _, after, _, _, handled, _, written, log⟩ := closed
    obtain ⟨l, r⟩ := handled.runs
    refine ⟨after, written, log, ?_⟩
    intro p mem
    have run : runProgram (h.world (pathFor arg true none)) state.startupDisplay (n + 4) p =
        .throw (.str "closed") after := by
      simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
      rcases mem with rfl | rfl
      · exact l
      · exact r
    refine ⟨run, ?_⟩
    intro budget args
    unfold RetainedAlias.observe
    rw [run]
  · intro a allowed
    obtain ⟨_, _, _, _, _, _, _, _, _, _, valid⟩ := rest a allowed
    exact valid.observe

end EsmSplit.Approaches.Operations.ReentryPaths

end

module

public import Operations.ReentryPaths

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReentryTree

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree ReentryPaths

inductive End where
  | done | closed | pending
  deriving DecidableEq

structure Route where
  args : List Bool
  stop : End

/-- A fork may end the conversation or request another delivery.
The tree provides no states, callback implementations or continuations. -/
inductive Tree where
  | leaf (stop : End)
  | call (arg : Bool) (tail : Tree)
  | fork (left right : Tree)

def Tree.routes : Tree → List Route
  | .leaf stop => [⟨[], stop⟩]
  | .call arg tail => tail.routes.map fun r => ⟨arg :: r.args, r.stop⟩
  | .fork left right => left.routes ++ right.routes

def Route.path (r : Route) : List Reply :=
  (r.args.map fun arg => .returned (.bool arg)) ++
    [match r.stop with
     | .done => .returned (.str "done")
     | .closed => .raised (.str "closed")
     | .pending => .returned .undef]

variable {p q : Program} {h : TreePrefix.Host} {path : List Reply} {d : Display}
  {k : Contract} {n : Nat} {o : Obj} {s t : State (h.world path)} {msg : Told}

structure Tick where
  arg : Bool
  entered : Snapshot
  reported : Snapshot

def event (arg : Bool) := if arg then "call true" else "call false"

def End.request : End → CoreJS.Request
  | .done => decisionRequest false
  | .closed => decisionRequest true
  | .pending => .unknown "pending"

def End.reply (stop : End) (t : State (h.world path)) : Res (h.world path) Val :=
  match stop with
  | .done => .ok (.bool true) t
  | .closed => .throw (.str "closed") t
  | .pending => .unknown (.world "pending") t

def Finish (n : Nat) (msg : Told) (s : State (h.world path))
    (stop : End) (t : State (h.world path)) : Prop :=
  Machine.converse n hostCode [] msg s = stop.reply t

/-- Prefix evidence contains a real step at every edge, including
those preceding an unanswered report. Only a leaf may decide the call. -/
inductive Walk (k : Contract) (o : Obj) (stop : End) :
    Nat → Told → State (h.world path) → Val → List String → List Bool →
    List Tick → State (h.world path) → Prop where
  | leaf {n msg s v log t}
      (endStep : talk msg s = .ok stop.request t)
      (final : AtBoundary k o t v (log ++ [match stop with
        | .done => "done" | .closed => "closed" | .pending => "pending"])) :
      Walk k o stop (n + 1) msg s v log [] [] t
  | call {n msg s v log arg args xs t}
      (e : Step k o n msg s v (log ++ [event arg]) arg)
      (tail : Walk k o stop n (report arg) e.next (.bool arg) (log ++ [event arg]) args xs t) :
      Walk k o stop (n + 1) msg s v log (arg :: args)
        (⟨arg, snapshot e.entered, snapshot e.next⟩ :: xs) t

theorem Walk.finish {v : Val} {log : List String} {args : List Bool} {xs : List Tick} {stop : End}
    (ran : Walk k o stop n msg s v log args xs t) : Finish n msg s stop t := by
  induction ran with
  | @leaf n msg s v log t last _ =>
    cases stop with
    | done => exact terminalResult n (close := false) last
    | closed => exact terminalResult n (close := true) last
    | pending =>
      change talk msg s = .ok (.unknown "pending") t at last
      rw [Finish, Machine.converse, End.reply]
      simp only [conversationStep, M.bind_apply, last, worldUnknown]
  | call e _ ih => exact e.retained.trans ih

def walk (k : Contract) (o : Obj) (stop : End) :
    (fuel : Nat) → (msg : Told) → (s : State (h.world path)) → (v : Val) → (log : List String) →
    (args : List Bool) → Except String (Σ xs, Σ t, PLift (Walk k o stop fuel msg s v log args xs t))
  | 0, _, _, _, _, _ => .error "conversation exhausted fuel"
  | n + 1, msg, s, v, log, arg :: rest => do
    let e ← ReentryPaths.step k o n msg s v (log ++ [event arg]) arg
    let ⟨xs, t, ⟨tail⟩⟩ ← walk k o stop n (report arg) e.next (.bool arg) (log ++ [event arg]) rest
    return ⟨⟨arg, snapshot e.entered, snapshot e.next⟩ :: xs, t, ⟨.call e tail⟩⟩
  | n + 1, msg, s, v, log, [] => do
    match kind : stop with
    | .done =>
      let ⟨t, ⟨last⟩⟩ ← terminal msg s false
      let ⟨ok⟩ ← boundary k o t v (log ++ ["done"])
      return ⟨[], t, ⟨by subst stop; exact .leaf last ok⟩⟩
    | .closed =>
      let ⟨t, ⟨last⟩⟩ ← terminal msg s true
      let ⟨ok⟩ ← boundary k o t v (log ++ ["closed"])
      return ⟨[], t, ⟨by subst stop; exact .leaf last ok⟩⟩
    | .pending =>
      match last : talk msg s with
      | .ok (.unknown "pending") t =>
        let ⟨ok⟩ ← boundary k o t v (log ++ ["pending"])
        return ⟨[], t, ⟨by subst stop; exact .leaf last ok⟩⟩
      | _ => throw "expected a pending report"

theorem Finish.runs {stop : End} {c : Shared p q (h.world path) d n k "register"}
    (sent : Handoff c) (endStep : Finish (n + 4) k.message sent.handed stop t) :
    Machine.runProgram (h.world path) d (n + 15) p = completed c.site (stop.reply t) ∧
    Machine.runProgram (h.world path) d (n + 15) q = completed c.site (stop.reply t) :=
  c.runs (sent.handles endStep)

/-- Compare entries and post-report states while the host issues the
same requests. The initial point and handoff are compared separately.
A shorter path has already matched through its last report. -/
def Common : List Tick → List Tick → Prop
  | x :: xs, y :: ys => x.arg = y.arg →
      x.entered = y.entered ∧ x.reported = y.reported ∧ Common xs ys
  | _, _ => True

def common : (xs ys : List Tick) → Except String (PLift (Common xs ys))
  | x :: xs, y :: ys => do
    if same : x.arg = y.arg then
      let some ⟨entered⟩ := snapshotEq x.entered y.entered | throw "different callback entry"
      let some ⟨sent⟩ := snapshotEq x.reported y.reported | throw "different callback write"
      let ⟨rest⟩ ← common xs ys
      return ⟨fun _ => ⟨entered, sent, rest⟩⟩
    else return ⟨fun eq => False.elim (same eq)⟩
  | [], _ => .ok ⟨trivial⟩
  | _ :: _, [] => .ok ⟨trivial⟩

abbrev Trace := Checkpoint × List Tick

def Agree (x y : Trace) := x.1 = y.1 ∧ Common x.2 y.2

def agree (x y : Trace) : Except String (PLift (Agree x y)) := do
  let some ⟨same⟩ := checkpointEq x.1 y.1 | throw "different registration"
  let ⟨ok⟩ ← common x.2 y.2
  return ⟨same, ok⟩

def Valid (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract)
    (r : Route) (xs : Trace) : Prop :=
  let w := h.world r.path
  ∃ (c : Shared p q w d n k "register") (sent : Handoff c) (t : State w),
    xs.1 = (c.point, snapshot sent.handed) ∧
    Walk k sent.obj r.stop (n + 4) k.message sent.handed .null [] r.args xs.2 t ∧
    (r.stop = .done → Observed (completed c.site (.ok (.bool true) t)))

def runRoute (cut : CheckedProbePair p q) (h : TreePrefix.Host) (d : Display) (n count : Nat)
    (k : Contract) (r : Route) : Except String (Σ xs, PLift (Valid p q h d n k r xs)) := do
  let c ← registration cut (h.world r.path) d n count k
  let sent ← handoff c
  let ⟨xs, t, ⟨ran⟩⟩ ← walk k sent.obj r.stop (n + 4) k.message sent.handed .null [] r.args
  if done : r.stop = .done then
    let ⟨ok⟩ ← checkObserved (completed c.site (.ok (.bool true) t))
    return ⟨((c.point, snapshot sent.handed), xs), ⟨c, sent, t, rfl, ran,
      fun _ => ok⟩⟩
  else
    return ⟨((c.point, snapshot sent.handed), xs), ⟨c, sent, t, rfl, ran,
      fun eq => False.elim (done eq)⟩⟩

def Covered (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract) (tree : Tree) :=
  ∃ traces : List Trace, traces.Pairwise Agree ∧
    ∀ r ∈ tree.routes, ∃ xs ∈ traces, Valid p q h d n k r xs

def check (cut : CheckedProbePair p q) (h : TreePrefix.Host) (d : Display) (n count : Nat)
    (k : Contract) (tree : Tree) : Except String (PLift (Covered p q h d n k tree)) := do
  let ⟨xs, ⟨all⟩⟩ ← TreePrefix.collect agree (runRoute cut h d n count k) tree.routes
  return ⟨xs, all⟩

def Expected {w : World} (stop : End) (res : Res w Unit) : Prop :=
  match stop with
  | .done => Observed res
  | .closed => ∃ t, res = .throw (.str "closed") t
  | .pending => ∃ t, res = .unknown (.world "pending") t

theorem Covered.installed {state : GraphState} {actual : Except String Program} {tree : Tree}
    (all : Covered state.installed state.layout.installed h state.startupDisplay n k tree)
    {output : Program}
    (files : state.CertifiedOutput actual output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : Aliases k cells) :
    Published state.installed original.name k ∧ Published output original.name k ∧
    Covered state.installed output h state.startupDisplay n k tree ∧
    ∀ r ∈ tree.routes,
      let run := Machine.runProgram (h.world r.path) state.startupDisplay (n + 15)
      Expected r.stop (run state.installed) ∧ Expected r.stop (run output) ∧
      ∀ res, run state.installed = res ↔ run output = res := by
  rw [files.target]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  refine ⟨⟨pair.before, cells, resolved, same⟩, ⟨pair.after, table, right,
    perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩, all, ?_⟩
  intro r member
  obtain ⟨_, _, covered⟩ := all
  obtain ⟨_, _, c, sent, t, _, ran, done⟩ := covered r member
  obtain ⟨l, r'⟩ := ran.finish.runs sent
  have expected : Expected r.stop (completed c.site (r.stop.reply t)) := by
    cases stop : r.stop with
    | done => exact done stop
    | closed | pending => exact ⟨t, rfl⟩
  dsimp only
  rw [l, r']
  exact ⟨expected, expected, fun _ => Iff.rfl⟩

end EsmSplit.Approaches.Operations.ReentryTree

end

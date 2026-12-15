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

def Finish (k : Contract) (n : Nat) (msg : Told) (s : State (h.world path))
    (stop : End) (t : State (h.world path)) : Prop :=
  match stop with
  | .done => RetainedReply k.slot n msg s (.ok (.bool true)) t
  | .closed => RetainedReply k.slot n msg s (.error (.str "closed")) t
  | .pending => converse n hostCode [] msg s = .unknown (.world "pending") t

/-- Prefix evidence contains a real step at every edge, including
those preceding an unanswered report. Only a leaf may decide the call. -/
inductive Walk (k : Contract) (o : Obj) (stop : End) :
    Nat → Told → State (h.world path) → Val → List String → List Bool →
    List Tick → State (h.world path) → Prop where
  | leaf {n msg s v log t}
      (endStep : Finish k (n + 1) msg s stop t)
      (final : AtBoundary k o t v (log ++ [match stop with
        | .done => "done" | .closed => "closed" | .pending => "pending"])) :
      Walk k o stop (n + 1) msg s v log [] [] t
  | call {n msg s v log arg args xs t}
      (e : Step k o n msg s v (log ++ [event arg]) arg)
      (tail : Walk k o stop n (report arg) e.next (.bool arg) (log ++ [event arg]) args xs t) :
      Walk k o stop (n + 1) msg s v log (arg :: args)
        (⟨arg, snapshot e.entered, snapshot e.next⟩ :: xs) t

theorem Walk.finish {v : Val} {log : List String} {args : List Bool} {xs : List Tick} {stop : End}
    (ran : Walk k o stop n msg s v log args xs t) : Finish k n msg s stop t := by
  induction ran with
  | leaf last _ => exact last
  | call e _ ih =>
    cases stop with
    | done => exact e.retained ih
    | closed => exact e.retained ih
    | pending =>
      simp only [Finish] at ih ⊢
      rw [converse]
      have called := e.called
      unfold construct Contract.ask at called
      simp only [conversationStep, M.bind_apply, e.asked, Contract.ask, called, e.reported, ih]

def walk (k : Contract) (o : Obj) (stop : End) :
    (fuel : Nat) → (msg : Told) → (s : State (h.world path)) → (v : Val) → (log : List String) →
    (args : List Bool) → Except String (Σ xs, Σ t, PLift (Walk k o stop fuel msg s v log args xs t))
  | 0, _, _, _, _, _ => .error "conversation exhausted fuel"
  | n + 1, msg, s, v, log, arg :: rest => do
    let e ← ReentryPaths.step k o n msg s v (log ++ [event arg]) arg
    let ⟨xs, t, ⟨tail⟩⟩ ← walk k o stop n (report arg) e.next (.bool arg) (log ++ [event arg]) rest
    return ⟨⟨arg, snapshot e.entered, snapshot e.next⟩ :: xs, t, ⟨.call e tail⟩⟩
  | n + 1, msg, s, v, log, [] => do
    match last : talk msg s with
    | .ok (.done (.prim (.bool true))) t =>
      let .isTrue done := (inferInstance : Decidable (stop = .done)) | throw "unexpected return"
      let ⟨ok⟩ ← boundary k o t v (log ++ ["done"])
      return ⟨[], t, ⟨by subst stop; exact .leaf (RetainedReply.done last rfl) ok⟩⟩
    | .ok (.throw (.prim (.str "closed"))) t =>
      let .isTrue closed := (inferInstance : Decidable (stop = .closed)) | throw "unexpected throw"
      let ⟨ok⟩ ← boundary k o t v (log ++ ["closed"])
      return ⟨[], t, ⟨by subst stop; exact .leaf (RetainedReply.threw last rfl) ok⟩⟩
    | .ok (.unknown "pending") t =>
      let .isTrue pending := (inferInstance : Decidable (stop = .pending)) | throw "unanswered report"
      let ⟨ok⟩ ← boundary k o t v (log ++ ["pending"])
      return ⟨[], t, ⟨by
        subst stop
        refine .leaf ?_ ok
        rw [Finish, converse]
        simp only [conversationStep, M.bind_apply, last, worldUnknown]⟩⟩
    | _ => throw "unexpected conversation end"

def result (c : OpenCall (h.world path)) (t : State (h.world path)) : End → Res (h.world path) Unit
  | .done => c.resume (.bool true) t
  | .closed => .throw (.str "closed") t
  | .pending => .unknown (.world "pending") t

theorem Finish.runs {stop : End} {c : Cursor p q (h.world path) d n k.registration}
    (sent : Handoff c) (endStep : Finish k (n + 1) k.message sent.handed stop t) :
    runProgram (h.world path) d (n + 4) p = result c.call t stop ∧
    runProgram (h.world path) d (n + 4) q = result c.call t stop := by
  have args : c.call.args = [.obj k.callback] := c.arguments
  rw [c.source.runProgram, c.target.runProgram]
  change c.call.invoke (callFn (n + 2)) c.atCall = _ ∧ c.call.invoke (callFn (n + 2)) c.atCall = _
  rw [OpenCall.invoke_host c.operation args sent.fallback (n + 1)]
  cases stop with
  | pending =>
    simp only [Finish, Contract.message] at endStep
    simp only [M.bind_apply, sent.sent, endStep, result, and_self]
  | done =>
    have ran := RetainedReply.converse (show RetainedReply k.slot (n + 1)
      k.message sent.handed (.ok (.bool true)) t from endStep)
    simp only [Contract.message] at ran
    simp only [M.bind_apply, sent.sent, ran, result, and_self]
  | closed =>
    have ran := RetainedReply.converse (show RetainedReply k.slot (n + 1)
      k.message sent.handed (.error (.str "closed")) t from endStep)
    simp only [Contract.message] at ran
    simp only [M.bind_apply, sent.sent, ran, result, and_self]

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

abbrev Trace := Start × List Tick

def Agree (x y : Trace) := x.1 = y.1 ∧ Common x.2 y.2

def agree (x y : Trace) : Except String (PLift (Agree x y)) := do
  let some ⟨same⟩ := starts x.1 y.1 | throw "different registration"
  let ⟨ok⟩ ← common x.2 y.2
  return ⟨same, ok⟩

def Valid (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract)
    (r : Route) (xs : Trace) : Prop :=
  let w := h.world r.path
  ∃ (c : Cursor p q w d n k.registration) (sent : Handoff c) (t : State w),
    xs.1 = (point c, snapshot sent.handed) ∧
    Walk k sent.obj r.stop (n + 1) k.message sent.handed .null [] r.args xs.2 t ∧
    (r.stop = .done → Observed (c.call.resume (.bool true) t))

def runRoute (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display) (n count : Nat)
    (k : Contract) (r : Route) : Except String (Σ xs, PLift (Valid p q h d n k r xs)) := do
  let c ← root cut (h.world r.path) d n count k.registration
  let sent ← handoff c
  let ⟨xs, t, ⟨ran⟩⟩ ← walk k sent.obj r.stop (n + 1) k.message sent.handed .null [] r.args
  if done : r.stop = .done then
    let ⟨ok⟩ ← checkReplies c.call t [.returned (.bool true)]
    return ⟨((point c, snapshot sent.handed), xs), ⟨c, sent, t, rfl, ran,
      fun _ => ok (.returned (.bool true)) (by simp)⟩⟩
  else
    return ⟨((point c, snapshot sent.handed), xs), ⟨c, sent, t, rfl, ran,
      fun eq => False.elim (done eq)⟩⟩

def Covered (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract) (tree : Tree) :=
  ∃ traces : List Trace, traces.Pairwise Agree ∧
    ∀ r ∈ tree.routes, ∃ xs ∈ traces, Valid p q h d n k r xs

def check (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display) (n count : Nat)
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
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : Aliases k cells) :
    Published state.installed original.name k ∧ Published output original.name k ∧
    Covered state.installed output h state.startupDisplay n k tree ∧
    ∀ r ∈ tree.routes,
      let run := runProgram (h.world r.path) state.startupDisplay (n + 4)
      Expected r.stop (run state.installed) ∧ Expected r.stop (run output) ∧
      ∀ res, run state.installed = res ↔ run output = res := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  refine ⟨⟨pair.before, cells, resolved, same⟩, ⟨pair.after, table, right,
    perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩, all, ?_⟩
  intro r member
  obtain ⟨_, _, covered⟩ := all
  obtain ⟨_, _, c, sent, t, _, ran, done⟩ := covered r member
  obtain ⟨l, r'⟩ := ran.finish.runs sent
  have expected : Expected r.stop (result c.call t r.stop) := by
    cases stop : r.stop with
    | done => exact done stop
    | closed | pending => exact ⟨t, rfl⟩
  dsimp only
  rw [l, r']
  exact ⟨expected, expected, fun _ => Iff.rfl⟩

end EsmSplit.Approaches.Operations.ReentryTree

end

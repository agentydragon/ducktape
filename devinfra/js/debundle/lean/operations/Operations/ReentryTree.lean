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

end EsmSplit.Approaches.Operations.ReentryTree

end

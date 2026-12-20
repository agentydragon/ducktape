module

public import Operations.Exchange.Cut
public import Operations.Interactive.Call
public import Operations.Machine.DirectCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.ProtocolBranching

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

/-- The first interaction is a direct call. Its finite replies do not
change state. Further interactions run in the machine. -/
inductive Reply where
  | returned (value : Val)
  | raised (error : Val)
  deriving DecidableEq

structure Protocol where
  operation : String
  receiver : Val
  arguments : List Val
  allowed : List Reply

variable {p q : Program} {w : World} {d : Display} {n : Nat} {spec : Protocol}

def Reply.result (r : Reply) (s : State w) : Res w Val :=
  match r with
  | .returned v => .ok v s
  | .raised e => .throw e s

abbrev Site (w : World) (n : Nat) := MachineSites.Cut w n .lexical

def finish (site : Site w n) (s : State w) (r : Reply) : Res w Unit :=
  MachineSites.checkpoint (n+15) (site.resume (r.result s))

abbrev Observed (a : Res w Unit) := InteractiveCall.Ended a

structure Matches (spec : Protocol) (s : State w) (site : Site w n) : Prop where
  operation : site.callee = .host spec.operation
  receiver : spec.receiver = .undef
  arguments : [site.argument] = spec.arguments
  state : site.atCall = s

/-- Each link retains its actual lexical environments in the continuation.
Both machines must reach the same request, state and destination. -/
structure Request (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol) where
  site : Site w n
  other : Site w n
  atCall : State w
  left : Matches spec atCall site
  right : Matches spec atCall other
  result : site.result = other.result
  source : MachineSites.Reached p d site
  target : MachineSites.Reached q d other

def Request.reverse (req : Request p q w d n spec) : Request q p w d n spec :=
  ⟨req.other, req.site, req.atCall, req.right, req.left, req.result.symm, req.target, req.source⟩

def pairSites [DecidableEq w.σ] (cut : ExchangeCut.Checked p q) (spec : Protocol)
    (a b : Site w n) (left : MachineSites.Reached p d a) (right : MachineSites.Reached q d b) :
    Except String { req : Request p q w d n spec // req.site = a ∧ req.other = b } := do
  let .isTrue same := (inferInstance : Decidable
    (a.callee = .host spec.operation ∧ b.callee = .host spec.operation ∧ spec.receiver = .undef ∧
      [a.argument] = spec.arguments ∧ [b.argument] = spec.arguments ∧ a.result = b.result))
    | throw "request mismatch"
  let some ⟨state⟩ := StateMatch.state a.atCall b.atCall | throw "different call state"
  if a.atCall.region - 1 ∈ cut.left.map LinkedUnit.id ||
      b.atCall.region - 1 ∈ cut.right.map LinkedUnit.id then throw "request inside exchange"
  unless a.atCall.cellAt a.result == some ⟨none, false⟩ do throw "expected an uninitialized const"
  let ⟨x, y, receiver, arg, other, result⟩ := same
  return ⟨⟨a, b, a.atCall, ⟨x, receiver, arg, rfl⟩, ⟨y, receiver, other, state.symm⟩,
    result, left, right⟩, rfl, rfl⟩

def locate (cut : ExchangeCut.Checked p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n count : Nat) (spec : Protocol) : Except String (Request p q w d n spec) := do
  let ⟨a, left⟩ ← MachineDirectCall.locate (cut.pair.before.forWorld w d) n count
  let ⟨b, right⟩ ← MachineDirectCall.locate (cut.pair.after.forWorld w d) n count
  return (← pairSites cut spec a b left right).val

def Handles (req : Request p q w d n spec) (r : Reply) (after : State w) : Prop :=
  Machine.call (MachineSites.Kind.lexical.dispatch n) (.host spec.operation)
    spec.receiver spec.arguments req.atCall = r.result after

theorem Handles.production {req : Request p q w d n spec} {r : Reply} {after : State w}
    (handled : Handles req r after) {site : Site w n} (hit : Matches spec req.atCall site) :
    site.production = r.result after := by
  unfold Handles at handled
  rw [hit.receiver, ← hit.arguments, ← hit.operation, ← hit.state] at handled
  exact handled

theorem Handles.runs {req : Request p q w d n spec} {r : Reply} {after : State w}
    (handled : Handles req r after) :
    Machine.runProgram w d (n+15) p = finish req.site after r ∧
    Machine.runProgram w d (n+15) q = finish req.other after r := by
  rw [req.source.program, req.target.program, handled.production req.left, handled.production req.right]
  exact ⟨rfl, rfl⟩

/-- Compare the two continuations both before and after draining jobs. -/
def MatchesReply (req : Request p q w d n spec) (s : State w) (r : Reply) :=
  InteractiveCall.Matching (n+13) (req.site.resume (r.result s)) (req.other.resume (r.result s))

private theorem swapEnd {a b : Res w Unit} (h : InteractiveCall.SameEnd a b) :
    InteractiveCall.SameEnd b a :=
  ⟨h.2 ▸ h.1, h.2.symm⟩

theorem MatchesReply.symm {req : Request p q w d n spec} {s : State w} {r : Reply}
    (h : MatchesReply req s r) : MatchesReply req.reverse s r :=
  ⟨swapEnd h.1, swapEnd h.2⟩

structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol)
    extends Request p q w d n spec where
  nonempty : spec.allowed ≠ []
  complete : ∀ r ∈ spec.allowed, MatchesReply toRequest atCall r

def checkReplies [DecidableEq w.σ] (req : Request p q w d n spec) (s : State w) :
    (rs : List Reply) → Except String (PLift (∀ r ∈ rs, MatchesReply req s r))
  | [] => .ok ⟨by simp⟩
  | r :: rs => do
    let a := req.site.resume (r.result s)
    match a with
    | .fuel => throw "reply exhausted fuel"
    | .unknown _ _ => throw "unanswered reply branch"
    | .violated _ => throw "reply violated a premise"
    | _ => pure ()
    let ⟨current⟩ ← InteractiveCall.checkMatching (n+13) a (req.other.resume (r.result s))
    let ⟨tail⟩ ← checkReplies req s rs
    return ⟨by
      intro other mem
      rcases List.mem_cons.mp mem with rfl | later
      · exact current
      · exact tail other later⟩

def check [DecidableEq w.σ] (req : Request p q w d n spec) (cases : List Reply) :
    Except String (Certificate p q w d n spec) := do
  let .isTrue nonempty := (inferInstance : Decidable (spec.allowed ≠ [])) | throw "empty protocol"
  let .isTrue coverage := (inferInstance : Decidable (spec.allowed.Perm cases)) | throw "incomplete protocol"
  let ⟨done⟩ ← checkReplies req req.atCall cases
  return ⟨req, nonempty, fun r mem => done r (coverage.mem_iff.mp mem)⟩

def Certificate.reverse (cert : Certificate p q w d n spec) : Certificate q p w d n spec :=
  ⟨cert.toRequest.reverse, cert.nonempty, fun r mem => (cert.complete r mem).symm⟩

theorem Certificate.realize (cert : Certificate p q w d n spec) {r : Reply}
    (allowed : r ∈ spec.allowed) (reply : Handles cert.toRequest r cert.atCall) :
    Observed (Machine.runProgram w d (n+15) p) ∧
    Machine.runProgram w d (n+15) p = Machine.runProgram w d (n+15) q := by
  obtain ⟨left, right⟩ := reply.runs
  rw [left, right]
  exact (cert.complete r allowed).2

theorem Certificate.installed {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n spec)
    {output : Program}
    (files : state.CertifiedOutput actual output) :
    Nonempty (Certificate state.installed output w state.startupDisplay n spec) ∧
    Nonempty (Certificate output state.installed w state.startupDisplay n spec) := by
  rw [files.target]
  exact ⟨⟨cert⟩, ⟨cert.reverse⟩⟩

end EsmSplit.Approaches.Operations.ProtocolBranching

end

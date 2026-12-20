module

public import Operations.Graph.Trace
public import Operations.Machine.CallBoundary
public import EsmSplit.CoreJS.Observation.InteractionLaws
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

/-! One open direct initializer per installed schedule. Everything before
the cut (including evaluation of arguments) and after the reply runs in
the suspending machine. The protocol supplies primitive, state-preserving
replies at this one cut only. Other calls use the fixed world. -/

namespace EsmSplit.Approaches.Operations.InteractiveCall

open CoreJS CoreJS.Interaction CoreJS.LinkedBehavior

structure Request where
  callee : Val
  receiver : Val
  args : List Val
  deriving DecidableEq

abbrev Answer := Except Primitive Primitive

structure Protocol where
  operation : String
  answers : List Answer

def Protocol.contract (p : Protocol) : Contract Request Answer Unit where
  admits := fun e r => e.callee = .host p.operation ∧ r ∈ p.answers
  resultRoots := fun _ => []

variable {w : World} {d : Display} {n : Nat} {p q : Program} {spec : Protocol}

/-- The proof field pins the continuation *and* the pre-reply store to
the actual linked execution, not just a matching request label. -/
structure Cut (p : Program) (w : World) (d : Display) (n : Nat) where
  reached : MachineCallBoundary.Cut p w d n

abbrev Cut.call (a : Cut p w d n) := a.reached.request
abbrev Cut.state (a : Cut p w d n) := a.call.state

def Cut.request (a : Cut p w d n) : Request := ⟨a.call.callee, .undef, a.call.args⟩

def answer (r : Answer) : M w Val :=
  match r with
  | .ok v => pure v.val
  | .error v => throwVal v.val

def Cut.finish (a : Cut p w d n) (r : Answer) : Res w Unit :=
  a.reached.resume (answer r)

/-- Nothing is precomputed or recorded in a cursor. A present answer
runs the continuation (or propagates the throw). -/
def Cut.step (a : Cut p w d n) : Option Answer → Step w (Option Answer) Request Answer Unit
  | none => .ask a.request (a.call.callee :: .undef :: a.call.args) a.state (fun r => some (some r))
  | some r => .finish (a.finish r)

def Ended : Res w Unit → Prop
  | .ok () _ => True
  | .throw v _ => v.engineError = false
  | _ => False

def SameEnd (a b : Res w Unit) := Ended a ∧ a = b

def checkEnded : (a : Res w Unit) → Except String (PLift (Ended a))
  | .ok () _ => .ok ⟨True.intro⟩
  | .throw v _ => do
    let .isTrue user := (inferInstance : Decidable (v.engineError = false))
      | throw "opaque diagnostic"
    return ⟨user⟩
  | _ => .error "incomplete or different endings"

def checkEnd [DecidableEq w.σ] (a b : Res w Unit) : Except String (PLift (SameEnd a b)) :=
  match a, b with
  | .ok () s, .ok () t => do
    let some ⟨same⟩ := StateMatch.state s t | throw "normal state changed"
    return ⟨True.intro, by rw [same]⟩
  | .throw v s, .throw u t => do
    let ⟨user⟩ ← checkEnded (.throw v s)
    let .isTrue value := (inferInstance : Decidable (v = u)) | throw "exception changed"
    let some ⟨same⟩ := StateMatch.state s t | throw "throw state changed"
    return ⟨user, by rw [value, same]⟩
  | _, _ => .error "incomplete or different endings"

/-- Synchronous effects must agree even if later jobs overwrite them.
A successful return additionally requires completion of the job drain. -/
def Matching (n : Nat) (a b : Res w Unit) : Prop :=
  SameEnd a b ∧ SameEnd (MachineSites.checkpoint (n+2) a) (MachineSites.checkpoint (n+2) b)

def checkMatching [DecidableEq w.σ] (n : Nat) (left right : Res w Unit) :
    Except String (PLift (Matching n left right)) := do
  let ⟨now⟩ ← checkEnd left right
  -- The queues and all their inputs are equal. Run the drain once;
  -- even identical fuel stops and engine diagnostics must be rejected.
  let ⟨done⟩ ← checkEnded (MachineSites.checkpoint (n+2) left)
  return ⟨now, done, congrArg (MachineSites.checkpoint (n+2)) now.2⟩

def checkAnswers {P : Answer → Prop} (one : (r : Answer) → Except String (PLift (P r))) :
    (rs : List Answer) → Except String (PLift (∀ r ∈ rs, P r))
  | [] => .ok ⟨by simp⟩
  | r :: rs => do
    let ⟨checked⟩ ← one r
    let ⟨later⟩ ← checkAnswers one rs
    return ⟨fun _ h => (List.mem_cons.mp h).elim (fun eq => eq.symm ▸ checked) (later _)⟩

/-- Match a complete request, not just its operation. The full state
includes closures, retained host identities and jobs queued so far. -/
structure AtRequest (spec : Protocol) (a b : Request) (s t : State w) : Prop where
  same : a = b
  host : a.callee = .host spec.operation
  state : s = t
  live : ∃ r, r ∈ spec.answers

def checkRequest [DecidableEq w.σ] (spec : Protocol) (a b : Request) (s t : State w) :
    Except String (PLift (AtRequest spec a b s t)) := do
  let .isTrue same := (inferInstance : Decidable (a = b)) | throw "request changed"
  let .isTrue host := (inferInstance : Decidable (a.callee = .host spec.operation))
    | throw "unexpected callee"
  let some ⟨state⟩ := StateMatch.state s t | throw "state at request changed"
  match live : spec.answers with
  | [] => throw "empty protocol"
  | r :: _ => return ⟨same, host, state, ⟨r, by rw [live]; simp⟩⟩

structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat) (spec : Protocol) where
  source : Cut p w d n
  target : Cut q w d n
  request : source.request = target.request
  host : source.call.callee = .host spec.operation
  state : source.state = target.state
  live : ∃ r, r ∈ spec.answers
  complete : ∀ r ∈ spec.answers, Matching n (source.finish r) (target.finish r)

/-- Check the protocol's entire domain. There is no separate list of
selected paths or recorded choices. -/
def checkLinked (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display) (n i j : Nat)
    (spec : Protocol) : Except String (Certificate p q w d n spec) := do
  let a : Cut p w d n := ⟨← MachineCallBoundary.findCall (pair.before.forWorld w d) n i⟩
  let b : Cut q w d n := ⟨← MachineCallBoundary.findCall (pair.after.forWorld w d) n j⟩
  let ⟨req⟩ ← checkRequest spec a.request b.request a.state b.state
  let ⟨complete⟩ ← checkAnswers (P := fun r => Matching n (a.finish r) (b.finish r))
    (fun r => checkMatching n (a.finish r) (b.finish r)) spec.answers
  return ⟨a, b, req.same, req.host, req.state, req.live, complete⟩

def check (p q : Program) (w : World) [DecidableEq w.σ] (d : Display) (n i j : Nat)
    (spec : Protocol) : Except String (Certificate p q w d n spec) := do
  checkLinked (← checkProbePair p q) w d n i j spec

theorem Certificate.equivalent (cert : Certificate p q w d n spec) :
    Equivalent spec.contract cert.source.step cert.target.step none none := by
  have same := cert.request
  simp only [Cut.request, Request.mk.injEq] at same
  apply Equivalent.ask (e := cert.source.request) (roots := cert.source.call.callee :: .undef ::
    cert.source.call.args) (s := cert.source.state) (t := cert.target.state)
    (f := fun r => some (some r)) (g := fun r => some (some r)) rfl
    (by simp only [Cut.step, cert.request, same.1, same.2.2]) (.of_eq cert.state)
  · obtain ⟨r, hr⟩ := cert.live
    exact ⟨r, cert.host, hr⟩
  · intro r hr
    refine ⟨some r, some r, rfl, rfl, Equivalent.of_layer ?_⟩
    obtain ⟨ended, equal⟩ := (cert.complete r hr.2).1
    rw [Cut.step, Cut.step, ← equal]
    generalize cert.source.finish r = result at ended ⊢
    cases result <;> simp only [Ended] at ended
    · exact .ok (.refl _ _)
    · exact .raised ended (.refl _ _)
    all_goals contradiction

/-- Argument evaluation may leave different dispatch budgets. Check the
same source request at both bounds. The matched request and store then
determine the target reply, including any effects. -/
theorem Certificate.realize (cert : Certificate p q w d n spec) {r : Answer}
    (allowed : r ∈ spec.answers)
    (reply : ∀ k ∈ [cert.source.call.spare, cert.target.call.spare],
      Machine.call (k+3) cert.source.call.callee .undef cert.source.call.args cert.source.state =
        answer r cert.source.state) :
    SameEnd (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q) := by
  have same := cert.request
  simp only [Cut.request, Request.mk.injEq] at same
  have first := reply cert.source.call.spare (by simp)
  have other := reply cert.target.call.spare (by simp)
  rw [same.1, same.2.2, cert.state] at other
  rw [cert.source.reached.program, cert.target.reached.program]
  have good := (cert.complete r allowed).2
  simp only [Cut.finish, MachineCallBoundary.Cut.resume, MachineCallBoundary.Segment.resume,
    MachineCallBoundary.Cut.request, MachineCallBoundary.Request.dispatch, M.bind_apply,
    Cut.state, Cut.call] at first other good ⊢
  rw [first, other]
  exact good

/-- A concrete handler must preserve the captured state, even on a throw. -/
def checkReply [DecidableEq w.σ] (actual expected : Res w Val) :
    Except String (PLift (actual = expected)) :=
  match actual, expected with
  | .ok v s, .ok u t => do
    let .isTrue value := (inferInstance : Decidable (v = u)) | throw "reply value changed"
    let some ⟨same⟩ := StateMatch.state s t | throw "reply changed state"
    return ⟨by rw [value, same]⟩
  | .throw v s, .throw u t => do
    let .isTrue value := (inferInstance : Decidable (v = u)) | throw "reply exception changed"
    let some ⟨same⟩ := StateMatch.state s t | throw "reply changed state"
    return ⟨by rw [value, same]⟩
  | _, _ => .error "handler did not give the expected reply"

def Certificate.checkRealization [DecidableEq w.σ] (cert : Certificate p q w d n spec)
    (r : Answer) (allowed : r ∈ spec.answers) :
    Except String (PLift (SameEnd (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q))) := do
  let dispatch := fun k => Machine.call (k+3) cert.source.call.callee .undef cert.source.call.args cert.source.state
  let expected := answer r cert.source.state
  let ⟨first⟩ ← checkReply (dispatch cert.source.call.spare) expected
  let ⟨other⟩ ← checkReply (dispatch cert.target.call.spare) expected
  return ⟨cert.realize allowed (by
    intro k hk
    simp only [List.mem_cons, List.not_mem_nil, or_false] at hk
    rcases hk with rfl | rfl
    · exact first
    · exact other)⟩

theorem Certificate.installed {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n spec)
    {output : Program}
    (files : state.CertifiedOutput actual output) :
    ∃ a : Cut state.installed w state.startupDisplay n, ∃ b : Cut output w state.startupDisplay n,
      Equivalent spec.contract a.step b.step none none ∧ Equivalent spec.contract b.step a.step none none := by
  rw [files.target]
  exact ⟨cert.source, cert.target, cert.equivalent, cert.equivalent.symm⟩

end EsmSplit.Approaches.Operations.InteractiveCall

end

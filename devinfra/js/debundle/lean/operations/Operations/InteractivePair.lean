module

public import Operations.InteractiveCall
public import Operations.MachineCallBoundary

@[expose] public section

/-! Two open direct initializers. The first reply determines the second
request and store. A host throw ends that branch before the next request.
A missing cut after a return is a failed check, even on both sides. -/

namespace EsmSplit.Approaches.Operations.InteractiveCall.Two

open CoreJS CoreJS.Interaction CoreJS.LinkedBehavior

structure Plan where
  first : Protocol
  second : Protocol

inductive Event where
  | first (request : Request)
  | second (request : Request)

def Plan.contract (plan : Plan) : Contract Event Answer Unit where
  admits
    | .first req => plan.first.contract.admits req
    | .second req => plan.second.contract.admits req
  resultRoots := fun _ => []

variable {p q : Program} {w : World} {d : Display} {n : Nat} {plan : Plan}

structure Start (p : Program) (w : World) (d : Display) (n : Nat) where
  cut : Cut p w d n
  gap : Nat

structure Pending (w : World) (n : Nat) where
  units : List LinkedUnit
  start : State w
  segment : MachineCallBoundary.Segment n units start

abbrev Pending.call (s : Pending w n) := s.segment.request
def Pending.request (s : Pending w n) : Request := ⟨s.call.callee, .undef, s.call.args⟩
def Pending.finish (s : Pending w n) (r : Answer) := s.segment.resume (answer r)

inductive Cursor (w : World) (n : Nat) where
  | initial
  | waiting (site : Pending w n)
  | done (result : Res w Unit)

def Start.advance (a : Start p w d n) (r : Answer) : Except String (Cursor w n) := do
  match r with
  | .error e => return .done (a.cut.finish (.error e))
  | .ok v =>
    let step ← a.cut.reached.segment.next (answer (.ok v)) a.gap
    return .waiting ⟨_, _, step.later⟩

def requestRoots (r : Request) := r.callee :: r.receiver :: r.args

def Start.step (a : Start p w d n) : Cursor w n → Step w (Cursor w n) Event Answer Unit
  | .initial => .ask (.first a.cut.request) (requestRoots a.cut.request) a.cut.state
      (fun r => (a.advance r).toOption)
  | .waiting s => .ask (.second s.request) (requestRoots s.request) s.call.state
      (fun r => some (.done (s.finish r)))
  | .done result => .finish result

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

/-- Synchronous and drained outcomes must agree for every reachable leaf. -/
inductive Related (spec : Protocol) : Cursor w n → Cursor w n → Prop where
  | done {a b : Res w Unit} (same : Matching n a b) : Related spec (.done a) (.done b)
  | waiting {a b : Pending w n}
      (req : AtRequest spec a.request b.request a.call.state b.call.state)
      (complete : ∀ r ∈ spec.answers, Matching n (a.finish r) (b.finish r)) :
      Related spec (.waiting a) (.waiting b)

def checkRelated [DecidableEq w.σ] (spec : Protocol) (x y : Cursor w n) :
    Except String (PLift (Related spec x y)) :=
  match x, y with
  | .done a, .done b => do
    let ⟨same⟩ ← checkMatching n a b
    return ⟨.done same⟩
  | .waiting a, .waiting b => do
    let ⟨req⟩ ← checkRequest spec a.request b.request a.call.state b.call.state
    let ⟨complete⟩ ← checkAnswers (P := fun r => Matching n (a.finish r) (b.finish r))
      (fun r => checkMatching n (a.finish r) (b.finish r)) spec.answers
    return ⟨.waiting req complete⟩
  | _, _ => .error "different continuation after first reply"

def Covered (spec : Protocol) (a : Start p w d n) (b : Start q w d n) (r : Answer) :=
  ∃ x y, a.advance r = .ok x ∧ b.advance r = .ok y ∧ Related spec x y

def checkBranch [DecidableEq w.σ] (spec : Protocol) (a : Start p w d n) (b : Start q w d n)
    (r : Answer) : Except String (PLift (Covered spec a b r)) :=
  match left : a.advance r, right : b.advance r with
  | .ok x, .ok y => do
    let ⟨same⟩ ← checkRelated spec x y
    return ⟨x, y, left, right, same⟩
  | .error reason, _ | _, .error reason => .error reason

structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat) (plan : Plan) where
  source : Start p w d n
  target : Start q w d n
  initial : AtRequest plan.first source.cut.request target.cut.request source.cut.state target.cut.state
  complete : ∀ r ∈ plan.first.answers, Covered plan.second source target r

/-- The two linked schedules can have different prefix and gap lengths. -/
def checkLinked (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n : Nat) (left right : Nat × Nat) (plan : Plan) :
    Except String (Certificate p q w d n plan) := do
  let a : Start p w d n :=
    ⟨⟨← MachineCallBoundary.findCall (pair.before.forWorld w d) n left.1⟩, left.2⟩
  let b : Start q w d n :=
    ⟨⟨← MachineCallBoundary.findCall (pair.after.forWorld w d) n right.1⟩, right.2⟩
  let ⟨initial⟩ ← checkRequest plan.first a.cut.request b.cut.request a.cut.state b.cut.state
  let ⟨complete⟩ ← checkAnswers (checkBranch plan.second a b) plan.first.answers
  return ⟨a, b, initial, complete⟩

theorem done_equivalent (plan : Plan) (a : Start p w d n) (b : Start q w d n)
    {s t : Res w Unit} (same : SameEnd s t) :
    Equivalent plan.contract a.step b.step (.done s) (.done t) := by
  obtain ⟨ended, rfl⟩ := same
  apply Equivalent.of_layer
  cases s <;> simp only [Start.step, Ended] at ended ⊢
  · exact .ok (.refl _ _)
  · exact .raised ended (.refl _ _)
  all_goals contradiction

theorem Related.equivalent (plan : Plan) (a : Start p w d n) (b : Start q w d n)
    {x y : Cursor w n} (same : Related plan.second x y) :
    Equivalent plan.contract a.step b.step x y := by
  cases same with
  | done agreed => exact done_equivalent plan a b agreed.1
  | @waiting s t req complete =>
    apply Equivalent.ask (e := .second s.request) (roots := requestRoots s.request)
      (s := s.call.state) (t := t.call.state)
      (f := fun r => some (.done (s.finish r))) (g := fun r => some (.done (t.finish r)))
      rfl (by simp only [Start.step, req.same]) (.of_eq req.state)
    · obtain ⟨r, hr⟩ := req.live
      exact ⟨r, req.host, hr⟩
    · intro r hr
      change s.request.callee = .host plan.second.operation ∧ r ∈ plan.second.answers at hr
      exact ⟨_, _, rfl, rfl, done_equivalent plan a b (complete r hr.2).1⟩

theorem Certificate.equivalent (cert : Certificate p q w d n plan) :
    Equivalent plan.contract cert.source.step cert.target.step .initial .initial := by
  apply Equivalent.ask (e := .first cert.source.cut.request)
    (roots := requestRoots cert.source.cut.request)
    (s := cert.source.cut.state) (t := cert.target.cut.state)
    (f := fun r => (cert.source.advance r).toOption)
    (g := fun r => (cert.target.advance r).toOption)
    rfl (by simp only [Start.step, cert.initial.same]) (.of_eq cert.initial.state)
  · obtain ⟨r, hr⟩ := cert.initial.live
    exact ⟨r, cert.initial.host, hr⟩
  · intro r hr
    change cert.source.cut.request.callee = .host plan.first.operation ∧ r ∈ plan.first.answers at hr
    obtain ⟨x, y, left, right, same⟩ := cert.complete r hr.2
    exact ⟨x, y, by rw [left]; rfl, by rw [right]; rfl, same.equivalent plan _ _⟩

theorem Certificate.installed {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n plan)
    {output : Program} (files : state.CertifiedOutput actual output) :
    ∃ a : Start state.installed w state.startupDisplay n, ∃ b : Start output w state.startupDisplay n,
      Equivalent plan.contract a.step b.step .initial .initial ∧
      Equivalent plan.contract b.step a.step .initial .initial := by
  rw [files.target]
  exact ⟨cert.source, cert.target, cert.equivalent, cert.equivalent.symm⟩

end EsmSplit.Approaches.Operations.InteractiveCall.Two

end

module

public import Operations.Interactive.Call
public import Operations.Machine.CallBoundary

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

/-- The handler must give the proposed answer and leave the captured
state unchanged, even when the answer is a throw. -/
def Answers (call : MachineCallBoundary.Request w) (r : Answer) : Prop :=
  call.dispatch call.state = answer r call.state

theorem resume_answer {units} {start : State w} (s : MachineCallBoundary.Segment n units start)
    {r : Answer} (ok : Answers s.request r) :
    s.resume s.request.dispatch = s.resume (answer r) := by
  unfold Answers at ok
  simp only [MachineCallBoundary.Segment.resume, M.bind_apply, ok]

/-- The outcome after the first reply is either already final, or the
actual machine still has to dispatch at the second cut. -/
def Cursor.continues (result : Res w Unit) : Cursor w n → Prop
  | .initial => False
  | .done t => result = t
  | .waiting b => result = b.segment.resume b.call.dispatch

theorem Start.continues (a : Start p w d n) {r : Answer} {x : Cursor w n}
    (reached : a.advance r = .ok x) : x.continues (a.cut.finish r) := by
  cases r with
  | error e =>
    change (Except.ok (.done (a.cut.finish (.error e))) : Except String (Cursor w n)) = Except.ok x at reached
    cases Except.ok.inj reached
    rfl
  | ok v =>
    unfold Start.advance at reached
    cases found : a.cut.reached.segment.next (answer (.ok v)) a.gap with
    | error why =>
      simp [found, bind, Except.bind] at reached
    | ok next =>
      simp [found, bind, Except.bind, pure, Except.pure] at reached
      subst x
      exact next.run

/-- No second answer is permitted on a first throw. A normal return
requires exactly one admitted answer at the computed request. -/
abbrev Reply (spec : Protocol) := {r : Answer // r ∈ spec.answers}

def Cursor.handles {spec : Protocol} (r : Option (Reply spec)) : Cursor w n → Prop
  | .initial => False
  | .done _ => r = none
  | .waiting s => match r with
    | none => False
    | some v => Answers s.call v.val

theorem Related.realize {spec : Protocol} {x y : Cursor w n} (rel : Related spec x y)
    {s t : Res w Unit} (a : x.continues s) (b : y.continues t)
    (r : Option (Reply spec)) (left : x.handles r) (right : y.handles r) :
    Matching n s t := by
  cases rel with
  | done same =>
    simp only [Cursor.continues] at a b
    rw [a, b]
    exact same
  | @waiting l k _ complete =>
    simp only [Cursor.continues] at a b
    cases r with
    | none => exact False.elim left
    | some v =>
      rw [a, b]
      simp only [Pending.call]
      rw [resume_answer l.segment (r := v.val) left, resume_answer k.segment (r := v.val) right]
      exact complete v.val v.property

/-- Each handler runs at the budget left by its own operand evaluation.
The branch certificate supplies both synchronous and post-drain equality. -/
theorem Certificate.realize (cert : Certificate p q w d n plan)
    (first : Reply plan.first) (second : Option (Reply plan.second))
    (source : Answers cert.source.cut.call first.val)
    (target : Answers cert.target.cut.call first.val)
    {x y : Cursor w n} (a : cert.source.advance first.val = .ok x)
    (b : cert.target.advance first.val = .ok y)
    (left : x.handles second) (right : y.handles second) :
    SameEnd (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q) := by
  obtain ⟨u, v, ha, hb, rel⟩ := cert.complete first.val first.property
  rw [a] at ha
  rw [b] at hb
  cases Except.ok.inj ha
  cases Except.ok.inj hb
  have matched := rel.realize (cert.source.continues a) (cert.target.continues b) second left right
  rw [cert.source.cut.reached.program, cert.target.cut.reached.program]
  simp only [MachineCallBoundary.Cut.resume, MachineCallBoundary.Cut.request]
  rw [resume_answer cert.source.cut.reached.segment source,
    resume_answer cert.target.cut.reached.segment target]
  exact matched.2

def checkHandles [DecidableEq w.σ] {spec : Protocol} (r : Option (Reply spec)) (x : Cursor w n) :
    Except String (PLift (x.handles r)) :=
  match x, r with
  | .done _, none => .ok ⟨rfl⟩
  | .done _, some _ => .error "extra reply after first throw"
  | .waiting _, none => .error "missing second reply"
  | .waiting s, some v =>
    checkReply (s.call.dispatch s.call.state) (answer v.val s.call.state)
  | .initial, _ => .error "first request still pending"

/-- Retain the actual handler replies as well as the final outcome.
The reply at the second request is checked in the continuation reached
from this particular first reply. -/
def Start.serves (a : Start p w d n) (first : Answer) {spec : Protocol}
    (second : Option (Reply spec)) : Prop :=
  Answers a.cut.call first ∧ ∃ x, a.advance first = .ok x ∧ x.handles second

def Start.checkReplies [DecidableEq w.σ] (a : Start p w d n) (first : Answer)
    {spec : Protocol} (second : Option (Reply spec)) :
    Except String (PLift (a.serves first second)) := do
  let call := a.cut.call
  let ⟨initial⟩ ← checkReply (call.dispatch call.state) (answer first call.state)
  match reached : a.advance first with
  | .ok x =>
    let ⟨later⟩ ← checkHandles second x
    return ⟨initial, x, reached, later⟩
  | .error reason => throw reason

theorem Certificate.runs (cert : Certificate p q w d n plan)
    (first : Reply plan.first) (second : Option (Reply plan.second))
    (a : cert.source.serves first.val second) (b : cert.target.serves first.val second) :
    SameEnd (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q) := by
  obtain ⟨source, _, left, l⟩ := a
  obtain ⟨target, _, right, r⟩ := b
  exact cert.realize first second source target left right l r

def Certificate.checkRealization [DecidableEq w.σ] (cert : Certificate p q w d n plan)
    (first : Reply plan.first) (second : Option (Reply plan.second)) :
    Except String (PLift (SameEnd (Machine.runProgram w d (n+2) p) (Machine.runProgram w d (n+2) q))) := do
  let ⟨a⟩ ← cert.source.checkReplies first.val second
  let ⟨b⟩ ← cert.target.checkReplies first.val second
  return ⟨cert.runs first second a b⟩

theorem Certificate.installed {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n plan)
    {output : Program} (files : state.CertifiedOutput actual output) :
    ∃ a : Start state.installed w state.startupDisplay n, ∃ b : Start output w state.startupDisplay n,
      Equivalent plan.contract a.step b.step .initial .initial ∧
      Equivalent plan.contract b.step a.step .initial .initial := by
  rw [files.target]
  exact ⟨cert.source, cert.target, cert.equivalent, cert.equivalent.symm⟩

/-- The independently reinstalled output serves the checked replies
at the same sites used for the all-branches equivalence. The machine
conclusion keeps the chosen world, display and statement budget. -/
theorem Certificate.installedRuns {state : GraphState} {actual : Except String Program}
    (cert : Certificate state.installed state.layout.installed w state.startupDisplay n plan)
    {output : Program} (files : state.CertifiedOutput actual output)
    (first : Reply plan.first) (second : Option (Reply plan.second))
    (a : cert.source.serves first.val second) (b : cert.target.serves first.val second) :
    SameEnd (Machine.runProgram w state.startupDisplay (n+2) state.installed)
      (Machine.runProgram w state.startupDisplay (n+2) output) ∧
    ∃ target : Start output w state.startupDisplay n,
      target.serves first.val second ∧
      Equivalent plan.contract cert.source.step target.step .initial .initial ∧
      Equivalent plan.contract target.step cert.source.step .initial .initial := by
  rw [files.target]
  exact ⟨cert.runs first second a b, cert.target, b, cert.equivalent, cert.equivalent.symm⟩

end EsmSplit.Approaches.Operations.InteractiveCall.Two

end

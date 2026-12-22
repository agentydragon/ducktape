module

public import Operations.Callback.Binding
public import Operations.Graph.Trace
public import Operations.Machine.DirectCall
public import EsmSplit.CoreJS.Observation.Interaction
public import EsmSplit.CoreJS.Request.CheckpointCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackSimulation

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CallbackDelivery

/-- The host chooses a response *after* seeing the current message. The
callback receiver and arguments are primitive; its address comes only from
the previously handed slot. -/
inductive Response where
  | call (receiver : Primitive) (args : List Primitive)
  | done (value : Primitive)
  | raise (error : Primitive)
  deriving DecidableEq

structure Event where
  operation : String
  message : Told
  value : Val

abbrev Choices := Event → List Response

def contract (k : BindingSpec) (choices : Choices) : Interaction.Contract Event Response Unit where
  admits e r := r ∈ choices e
  resultRoots _ := []
  publicRoots := [.obj k.callback]

/-- The plan names the next direct initializers and how many ordinary
units intervene. It supplies no evaluator states, continuations or replies. -/
abbrev Plan := List (Nat × String)

structure Pending (w : World) (n : Nat) where
  site : MachineSites.Cut w n .lexical
  op : String
  msg : Told
  state : State w
  plan : Plan
  remaining : Nat

inductive Turn (w : World) (n : Nat) where
  | ask (pending : Pending w n)
  | finish (result : Res w Unit)

variable {w : World} {p q : Program} {d : Display} {n : Nat}
  {k : BindingSpec} {choices : Choices}

def start (site : MachineSites.Cut w n .lexical) (op : String) (slot : Nat)
    (handed : State w) (plan : Plan) : Turn w n :=
  .ask ⟨site, op, .host op (.prim .undef) [.handle slot] false, handed, plan, n + 4⟩

/-- Resume the pending initialization and run intervening units on the machine.
Every later call resolves both operands in the state reached by that prefix. -/
def advance (k : BindingSpec) (n : Nat) (a : Pending w n) (v : Val) : Option (Turn w n) := do
  match a.plan with
  | [] => return .finish (a.site.resume (.ok v a.state))
  | (skip, op) :: further =>
    let .ok next := MachineSites.locate n skip a.site.rest (a.site.after v a.state) .lexical | none
    let site := next.cut
    if site.callee = .host op ∧ site.argument = .obj k.callback ∧ hostFallback site.atCall op k.callback then
      let .ok (.handle slot) handed := toW (.obj k.callback) site.atCall | none
      if slot = k.slot then return start site op slot handed further
      else none
    else none

def resume (k : BindingSpec) (n : Nat) (a : Pending w n) (r : Response) : Option (Turn w n) := do
  let fuel + 1 := a.remaining | none
  match r with
  | .raise e => return .finish (.throw e.val a.state)
  | .done v => advance k n a v.val
  | .call receiver args =>
    let .ok msg s := reportedCall (Machine.call fuel) (fun f => Machine.construct fuel f f) hostCode []
        (.handle k.slot) (.prim receiver) (args.map WVal.prim) a.state | none
    return .ask { a with msg, state := s, remaining := fuel }

/-- The closure roots the captured cell even at a throw. The message can
also name a newly handed result, so expose the whole handed table. -/
def step (k : BindingSpec) (obj : Obj) (n : Nat) :
    Turn w n → Interaction.Step w (Turn w n) Event Response Unit
  | .finish r => .finish r
  | .ask a =>
    let s := a.state
    let refused := Interaction.Step.finish (W := w) (Cursor := Turn w n) (Event := Event)
      (Reply := Response) (α := Unit) (.unknown (.model "lost callback binding") s)
    match k.retainedValue obj s with
    | .ok ⟨value, _⟩ =>
      .ask ⟨a.op, a.msg, value⟩ (.undef :: value :: s.world.handed.toList.map Val.obj) s (resume k n a)
    | .error _ => refused

def every {P : Response → Type} (check : (r : Response) → Except String (P r)) :
    (xs : List Response) → Except String ((r : Response) → r ∈ xs → P r)
  | [] => pure fun _ h => False.elim (List.not_mem_nil h)
  | r :: rs => do
    let head ← check r
    let tail ← every check rs
    return fun a mem => if h : a = r then h ▸ head else tail a ((List.mem_cons.mp mem).resolve_left h)

abbrev Valid (k : BindingSpec) (choices : Choices) (o : Obj) (n : Nat) (x : Turn w n) :=
  Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x

/-- Additional obligations at a reached cursor. A request may use the
postcondition of every admitted successor, without resuming it again. -/
structure Checks (k : BindingSpec) (choices : Choices) (o : Obj) (n : Nat)
    {C : Type} (P : C → Turn w n → Type) where
  normal : ∀ (c : C) {x s}, step k o n x = .finish (.ok () s) → Valid k choices o n x → Except String (P c x)
  raised : ∀ (c : C) {x v s}, step k o n x = .finish (.throw v s) → v.engineError = false →
    Valid k choices o n x → Except String (P c x)
  ask : ∀ (c : C) {x e roots s f}, step k o n x = .ask e roots s f →
    Except String (Σ child : C, ((r : Response) → r ∈ choices e → (y : Turn w n) × {v : P child y // f r = some y}) → P c x)

/-- Check the interaction and the client's postcondition in the same walk.
Depth bounds the search. The proof covers every admitted response. -/
def certifyWith {o : Obj} {C : Type} {P : C → Turn w n → Type} (checks : Checks k choices o n P) :
    Nat → (c : C) → (x : Turn w n) → Except String {v : P c x // Valid k choices o n x}
  | 0, _, _ => .error "uncovered interaction"
  | depth + 1, c, x => do
    match hit : step k o n x with
    | .finish (.ok () s) =>
      have valid : Valid k choices o n x := by
        apply Interaction.Equivalent.of_layer; rw [hit]; exact .ok (.refl _ _)
      return ⟨← checks.normal c hit valid, valid⟩
    | .finish (.throw v s) =>
      let .isTrue user := (inferInstance : Decidable (v.engineError = false)) | throw "engine error"
      have valid : Valid k choices o n x := by
        apply Interaction.Equivalent.of_layer; rw [hit]; exact .raised user (.refl _ _)
      return ⟨← checks.raised c hit user valid, valid⟩
    | .finish _ => throw "unobserved exit"
    | .ask e roots s f =>
      let ⟨live⟩ ← (show Except String (PLift (∃ a, a ∈ choices e)) from
        match choices e with
        | [] => .error "missing response"
        | a :: _ => .ok ⟨a, by simp⟩)
      let ⟨child, here⟩ ← checks.ask c hit
      let all ← every (P := fun r => (y : Turn w n) × {v : P child y // f r = some y ∧ Valid k choices o n y}) (fun r => do
          match next : f r with
          | none => throw "unavailable response"
          | some y =>
            let ⟨out, ok⟩ ← certifyWith checks depth child y
            return ⟨y, out, next, ok⟩) (choices e)
      return ⟨here fun r mem => let ⟨y, out, found, _⟩ := all r mem; ⟨y, out, found⟩, by
        refine Interaction.Equivalent.ask hit hit (.refl _ _) live ?_
        intro r mem
        obtain ⟨y, _, found, valid⟩ := all r mem
        exact ⟨y, y, found, found, valid⟩⟩

def certify (k : BindingSpec) (choices : Choices) (o : Obj) (n depth : Nat) (x : Turn w n) :
    Except String (PLift (Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x)) := do
  let checks : Checks k choices o n (fun (_ : Unit) (_ : Turn w n) => Unit) := {
    normal := fun _ {_ _} _ _ => pure ()
    raised := fun _ {_ _ _} _ _ _ => pure ()
    ask := fun _ {_ _ _ _ _} _ => pure ⟨(), fun _ => ()⟩
  }
  let ⟨_, valid⟩ ← certifyWith checks depth () x
  return ⟨valid⟩

/-- The handoff preserves the canonical slot and the actual captured cell. -/
def Reached (p : Program) (d : Display) (n : Nat) (op : String) (k : BindingSpec) (plan : Plan)
    (o : Obj) (x : Turn w n) : Prop :=
  ∃ (site : MachineSites.Cut w n .lexical) (handed : State w),
    MachineDirectCall.Reached p d site ∧
    site.callee = .host op ∧ site.argument = .obj k.callback ∧ hostFallback site.atCall op k.callback ∧
    toW (.obj k.callback) site.atCall = .ok (.handle k.slot) handed ∧
    CallbackHandle.Holds handed k.slot k.callback o ∧ k.captures o ∧
    x = start site op k.slot handed plan

/-- Plug in the actual host, stopping just before the job drain. -/
def close (n : Nat) : Turn w n → Res w Unit
  | .finish r => r
  | .ask a => a.site.resume (Machine.converse a.remaining hostCode [] a.msg a.state)

theorem Reached.before {op : String} {plan : Plan} {o : Obj} {x : Turn w n}
    (opened : Reached p d n op k plan o x) :
    beforeJobs w d (n + 15) p = close n x := by
  obtain ⟨site, handed, hit, callee, arg, route, sent, _, _, rfl⟩ := opened
  rw [hit.before, MachineDirectCall.dispatch callee arg route sent]
  rfl

theorem Reached.runProgram {op : String} {plan : Plan} {o : Obj} {x : Turn w n}
    (opened : Reached p d n op k plan o x) :
    Machine.runProgram w d (n + 15) p = MachineSites.checkpoint (n + 15) (close n x) := by
  rw [MachineCheckpoint.finish, opened.before]
  rfl

theorem advance_close {a : Pending w n} {v : Val} {x : Turn w n}
    (advanced : advance k n a v = some x) :
    a.site.resume (.ok v a.state) = close n x := by
  unfold advance at advanced
  split at advanced
  · cases advanced
    rfl
  next skip op further plan =>
    split at advanced <;> try contradiction
    next found located =>
      dsimp only at advanced
      split at advanced <;> try contradiction
      next valid =>
        split at advanced <;> try contradiction
        next slot handed sent =>
          split at advanced <;> try contradiction
          cases advanced
          change Machine.runUnits (n + 15) a.site.rest (a.site.after v a.state) = _
          rw [found.run, MachineDirectCall.dispatch valid.1 valid.2.1 valid.2.2 sent]
          rfl

def Response.request (k : BindingSpec) : Response → CoreJS.Request
  | .call r args => .call (.handle k.slot) (.prim r) (args.map WVal.prim)
  | .done v => .done (.prim v)
  | .raise e => .throw (.prim e)

/-- For a matching state-preserving host decision, closing before or
after one response has exactly the same production behavior. -/
theorem resume_close {a : Pending w n} {r : Response} {x : Turn w n}
    (answer : talk a.msg a.state = .ok (r.request k) a.state)
    (next : resume k n a r = some x) :
    close n (.ask a) = close n x := by
  cases fuel : a.remaining with
  | zero => simp [resume, fuel] at next
  | succ j =>
    cases r with
    | done v =>
      simp only [resume, fuel] at next
      rw [← advance_close next]
      simp only [close, fuel, Machine.converse, conversationStep, M.bind_apply, answer, Response.request]
      rfl
    | raise e =>
      simp only [resume, fuel] at next
      cases next
      simp only [close, fuel, Machine.converse, conversationStep, M.bind_apply, answer, Response.request]
      rfl
    | call receiver args =>
      simp only [resume, fuel] at next
      split at next <;> try contradiction
      next msg s reported =>
        cases next
        simp only [close, fuel, Machine.converse, conversationStep, M.bind_apply, answer, Response.request]
        unfold reportedCall at reported
        rw [M.bind_apply] at reported
        split at reported <;> try contradiction
        simp_all [M.bind_apply]

def Covered (p q : Program) (w : World) (d : Display) (n : Nat) (op : String)
    (k : BindingSpec) (choices : Choices) (plan : Plan) : Prop :=
  ∃ o, ∃ (x y : Turn w n), Reached p d n op k plan o x ∧ Reached q d n op k plan o y ∧
    Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x y

/-- Start the simulation at the same live callback in both linked programs. -/
def root (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n count : Nat) (op : String) (k : BindingSpec) (plan : Plan) :
    Except String (Σ o : Obj, { x : Turn w n // Reached p d n op k plan o x ∧ Reached q d n op k plan o x }) := do
  let ⟨site, left, right⟩ ← MachineDirectCall.shared pair w d n count
  let ⟨callee, arg⟩ ← site.expect (.host op) (.obj k.callback)
  let .isTrue route := (inferInstance : Decidable (hostFallback site.atCall op k.callback = true))
    | throw "expected an external call"
  let ⟨o, handed, ⟨captured, sent, held⟩⟩ ← k.handoff site.atCall
  return ⟨o, start site op k.slot handed plan,
    ⟨site, handed, left, callee, arg, route, sent, held, captured, rfl⟩,
    ⟨site, handed, right, callee, arg, route, sent, held, captured, rfl⟩⟩

def check (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n count depth : Nat) (op : String) (k : BindingSpec) (choices : Choices) (plan : Plan) :
    Except String (PLift (Covered p q w d n op k choices plan)) := do
  let ⟨o, x, left, right⟩ ← root pair w d n count op k plan
  let ⟨proof⟩ ← certify k choices o n depth x
  return ⟨o, x, x, left, right, proof⟩

theorem Covered.installed {state : GraphState} {actual : Except String Program} {plan : Plan} {op : String}
    (all : Covered state.installed state.layout.installed w state.startupDisplay n op k choices plan)
    {output : Program}
    (files : state.CertifiedOutput actual output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : k.aliases cells) :
    Covered state.installed output w state.startupDisplay n op k choices plan ∧
      ∃ (link : CheckedLink output World.probe []), ∃ table,
        EntryExports.resolve original.name link.linked = .ok table ∧ k.aliases table := by
  rw [files.target]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  exact ⟨all, pair.after, table, right, perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩

end EsmSplit.Approaches.Operations.CallbackSimulation

end

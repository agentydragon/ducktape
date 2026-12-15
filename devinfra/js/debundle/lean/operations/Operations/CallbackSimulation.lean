module

public import Operations.CallbackDelivery
public import EsmSplit.CoreJS.Interaction

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackSimulation

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching CallbackDelivery

/-- The host chooses a response *after* seeing the current message. The
callback receiver and arguments are primitive; its address comes only from
the previously handed slot. -/
inductive Response where
  | call (receiver : Primitive) (args : List Primitive)
  | done (value : Primitive)
  | raise (error : Primitive)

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

structure Pending (w : World) where
  site : TerminalCall
  rest : List LinkedUnit
  op : String
  msg : Told
  state : State w
  plan : Plan
  remaining : Nat

inductive Turn (w : World) where
  | ask (pending : Pending w)
  | finish (result : Res w Unit)

variable {w : World} {p q : Program} {d : Display} {n : Nat} {spec : Protocol}
  {k : BindingSpec} {choices : Choices}

def start (c : ReplyTree.Cursor p q w d n spec) (sent : Handoff k c) (plan : Plan) : Turn w :=
  .ask ⟨c.site, c.rest, spec.operation, .host spec.operation (.prim .undef) [.handle k.slot] false,
    sent.handed, plan, n + 1⟩

/-- Run the actual pending assignment, then the intervening code, and
resolve the next direct callee and argument in the resulting state. -/
def advance (k : BindingSpec) (n : Nat) (a : Pending w) (v : Val) : Option (Turn w) := do
  match a.plan with
  | [] => return .finish ((a.site.withRest callFn n a.rest).resume v a.state)
  | (skip, op) :: further =>
    let .ok () ready := a.site.pending.resume v a.state | none
    let .ok () s := DirectCallSchedule.run callFn (n + 4) (a.rest.take skip) ready | none
    let u :: rest := a.rest.drop skip | none
    let some site := directInitializer? s u | none
    let before := { s with region := site.id + 1 }
    if site.callee = .host op ∧ site.argument = .obj k.callback ∧ hostFallback before op k.callback then
      let .ok (.handle slot) handed := toW (.obj k.callback) before | none
      if slot = k.slot then
        return .ask ⟨site, rest, op, .host op (.prim .undef) [.handle slot] false, handed, further, n + 1⟩
      else none
    else none

def resume (k : BindingSpec) (n : Nat) (a : Pending w) (r : Response) : Option (Turn w) := do
  let fuel + 1 := a.remaining | none
  match r with
  | .raise e => return .finish (.throw e.val a.state)
  | .done v => advance k n a v.val
  | .call receiver args =>
    let request := CoreJS.Request.call (.handle k.slot) (.prim receiver) (args.map WVal.prim)
    let .ok result t := attempt (perform (callFn fuel) (construct fuel) hostCode [] request) a.state | none
    let .ok msg s := toldOf result t | none
    return .ask { a with msg, state := s, remaining := fuel }

/-- The closure roots the captured cell even at a throw. The message can
also name a newly handed result, so expose the whole handed table. -/
def step (k : BindingSpec) (obj : Obj) (n : Nat) :
    Turn w → Interaction.Step w (Turn w) Event Response Unit
  | .finish r => .finish r
  | .ask a =>
    let s := a.state
    let refused := Interaction.Step.finish (W := w) (Cursor := Turn w) (Event := Event)
      (Reply := Response) (α := Unit) (.unknown (.model "lost callback binding") s)
    if s.world.handed.findIdx? (· == k.callback) != some k.slot then refused else
    match s.objAt k.callback, s.cellAt k.cell with
    | some actual, some ⟨some value, true⟩ =>
      if (StateMatch.objMatch actual obj).isSome then
        .ask ⟨a.op, a.msg, value⟩ (.undef :: value :: s.world.handed.toList.map Val.obj) s (resume k n a)
      else refused
    | _, _ => refused

def every {P : Response → Prop} (check : (r : Response) → Except String (PLift (P r))) :
    (xs : List Response) → Except String (PLift (∀ r ∈ xs, P r))
  | [] => pure ⟨by simp⟩
  | r :: rs => do
    let ⟨head⟩ ← check r
    let ⟨tail⟩ ← every check rs
    return ⟨by
      intro a mem
      rcases List.mem_cons.mp mem with rfl | rest
      · exact head
      · exact tail a rest⟩

/-- Once both links reach the very same open continuation, every
admissible branch still needs a non-stopping successor. The recursion
bound limits the search, not the depth of the resulting proof. -/
def certify (k : BindingSpec) (choices : Choices) (o : Obj) (n : Nat) :
    Nat → (x : Turn w) → Except String
      (PLift (Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x))
  | 0, _ => .error "uncovered interaction"
  | depth + 1, x => do
    match hit : step k o n x with
    | .finish (.ok () s) =>
      return ⟨by apply Interaction.Equivalent.of_layer; rw [hit]; exact .ok (.refl _ _)⟩
    | .finish (.throw v s) =>
      let .isTrue user := (inferInstance : Decidable (v.engineError = false)) | throw "engine error"
      return ⟨by apply Interaction.Equivalent.of_layer; rw [hit]; exact .raised user (.refl _ _)⟩
    | .finish _ => throw "unobserved exit"
    | .ask e roots s f =>
      let ⟨live⟩ ← (show Except String (PLift (∃ a, a ∈ choices e)) from
        match choices e with
        | [] => .error "missing response"
        | a :: _ => .ok ⟨a, by simp⟩)
      let ⟨all⟩ ← every (P := fun r => ∃ y, f r = some y ∧
        Interaction.Equivalent (contract k choices) (step k o n) (step k o n) y y) (fun r => do
          match next : f r with
          | none => throw "unavailable response"
          | some y =>
            let ⟨ok⟩ ← certify k choices o n depth y
            return ⟨y, next, ok⟩) (choices e)
      return ⟨by
        refine Interaction.Equivalent.ask hit hit (.refl _ _) ?_ ?_
        · exact live
        · intro r mem
          obtain ⟨y, found, valid⟩ := all r mem
          exact ⟨y, y, found, found, valid⟩⟩

/-- A handoff at an actual open initializer of this link, including its
pending assignment and full suffix. -/
def Reached (p : Program) (d : Display) (n : Nat) (op : String) (k : BindingSpec) (plan : Plan)
    (o : Obj) (x : Turn w) : Prop :=
  ∃ site : TerminalCall, ∃ rest, ∃ (s handed : State w),
    Reaches p d callFn (n + 2) site.id (site.withRest callFn n rest) s ∧
    site.callee = .host op ∧ site.argument = .obj k.callback ∧ hostFallback s op k.callback ∧
    toW (.obj k.callback) s = .ok (.handle k.slot) handed ∧
    CallbackHandle.Holds handed k.slot k.callback o ∧ k.captures o ∧
    x = .ask ⟨site, rest, op, .host op (.prim .undef) [.handle k.slot] false, handed, plan, n + 1⟩

/-- Plug the world back into the open continuation. -/
def close (n : Nat) : Turn w → Res w Unit
  | .finish r => r
  | .ask a =>
    (CoreJS.converse a.remaining hostCode [] a.msg >>= (a.site.withRest callFn n a.rest).resume) a.state

theorem Reached.runProgram {op : String} {plan : Plan} {o : Obj} {x : Turn w}
    (opened : Reached p d n op k plan o x) :
    CoreJS.runProgram w d (n + 4) p = close n x := by
  obtain ⟨site, rest, s, handed, hit, callee, arg, route, sent, _, _, rfl⟩ := opened
  have args : (site.withRest (w := w) callFn n rest).args = [.obj k.callback] := by
    exact congrArg (fun v => [v]) arg
  rw [hit.runProgram, OpenCall.invoke_host callee args route (n + 1)]
  simp only [M.bind_apply, sent, close]

theorem advance_close {a : Pending w} {v : Val} {x : Turn w}
    (advanced : advance k n a v = some x) :
    (a.site.withRest callFn n a.rest).resume v a.state = close n x := by
  unfold advance at advanced
  split at advanced
  · cases advanced
    rfl
  next skip op further plan =>
    split at advanced <;> try contradiction
    next ready init =>
      split at advanced <;> try contradiction
      next s ran =>
        split at advanced <;> try contradiction
        next u rest drop =>
          split at advanced <;> try contradiction
          next site direct =>
            dsimp only at advanced
            split at advanced <;> try contradiction
            next valid =>
              split at advanced <;> try contradiction
              next slot handed sent =>
                split at advanced <;> try contradiction
                cases advanced
                obtain ⟨env, name, f, arg, rfl, suspended⟩ := suspend_checked ran direct rest
                have path := List.take_append_drop skip a.rest
                rw [drop] at path
                have args : (site.withRest (w := w) callFn n rest).args = [.obj k.callback] :=
                  congrArg (fun v => [v]) valid.2.1
                change (a.site.pending.resume v >>= fun _ =>
                  DirectCallSchedule.run callFn (n + 4) a.rest) a.state = _
                rw [M.bind_apply, init]
                change DirectCallSchedule.run callFn (n + 4) a.rest ready = _
                rw [← path, suspend_invoke callFn (n + 2), M.bind_apply, suspended]
                dsimp only
                rw [OpenCall.invoke_host valid.1 args valid.2.2 (n + 1)]
                simp only [M.bind_apply, sent, close]

def Response.request (k : BindingSpec) : Response → CoreJS.Request
  | .call r args => .call (.handle k.slot) (.prim r) (args.map WVal.prim)
  | .done v => .done (.prim v)
  | .raise e => .throw (.prim e)

/-- For a matching state-preserving host decision, closing before or
after one response has exactly the same production behavior. -/
theorem resume_close {a : Pending w} {r : Response} {x : Turn w}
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
      simp only [close, fuel, CoreJS.converse, conversationStep, M.bind_apply, answer, Response.request]
      rfl
    | raise e =>
      simp only [resume, fuel] at next
      cases next
      simp only [close, fuel, CoreJS.converse, conversationStep, M.bind_apply, answer, Response.request]
      rfl
    | call receiver args =>
      simp only [resume, fuel] at next
      split at next <;> try contradiction
      next result t performed =>
        split at next <;> try contradiction
        next msg s told =>
          cases next
          unfold construct at performed
          simp only [close, fuel, CoreJS.converse, conversationStep, M.bind_apply, answer, Response.request,
            performed, told]

def Covered (p q : Program) (w : World) (d : Display) (n : Nat) (op : String)
    (k : BindingSpec) (choices : Choices) (plan : Plan) : Prop :=
  ∃ o, ∃ (x y : Turn w), Reached p d n op k plan o x ∧ Reached q d n op k plan o y ∧
    Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x y

def check (cut : ExchangeCut.Checked p q) (w : World) (d : Display) (n count depth : Nat)
    (op : String) (k : BindingSpec) (choices : Choices) (plan : Plan) :
    Except String (PLift (Covered p q w d n op k choices plan)) := do
  let spec : Protocol := ⟨op, .undef, [.obj k.callback], []⟩
  let c ← ReplyTree.root cut w d n count spec
  let sent ← handoff k c
  let ⟨proof⟩ ← certify k choices sent.obj n depth (start c sent plan)
  have arg := (List.cons.inj (c.arguments.trans sent.argument)).1
  return ⟨sent.obj, start c sent plan, start c sent plan,
    ⟨c.site, c.rest, c.atCall, sent.handed, c.source, c.operation, arg, sent.fallback, sent.sent,
      sent.held, sent.captured, rfl⟩,
    ⟨c.site, c.rest, c.atCall, sent.handed, c.target, c.operation, arg, sent.fallback, sent.sent,
      sent.held, sent.captured, rfl⟩, proof⟩

theorem Covered.installed {state : GraphState} {actual : Except String Program} {plan : Plan} {op : String}
    (all : Covered state.installed state.layout.installed w state.startupDisplay n op k choices plan)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : k.aliases cells) :
    Covered state.installed output w state.startupDisplay n op k choices plan ∧
      ∃ (link : CheckedLink output World.probe []), ∃ table,
        EntryExports.resolve original.name link.linked = .ok table ∧ k.aliases table := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  exact ⟨all, pair.after, table, right, perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩

end EsmSplit.Approaches.Operations.CallbackSimulation

end

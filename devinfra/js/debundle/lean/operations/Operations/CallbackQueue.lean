module

public import Operations.CallbackSimulation
public import Operations.Reference
public import EsmSplit.CoreJS.JobSimulation

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackQueue

open CoreJS CoreJS.HoistedFunctionLink CallbackSimulation CallbackDelivery

variable {w : World} {s t : State w} {fuel : Nat} {k : BindingSpec}

def Live (cell : Addr) (v : Val) (s : State w) : Prop :=
  s.cellAt cell = some ⟨some v, true⟩

def read (cell : Addr) (v : Val) (s : State w) : Except String (PLift (Live cell v s)) := do
  let .isTrue ok := (inferInstance : Decidable (s.cellAt cell = some ⟨some v, true⟩))
    | throw "different live write"
  return ⟨ok⟩

/-- Observe the exported cell after each dispatch, including the effects
of any intervening settlement. The machine selects and pops the head. -/
inductive Writes (fuel : Nat) (cell : Addr) :
    List Job → List Val → State w → State w → Prop where
  | nil {s : State w} : Writes fuel cell [] [] s s
  | cons {s t : State w} {j js v vs mid r} (step : Machine.stepExpectedJob fuel j s = .ok r mid)
      (write : Live cell v mid) (tail : Writes fuel cell js vs mid t) :
      Writes fuel cell (j :: js) (v :: vs) s t

theorem Writes.ran {cell : Addr} {js : List Job} {vs : List Val}
    (ok : Writes fuel cell js vs s t) : Machine.runJobPrefix fuel js s = .ok () t := by
  induction ok with
  | nil => rfl
  | cons step _ _ ih =>
    simp only [Machine.runJobPrefix, step, Res.bindM]
    exact ih

def dispatch (fuel : Nat) (cell : Addr) : (js : List Job) → (vs : List Val) → (s : State w) →
    Except String { t : State w // Writes fuel cell js vs s t }
  | [], [], s => .ok ⟨s, .nil⟩
  | j :: js, v :: vs, s => do
    match step : Machine.stepExpectedJob fuel j s with
    | .ok _ mid =>
      let ⟨write⟩ ← read cell v mid
      let ⟨t, tail⟩ ← dispatch fuel cell js vs mid
      return ⟨t, .cons step write tail⟩
    | _ => throw "job did not finish"
  | _, _, _ => .error "wrong pending queue"

/-- Only a normal synchronous exit may enter the drain. For this slice
the initial FIFO must account for every job, with no pending descendants. -/
structure Drained (fuel : Nat) (k : BindingSpec) (vs : List Val) (s t : State w) : Prop where
  writes : Writes fuel k.cell s.jobs.toList vs s t
  simulation : Machine.JobSimulation.Matches (.obj k.callback :: vs) fuel
    (.ready s.jobs.toList s) (.ready s.jobs.toList s)
  empty : t.jobs = #[]
  drain : Machine.drainJobs fuel fuel s = .ok () t

def drain (fuel : Nat) (k : BindingSpec) (vs : List Val) (s : State w) :
    Except String { t : State w // Drained fuel k vs s t } := do
  let .isTrue budget := (inferInstance : Decidable (s.jobs.toList.length ≤ fuel))
    | throw "exhausted job budget"
  let ⟨t, ok⟩ ← dispatch fuel k.cell s.jobs.toList vs s
  let .isTrue empty := (inferInstance : Decidable (t.jobs = #[])) | throw "work remains"
  let .isTrue clean := (inferInstance : Decidable (t.microtaskErrors = #[])) | throw "callback error"
  have done : Machine.drainJobs fuel fuel s = .ok () t := by
    have h := (Machine.runJobPrefix_sound ok.ran).2 (fuel - s.jobs.toList.length)
    rw [Nat.sub_add_cancel budget] at h
    rw [h]
    cases fuel - s.jobs.toList.length <;>
      simp [Machine.drainJobs, Machine.stepJob, Machine.finishCheckpoint, M.bind_apply, empty, clean]
  return ⟨t, ok, Machine.JobSimulation.of_success _ ok.ran, empty, done⟩

/-- Plug the checked checkpoint back into the suspending evaluator. -/
theorem machine (p : Program) (d : Display) :
    Machine.runProgram true w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) <;> rfl


structure Expect where
  later : String
  written : Val
  writes : List Val

/-- The public write and pending work survive both kinds of exit. -/
def PendingWork (k : BindingSpec) (e : Expect) (s : State w) : Prop :=
  Live k.cell e.written s ∧ s.jobs.size = e.writes.length ∧ s.jobs.size ≠ 0

def pending (k : BindingSpec) (e : Expect) (s : State w) :
    Except String (PLift (PendingWork k e s)) := do
  let ⟨live⟩ ← read k.cell e.written s
  let .isTrue count := (inferInstance : Decidable
    (s.jobs.size = e.writes.length ∧ s.jobs.size ≠ 0)) | throw "missing pending work"
  return ⟨live, count⟩

/-- Compare only the request shapes of the open protocol. -/
def arguments : (xs : List WVal) → (args : List Primitive) →
    Option (PLift (xs = args.map WVal.prim))
  | [], [] => some ⟨rfl⟩
  | .prim x :: xs, y :: ys => do
    let .isTrue h := (inferInstance : Decidable (x = y)) | none
    let ⟨more⟩ ← arguments xs ys
    return ⟨by rw [h, more]; rfl⟩
  | _, _ => none

def matchesReply (k : BindingSpec) : (req : CoreJS.Request) → (r : Response) →
    Option (PLift (req = r.request k))
  | .done (.prim x), .done y | .throw (.prim x), .raise y => do
    let .isTrue h := (inferInstance : Decidable (x = y)) | none
    return ⟨h ▸ rfl⟩
  | .call (.handle i) (.prim x) xs, .call y ys => do
    let .isTrue h := (inferInstance : Decidable (i = k.slot ∧ x = y)) | none
    let ⟨args⟩ ← arguments xs ys
    return ⟨by rw [h.1, h.2, args]; rfl⟩
  | _, _ => none

def select (k : BindingSpec) (req : CoreJS.Request) : (rs : List Response) →
    Except String (PLift (∃ r ∈ rs, req = r.request k))
  | [] => .error "host response not admitted"
  | r :: rs => do
    match matchesReply k req r with
    | some ⟨h⟩ => return ⟨r, List.mem_cons_self, h⟩
    | none =>
      let ⟨other⟩ ← select k req rs
      return ⟨by
        obtain ⟨a, mem, eq⟩ := other
        exact ⟨a, List.mem_cons_of_mem _ mem, eq⟩⟩

def required (e : Expect) (ev : Event) : Bool :=
  ev.operation == e.later || (ev.message matches .threw _)

/-- Postcondition on all reachable boundaries of the existing callback
interaction. In particular, check the queue *before* the host can recover
from a reentrant throw. -/
inductive Safe (k : BindingSpec) (e : Expect) (o : Obj) (n : Nat) (choices : Choices) :
    Turn w → Prop where
  | normal {a s t} (hit : step k o n a = .finish (.ok () s))
      (queued : PendingWork k e s) (finished : Drained (n + 4) k e.writes s t) :
      Safe k e o n choices a
  | raised {a v s} (hit : step k o n a = .finish (.throw v s))
      (queued : PendingWork k e s) : Safe k e o n choices a
  | ask {a ev roots s f} (hit : step k o n a = .ask ev roots s f)
      (answer : ∃ r ∈ choices ev, talk ev.message s = .ok (r.request k) s)
      (reported : required e ev → PendingWork k e s)
      (all : ∀ r ∈ choices ev, ∀ b, f r = some b → Safe k e o n choices b) :
      Safe k e o n choices a

def branches [DecidableEq w.σ] (k : BindingSpec) (e : Expect) (o : Obj) (n : Nat) (choices : Choices) :
    Nat → (a : Turn w) → Except String (PLift (Safe k e o n choices a))
  | 0, _ => .error "exhausted response budget"
  | depth + 1, a => do
    match hit : step k o n a with
    | .finish (.ok () s) =>
      let ⟨queued⟩ ← pending k e s
      let ⟨_, done⟩ ← drain (n + 4) k e.writes s
      return ⟨.normal hit queued done⟩
    | .finish (.throw _ s) =>
      let ⟨queued⟩ ← pending k e s
      return ⟨.raised hit queued⟩
    | .finish _ => throw "unobserved exit"
    | .ask ev _ s f =>
      let ⟨chosen⟩ ← select k (w.talk ev.message s.world.state).1 (choices ev)
      let .isTrue fixed := (inferInstance : Decidable
        ((w.talk ev.message s.world.state).2 = s.world.state)) | throw "host state changed"
      have answer : ∃ r ∈ choices ev, talk ev.message s = .ok (r.request k) s := by
        obtain ⟨r, mem, eq⟩ := chosen
        exact ⟨r, mem, by rw [talk_apply, eq, fixed]⟩
      let ⟨reported⟩ ← (show Except String (PLift (required e ev → PendingWork k e s)) from do
        if yes : required e ev then
          let ⟨ok⟩ ← pending k e s
          return ⟨fun _ => ok⟩
        else return ⟨fun h => False.elim (yes h)⟩)
      let ⟨all⟩ ← every (P := fun r => ∀ b, f r = some b → Safe k e o n choices b) (fun r => do
        match next : f r with
        | none => throw "missing continuation"
        | some b =>
          let ⟨safe⟩ ← branches k e o n choices depth b
          return ⟨by intro y h; rw [next] at h; cases h; exact safe⟩) (choices ev)
      return ⟨.ask hit answer reported all⟩


variable {p q : Program} {d : Display}

/-- Actual closed execution, including the exception's undrained queue. -/
inductive Ending (fuel : Nat) (k : BindingSpec) (e : Expect) :
    Res w Unit → Res w Unit → Prop where
  | returned {s t : State w} (pending : PendingWork k e s) (finished : Drained fuel k e.writes s t) :
      Ending fuel k e (.ok () s) (.ok () t)
  | raised {v : Val} {s : State w} (user : v.engineError = false) (pending : PendingWork k e s) :
      Ending fuel k e (.throw v s) (.throw v s)

theorem Ending.run {r final : Res w Unit} {e : Expect} (endStep : Ending fuel k e r final)
    (pause : beforeJobs w d fuel p = r) : Machine.runProgram true w d fuel p = final := by
  rw [machine, pause]
  cases endStep with
  | returned _ done => exact done.drain
  | raised => rfl

def ends (fuel : Nat) (k : BindingSpec) (e : Expect) (r : Res w Unit) :
    Except String { final : Res w Unit // Ending fuel k e r final } := do
  match result : r with
  | .ok () s =>
    let ⟨work⟩ ← pending k e s
    let ⟨t, done⟩ ← drain fuel k e.writes s
    return ⟨.ok () t, by rw [result]; exact .returned work done⟩
  | .throw v s =>
    let .isTrue user := (inferInstance : Decidable (v.engineError = false)) | throw "engine error"
    let ⟨work⟩ ← pending k e s
    return ⟨.throw v s, by rw [result]; exact .raised user work⟩
  | _ => throw "unobserved closed execution"

def same [DecidableEq w.σ] : (a b : Res w Unit) → Except String (PLift (a = b))
  | .ok () s, .ok () t => do
    let some ⟨eq⟩ := StateMatch.state s t | throw "different machine checkpoint"
    return ⟨eq ▸ rfl⟩
  | .throw v s, .throw u t => do
    let .isTrue err := (inferInstance : Decidable (v = u)) | throw "different throw"
    let some ⟨eq⟩ := StateMatch.state s t | throw "different pending effects"
    return ⟨err ▸ eq ▸ rfl⟩
  | _, _ => .error "different machine exit"

structure Execution (w : World) (p q : Program) (d : Display) (fuel : Nat) (k : BindingSpec)
    (e : Expect) (r final : Res w Unit) : Prop where
  ending : Ending fuel k e r final
  source : beforeJobs w d fuel p = r
  target : beforeJobs w d fuel q = r
  left : Machine.runProgram true w d fuel p = final
  right : Machine.runProgram true w d fuel q = final

def Checked (p q : Program) (w : World) (d : Display) (n : Nat) (op : String)
    (k : BindingSpec) (e : Expect) (choices : Choices) (plan : Plan) : Prop :=
  ∃ o, ∃ x : Turn w, Reached p d n op k plan o x ∧ Reached q d n op k plan o x ∧
    Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x ∧
    Safe k e o n choices x ∧
    ∃ final, Execution w p q d (n + 4) k e (close n x) final

def check (cut : ExchangeCut.Checked p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n count depth : Nat) (op : String) (k : BindingSpec) (e : Expect) (choices : Choices)
    (plan : Plan) : Except String (PLift (Checked p q w d n op k e choices plan)) := do
  let spec : ProtocolBranching.Protocol := ⟨op, .undef, [.obj k.callback], []⟩
  let c ← ReplyTree.root cut w d n count spec
  let sent ← handoff k c
  let x := start c sent plan
  let ⟨proof⟩ ← certify k choices sent.obj n depth x
  let ⟨safe⟩ ← branches k e sent.obj n choices depth x
  let r := close n x
  let ⟨final, done⟩ ← ends (n + 4) k e r
  let ⟨left⟩ ← same (beforeJobs w d (n + 4) p) r
  let ⟨right⟩ ← same (beforeJobs w d (n + 4) q) r
  have arg := (List.cons.inj (c.arguments.trans sent.argument)).1
  return ⟨sent.obj, x,
    ⟨c.site, c.rest, c.atCall, sent.handed, c.source, c.operation, arg, sent.fallback, sent.sent,
      sent.held, sent.captured, rfl⟩,
    ⟨c.site, c.rest, c.atCall, sent.handed, c.target, c.operation, arg, sent.fallback, sent.sent,
      sent.held, sent.captured, rfl⟩, proof, safe, final, done, left, right, done.run left, done.run right⟩

open CoreJS.LinkedBehavior

theorem Checked.installed {state : GraphState} {actual : Except String Program} {plan : Plan} {op : String}
    {n : Nat} {e : Expect} {choices : Choices}
    (all : Checked state.installed state.layout.installed w state.startupDisplay n op k e choices plan)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : k.aliases cells) :
    Checked state.installed output w state.startupDisplay n op k e choices plan ∧
      ∃ (link : CheckedLink output World.probe []), ∃ table,
        EntryExports.resolve original.name link.linked = .ok table ∧ k.aliases table := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  exact ⟨all, pair.after, table, right, perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩

end EsmSplit.Approaches.Operations.CallbackQueue

end

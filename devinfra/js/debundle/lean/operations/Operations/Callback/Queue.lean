module

public import Operations.Callback.Simulation
public import EsmSplit.CoreJS.Equivalence.JobSimulation
import EsmSplit.CoreJS.Observation.InteractionLaws

@[expose] public section

namespace EsmSplit.Approaches.Operations.CallbackQueue

open CoreJS CoreJS.LinkedBehavior CallbackSimulation CallbackDelivery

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
    rw [Machine.runJobPrefix_drain ok.ran fuel, ite_eq_left budget, Machine.drainJobs_of_empty empty]
    exact Machine.finishCheckpoint_ok_iff.mpr ⟨clean, rfl⟩
  return ⟨t, ok, Machine.JobSimulation.of_success _ ok.ran, empty, done⟩

/-- Plug the checked checkpoint back into the suspending evaluator. -/
theorem machine (p : Program) (d : Display) :
    Machine.runProgram w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) :=
  MachineCheckpoint.finish w d fuel p

structure Expect where
  allow : HeapNode → Bool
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
    Except String {r // r ∈ rs ∧ req = r.request k}
  | [] => .error "host response not admitted"
  | r :: rs => do
    match matchesReply k req r with
    | some ⟨h⟩ => return ⟨r, List.mem_cons_self, h⟩
    | none =>
      let ⟨a, mem, eq⟩ ← select k req rs
      return ⟨a, List.mem_cons_of_mem _ mem, eq⟩

def required (e : Expect) (ev : Event) : Bool :=
  ev.operation == e.later || (ev.message matches .threw _)

/-- Postcondition on all reachable boundaries of the existing callback
interaction. In particular, check the queue *before* the host can recover
from a reentrant throw. -/
inductive Safe (k : BindingSpec) (e : Expect) (o : Obj) (n : Nat) (choices : Choices) :
    CheckpointRoots.Prior e.allow w → Turn w n → Prop where
  | normal {prior a s t} (hit : step k o n a = .finish (.ok () s))
      (payloads : CheckpointRoots.Since prior s) (queued : PendingWork k e s) (finished : Drained (n + 15) k e.writes s t) :
      Safe k e o n choices prior a
  | raised {prior a v s} (hit : step k o n a = .finish (.throw v s))
      (payloads : CheckpointRoots.Since prior s) (queued : PendingWork k e s) : Safe k e o n choices prior a
  | ask {prior a ev roots s f} (hit : step k o n a = .ask ev roots s f)
      (payloads : CheckpointRoots.Since prior s)
      (answer : ∃ r ∈ choices ev, talk ev.message s = .ok (r.request k) s)
      (reported : required e ev → PendingWork k e s)
      (all : ∀ r ∈ choices ev, ∀ b, f r = some b → Safe k e o n choices (some ⟨s, payloads.roots⟩) b) :
      Safe k e o n choices prior a

variable {p q : Program} {d : Display}

/-- Actual closed execution, including the exception's undrained queue. -/
inductive Ending (fuel : Nat) (k : BindingSpec) (e : Expect) :
    Res w Unit → Res w Unit → Prop where
  | returned {s t : State w} (pending : PendingWork k e s) (finished : Drained fuel k e.writes s t) :
      Ending fuel k e (.ok () s) (.ok () t)
  | raised {v : Val} {s : State w} (user : v.engineError = false) (pending : PendingWork k e s) :
      Ending fuel k e (.throw v s) (.throw v s)

theorem Ending.run {r final : Res w Unit} {e : Expect} (endStep : Ending fuel k e r final)
    (pause : beforeJobs w d fuel p = r) : Machine.runProgram w d fuel p = final := by
  rw [machine, pause]
  cases endStep with
  | returned _ done => exact done.drain
  | raised => rfl

theorem finish_close {n : Nat} {o : Obj} {choices : Choices} {x : Turn w n} {r : Res w Unit}
    (hit : step k o n x = .finish r)
    (valid : Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x) :
    close n x = r := by
  cases x with
  | finish result => exact Interaction.Step.finish.inj hit
  | ask a =>
    -- A lost callback binding produces a diagnostic, which cannot be an observed exit.
    have ended := valid.finish hit hit
    simp only [step] at hit
    split at hit <;> cases hit
    cases ended

theorem resume_actual {n : Nat} {o : Obj} {x y : Turn w n} {ev roots f r}
    (hit : step k o n x = .ask ev roots s f)
    (actual : talk ev.message s = .ok (r.request k) s) (next : f r = some y) :
    close n x = close n y := by
  cases x with
  | finish => cases hit
  | ask a =>
    simp only [step] at hit
    split at hit <;> cases hit
    exact resume_close actual next

/-- Follow the host's admitted reply through the checked branches. Equivalence
supplies the successor at each request and excludes engine errors at a throw. -/
theorem Safe.ending {n : Nat} {o : Obj} {choices : Choices} {e : Expect} {prior : CheckpointRoots.Prior e.allow w} {x : Turn w n}
    (safe : Safe k e o n choices prior x)
    (valid : Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x) :
    ∃ final, Ending (n + 15) k e (close n x) final := by
  induction safe with
  | normal hit _ queued finished =>
    rw [finish_close hit valid]
    exact ⟨_, .returned queued finished⟩
  | raised hit _ queued =>
    rw [finish_close hit valid]
    cases valid.finish hit hit with
    | raised user _ => exact ⟨_, .raised user queued⟩
  | ask hit _ answer _ _ ih =>
    obtain ⟨r, mem, actual⟩ := answer
    obtain ⟨_, _, y, z, same, _, left, right, rest⟩ := valid.resume (r := r) hit mem
    rw [hit] at same
    cases same
    cases Option.some.inj (left.symm.trans right)
    rw [resume_actual hit actual left]
    exact ih r mem y left rest

/-- Concrete results from the selected production branch, alongside safety for every reply. -/
structure Report (k : BindingSpec) (e : Expect) (o : Obj) (n : Nat) (choices : Choices) (prior : CheckpointRoots.Prior e.allow w) (x : Turn w n) where
  exit : Res w Unit
  final : Res w Unit
  safe : Safe k e o n choices prior x
  closed : close n x = exit
  ending : Ending (n + 15) k e exit final

/-- The checks consume the exact states and continuations from the host
interaction. Only a normal return runs the FIFO. -/
def branches [DecidableEq w.σ] (k : BindingSpec) (e : Expect) (o : Obj) (n : Nat) (choices : Choices) :
    Checks k choices o n (Report (w := w) k e o n choices) where
  normal := fun prior {_ s} hit valid => do
    let ⟨payloads⟩ ← CheckpointRoots.checkSince e.allow prior s
    let ⟨queued⟩ ← pending k e s
    let ⟨t, done⟩ ← drain (n + 15) k e.writes s
    return ⟨.ok () s, .ok () t, .normal hit payloads queued done, finish_close hit valid, .returned queued done⟩
  raised := fun prior {_ v s} hit user valid => do
    let ⟨payloads⟩ ← CheckpointRoots.checkSince e.allow prior s
    let ⟨queued⟩ ← pending k e s
    return ⟨.throw v s, .throw v s, .raised hit payloads queued, finish_close hit valid, .raised user queued⟩
  ask := fun prior {_ ev _ s _} hit => do
    let ⟨payloads⟩ ← CheckpointRoots.checkSince e.allow prior s
    let decision := w.talk ev.message s.world.state
    let ⟨r, mem, eq⟩ ← select k decision.1 (choices ev)
    let .isTrue fixed := (inferInstance : Decidable (decision.2 = s.world.state)) | throw "host state changed"
    have answer : talk ev.message s = .ok (r.request k) s := by rw [talk_apply, eq, fixed]
    let ⟨reported⟩ ← (show Except String (PLift (required e ev → PendingWork k e s)) from do
      if yes : required e ev then
        let ⟨ok⟩ ← pending k e s
        return ⟨fun _ => ok⟩
      else return ⟨fun h => False.elim (yes h)⟩)
    return ⟨some ⟨s, payloads.roots⟩, fun all =>
      let ⟨_, child, edge⟩ := all r mem
      ⟨child.exit, child.final, .ask hit payloads ⟨r, mem, answer⟩ reported (by
        intro reply member y h
        obtain ⟨z, other, found⟩ := all reply member
        exact Option.some.inj (found.symm.trans h) ▸ other.safe),
       (resume_actual hit answer edge).trans child.closed, child.ending⟩⟩

structure Execution (w : World) (p q : Program) (d : Display) (fuel : Nat) (k : BindingSpec)
    (e : Expect) (r final : Res w Unit) : Prop where
  ending : Ending fuel k e r final
  source : beforeJobs w d fuel p = r
  target : beforeJobs w d fuel q = r
  left : Machine.runProgram w d fuel p = final
  right : Machine.runProgram w d fuel q = final

def Checked (p q : Program) (w : World) (d : Display) (n : Nat) (op : String)
    (k : BindingSpec) (e : Expect) (choices : Choices) (plan : Plan) : Prop :=
  ∃ o, ∃ x : Turn w n, Reached p d n op k plan o x ∧ Reached q d n op k plan o x ∧
    Interaction.Equivalent (contract k choices) (step k o n) (step k o n) x x ∧
    Safe k e o n choices none x ∧
    ∃ final, Execution w p q d (n + 15) k e (close n x) final

def check (pair : CheckedProbePair p q) (w : World) [DecidableEq w.σ] (d : Display)
    (n count depth : Nat) (op : String) (k : BindingSpec) (e : Expect) (choices : Choices)
    (plan : Plan) :
    Except String {ends : Res w Unit × Res w Unit // Checked p q w d n op k e choices plan ∧
      Execution w p q d (n + 15) k e ends.1 ends.2} := do
  let ⟨o, x, source, target⟩ ← CallbackSimulation.root pair w d n count op k plan
  let ⟨out, proof⟩ ← certifyWith (branches k e o n choices) depth none x
  have ls := source.before.trans out.closed
  have rs := target.before.trans out.closed
  have actual := (show Execution w p q d (n+15) k e out.exit out.final from
    ⟨out.ending, ls, rs, out.ending.run ls, out.ending.run rs⟩)
  return ⟨(out.exit, out.final), ⟨o, x, source, target, proof, out.safe, out.final, out.closed.symm ▸ actual⟩, actual⟩

theorem Checked.installed {state : GraphState} {actual : Except String Program} {plan : Plan} {op : String}
    {n : Nat} {e : Expect} {choices : Choices}
    (all : Checked state.installed state.layout.installed w state.startupDisplay n op k e choices plan)
    {output : Program}
    (files : state.CertifiedOutput actual output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : k.aliases cells) :
    Checked state.installed output w state.startupDisplay n op k e choices plan ∧
      ∃ (link : CheckedLink output World.probe []), ∃ table,
        EntryExports.resolve original.name link.linked = .ok table ∧ k.aliases table := by
  rw [files.target]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  exact ⟨all, pair.after, table, right, perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩

end EsmSplit.Approaches.Operations.CallbackQueue

end

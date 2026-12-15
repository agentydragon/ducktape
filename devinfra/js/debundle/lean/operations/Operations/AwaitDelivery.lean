module

public import Operations.Reference
public import EsmSplit.CoreJS.MachineJob

@[expose] public section

namespace EsmSplit.Approaches.Operations.AwaitDelivery

open CoreJS CoreJS.LinkedBehavior

structure Projection (w : World) where
  answered : w.σ → Option Nat
  reported : w.σ → Option (Nat × Val)

/-- Identity across the two checkpoints, and across a checked pair. -/
structure Ids where
  send : Addr
  current : Addr
  watch : Addr
  slot : Nat
  callback : Addr
  promise : Addr
  handler : Addr
  deriving DecidableEq

variable {w : World} {p : Program} {d : Display} {fuel : Nat} {i : Ids} {s t : State w}

def Linked (w : World) (p : Program) (i : Ids) : Prop :=
  ∃ cells, exports w p = some cells ∧ cells.lookup "send" = some i.send ∧
    cells.lookup "current" = some i.current ∧ cells.lookup "watch" = some i.watch

def Public (i : Ids) (value : Val) (s : State w) : Prop :=
  s.world.handed[i.slot]? = some i.callback ∧
  s.world.handed.findIdx? (· == i.callback) = some i.slot ∧
  (s.cellAt i.send).bind Binding.value = some (.obj i.callback) ∧
  (s.cellAt i.watch).bind Binding.value = some (.obj i.promise) ∧
  s.cellAt i.current = some ⟨some value, true⟩

def job (handler : Addr) : Job :=
  .reaction .fulfill none (some (.obj handler)) (.num 0)

/-- Both the registered closure and the next expression of the paused
activation capture the exported mutable binding. -/
def Saved (i : Ids) (s : State w) : Prop :=
  ∃ env name f closed self,
    (s.objAt i.handler).bind Obj.code = some (.awaitContinuation
      [.exprStmt, .stmtsRest env [.expr (.call (.prim (.globalRef "report") []) [.var name])]] i.promise false) ∧
    env.vars.lookup name = some i.current ∧
    (s.objAt i.callback).bind Obj.code = some (.closure f closed self) ∧
    closed.vars.lookup name = some i.current

def saved (i : Ids) (s : State w) : Except String (PLift (Saved i s)) := do
  match paused : (s.objAt i.handler).bind Obj.code with
  | some (.awaitContinuation
      [.exprStmt, .stmtsRest env [.expr (.call (.prim (.globalRef "report") []) [.var name])]] promise false) =>
    let .isTrue same := (inferInstance : Decidable (promise = i.promise)) | throw "unrelated promise"
    let .isTrue live := (inferInstance : Decidable (env.vars.lookup name = some i.current))
      | throw "different observer cell"
    match writer : (s.objAt i.callback).bind Obj.code with
    | some (.closure f closed self) =>
      let .isTrue capture := (inferInstance : Decidable (closed.vars.lookup name = some i.current))
        | throw "different writer cell"
      return ⟨env, name, f, closed, self, same ▸ paused, live, writer, capture⟩
    | _ => throw "missing writer closure"
  | _ => throw "missing report continuation"

def linkedIds (p : Program) (view : Projection w) (s : State w) :
    Except String { i : Ids // Linked w p i } := do
  match linked : exports w p with
  | none => throw "entry did not link"
  | some cells =>
    match send : cells.lookup "send", current : cells.lookup "current", watch : cells.lookup "watch" with
    | some a, some b, some c =>
      let some slot := view.answered s.world.state | throw "missing decision"
      let some callback := s.world.handed[slot]? | throw "missing handle"
      let some (.obj promise) := (s.cellAt c).bind Binding.value | throw "missing watch"
      let [.reaction .fulfill none (some (.obj handler)) _] := s.jobs.toList | throw "expected one observer"
      return ⟨⟨a, b, c, slot, callback, promise, handler⟩, cells, linked, send, current, watch⟩
    | _, _, _ => throw "missing public binding"


structure Delivered (fuel : Nat) (view : Projection w) (value : Val) (i : Ids)
    (s t : State w) : Prop where
  answered : view.answered s.world.state = some i.slot
  before : Public i value s
  paused : Saved i s
  pending : (s.objAt i.promise).bind Obj.promise = some (.pending [])
  queue : s.jobs.toList = [job i.handler]
  invoked : ∃ result, Machine.call true fuel (.obj i.handler) .undef [.num 0]
    { s with jobs := #[] } = .ok result t
  drain : Machine.drainJobs fuel fuel s = .ok () t
  after : Public i value t
  reported : view.reported t.world.state = some (i.slot, value)
  settled : (t.objAt i.promise).bind Obj.promise = some (.fulfilled .undef)
  empty : t.jobs = #[]

theorem invoke {handler : Addr} {r : Machine.ReactionResult w}
    (queue : s.jobs.toList = [job handler])
    (ran : Machine.stepJob fuel s = .ok (some (job handler, r)) t) :
    ∃ result, Machine.call true fuel (.obj handler) .undef [.num 0]
      { s with jobs := #[] } = .ok result t := by
  obtain ⟨later, v, fifo, called, _⟩ := Machine.stepJob_noCapability ran
  rw [queue] at fifo
  cases fifo
  exact ⟨v, called⟩

def checkPublic (i : Ids) (value : Val) (s : State w) : Except String (PLift (Public i value s)) := do
  let .isTrue ok := (show Decidable (Public i value s) from by unfold Public; infer_instance)
    | throw "different public binding or handle"
  return ⟨ok⟩

def checkAt (fuel : Nat) (view : Projection w) (value : Val) (i : Ids) (s : State w) :
    Except String { t : State w // Delivered fuel view value i s t } := do
  let .isTrue answer := (inferInstance : Decidable (view.answered s.world.state = some i.slot))
    | throw "wrong slot"
  let ⟨pre⟩ ← checkPublic i value s
  let ⟨paused⟩ ← saved i s
  let .isTrue pending := (inferInstance : Decidable
    ((s.objAt i.promise).bind Obj.promise = some (.pending []))) | throw "watch not pending"
  let .isTrue queue := (inferInstance : Decidable (s.jobs.toList = [job i.handler]))
    | throw "wrong queue"
  match bound : fuel with
  | 0 => throw "empty job budget"
  | n + 1 =>
    match ran : Machine.stepJob (n + 1) s with
    | .ok (some (j, r)) t =>
      let .isTrue correct := (inferInstance : Decidable (j = job i.handler)) | throw "wrong reaction"
      have step : Machine.stepJob (n + 1) s = .ok (some (job i.handler, r)) t := correct ▸ ran
      let ⟨post⟩ ← checkPublic i value t
      let .isTrue report := (inferInstance : Decidable
        (view.reported t.world.state = some (i.slot, value))) | throw "missing live report"
      let .isTrue settled := (inferInstance : Decidable
        ((t.objAt i.promise).bind Obj.promise = some (.fulfilled .undef))) | throw "watch not fulfilled"
      let .isTrue empty := (inferInstance : Decidable (t.jobs = #[])) | throw "remaining jobs"
      let .isTrue clean := (inferInstance : Decidable (t.microtaskErrors = #[])) | throw "unhandled error"
      have drain : Machine.drainJobs (n + 1) (n + 1) s = .ok () t := by
        rw [Machine.drainJobs_of_stepJob step]
        cases n <;> simp [Machine.drainJobs, Machine.stepJob, Machine.finishCheckpoint, empty, clean, M.bind_apply]
      return ⟨t, by
        rw [bound]
        exact ⟨answer, pre, paused, pending, queue, invoke queue step, drain, post, report, settled, empty⟩⟩
    | _ => throw "observer did not run"


def ending (error : Option Val) (s t : State w) : Res w Unit :=
  match error with
  | none => .ok () t
  | some v => .throw v s

/-- On refusal the second state belongs only to an explicit host checkpoint. -/
theorem Delivered.machine {view : Projection w} {value : Val} {error : Option Val}
    (e : Delivered fuel view value i s t)
    (paused : beforeJobs w d fuel p = ending error s s) :
    Machine.runProgram true w d fuel p = ending error s t := by
  have close : Machine.runProgram true w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
    simp only [Machine.runProgram, beforeJobs, M.bind_apply]
    cases link p (initialState w p.regions d) <;> rfl
  rw [close, paused]
  cases error with
  | none => exact e.drain
  | some _ => rfl

def At (w : World) (d : Display) (fuel : Nat) (p : Program) (view : Projection w)
    (error : Option Val) (value : Val) (i : Ids) : Prop :=
  Linked w p i ∧ ∃ s t : State w, beforeJobs w d fuel p = ending error s s ∧
    Delivered fuel view value i s t ∧ Machine.runProgram true w d fuel p = ending error s t

def checkpoint (r : Res w Unit) (error : Option Val) :
    Except String { s : State w // r = ending error s s } :=
  match r, error with
  | .ok () s, none => .ok ⟨s, rfl⟩
  | .throw v s, some expected =>
    if h : v = expected ∧ v.engineError = false then .ok ⟨s, by rw [h.1]; rfl⟩
    else .error "unexpected exception"
  | _, _ => .error "missing checkpoint"

def inspect (w : World) (d : Display) (fuel : Nat) (p : Program) (view : Projection w)
    (error : Option Val) (value : Val) :
    Except String { i : Ids // At w d fuel p view error value i } := do
  let ⟨s, before⟩ ← checkpoint (beforeJobs w d fuel p) error
  let ⟨i, linked⟩ ← linkedIds p view s
  let ⟨t, e⟩ ← checkAt fuel view value i s
  return ⟨i, linked, s, t, before, e, e.machine before⟩

def Checked (w : World) (d : Display) (fuel : Nat) (p : Program) (view : Projection w)
    (error : Option Val) (value : Val) : Prop :=
  ∃ i, At w d fuel p view error value i

def check (w : World) (d : Display) (fuel : Nat) (p : Program) (view : Projection w)
    (error : Option Val) (value : Val) :
    Except String (PLift (Checked w d fuel p view error value)) := do
  let ⟨i, ok⟩ ← inspect w d fuel p view error value
  return ⟨i, ok⟩

def checkPair (w : World) (d : Display) (fuel : Nat) (p q : Program) (view : Projection w)
    (error : Option Val) (value : Val) :
    Except String (PLift (∃ i, At w d fuel p view error value i ∧ At w d fuel q view error value i)) := do
  let ⟨i, left⟩ ← inspect w d fuel p view error value
  let ⟨j, right⟩ ← inspect w d fuel q view error value
  let .isTrue same := (inferInstance : Decidable (i = j)) | throw "different linked identities"
  return ⟨i, left, same.symm ▸ right⟩

end EsmSplit.Approaches.Operations.AwaitDelivery

end

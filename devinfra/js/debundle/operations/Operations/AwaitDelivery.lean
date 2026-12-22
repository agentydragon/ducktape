module

public import Operations.CheckpointSelection
public import Operations.PublicIdentity
public import EsmSplit.CoreJS.AwaitReaction

@[expose] public section

namespace EsmSplit.Approaches.Operations.AwaitDelivery

open CoreJS CoreJS.LinkedBehavior

structure Projection (w : World) where
  answered : w.σ → Option Nat
  reported : w.σ → Option (Nat × Val)

/-- Identity across the two checkpoints, and across a checked pair. -/
structure Ids extends PublicIdentity.Cells where
  watch : Addr
  slot : Nat
  callback : Addr
  promise : Addr
  handler : Addr
  deriving DecidableEq

variable {w : World} {p : Program} {d : Display} {fuel : Nat} {i : Ids} {s t : State w}

def Linked (w : World) (p : Program) (i : Ids) : Prop :=
  ∃ cells, exports w p = some cells ∧ i.toCells.Exported cells "send" "current" ∧
    cells.lookup "watch" = some i.watch

structure Public (i : Ids) (value : Val) (s : State w) : Prop where
  writer : PublicIdentity.Writer i.toCells i.slot i.callback value s
  watch : (s.cellAt i.watch).bind Binding.value = some (.obj i.promise)

def job (handler : Addr) : Job :=
  .reaction .fulfill none (some (.obj handler)) (.num 0)

def reportFrames (env : Env) (name : Name) : List Machine.Frame :=
  [.exprStmt, .stmtsRest env [.expr (.call (.prim (.globalRef "report") []) [.var name])]]

/-- Both the registered closure and the next expression of the paused
activation capture the exported mutable binding. -/
def SavedAt (i : Ids) (s : State w) (env : Env) (name : Name) : Prop :=
  (s.objAt i.handler).bind Obj.code = some (.awaitContinuation (reportFrames env name) i.promise false) ∧
  env.vars.lookup name = some i.current ∧
  PublicIdentity.Captured s i.callback i.current (some name)

def Saved (i : Ids) (s : State w) : Prop :=
  ∃ env name, SavedAt i s env name

def saved (i : Ids) (s : State w) : Except String (PLift (Saved i s)) := do
  match paused : (s.objAt i.handler).bind Obj.code with
  | some (.awaitContinuation
      [.exprStmt, .stmtsRest env [.expr (.call (.prim (.globalRef "report") []) [.var name])]] promise false) =>
    let .isTrue same := (inferInstance : Decidable (promise = i.promise)) | throw "unrelated promise"
    let .isTrue live := (inferInstance : Decidable (env.vars.lookup name = some i.current))
      | throw "different observer cell"
    let ⟨capture⟩ ← PublicIdentity.capture s i.callback i.current (some name)
    return ⟨env, name, same ▸ paused, live, capture⟩
  | _ => throw "missing report continuation"

def linkedIds (p : Program) (view : Projection w) (s : State w) :
    Except String { i : Ids // Linked w p i } := do
  match linked : exports w p with
  | none => throw "entry did not link"
  | some cells =>
    let ⟨pair, pairLinked⟩ ← (PublicIdentity.resolveCells cells "send" "current").mapError
      (fun _ => "missing public binding")
    let ⟨c, ⟨watch⟩⟩ ← PublicIdentity.need (cells.lookup "watch") "missing public binding"
    let some slot := view.answered s.world.state | throw "missing decision"
    let some callback := s.world.handed[slot]? | throw "missing handle"
    let some (.obj promise) := (s.cellAt c).bind Binding.value | throw "missing watch"
    let [.reaction .fulfill none (some (.obj handler)) _] := s.jobs.toList | throw "expected one observer"
    return ⟨⟨pair, c, slot, callback, promise, handler⟩, cells, linked, pairLinked, watch⟩

/-- The saved reporter runs on the tail left by dispatch. Both the
handler call and the resumed activation return the same answer in the
observed final state. -/
def Resumed (fuel : Nat) (i : Ids) (s t : State w) : Prop :=
  ∃ n env name answer, fuel = n + 1 ∧ SavedAt i s env name ∧
    Machine.call (n + 1) (.obj i.handler) .undef [.num 0] { s with jobs := #[] } = .ok answer t ∧
    Machine.asyncActivation (Machine.call n) (Machine.run n) i.promise
      (.ret (.val (.num 0)), reportFrames env name) { s with jobs := #[] } = .ok answer t

structure Delivered (fuel : Nat) (view : Projection w) (value : Val) (i : Ids)
    (s t : State w) : Prop where
  answered : view.answered s.world.state = some i.slot
  before : Public i value s
  pending : (s.objAt i.promise).bind Obj.promise = some (.pending [])
  queue : s.jobs.toList = [job i.handler]
  resumed : Resumed fuel i s t
  drain : Machine.drainJobs fuel fuel s = .ok () t
  after : Public i value t
  reported : view.reported t.world.state = some (i.slot, value)
  settled : (t.objAt i.promise).bind Obj.promise = some (.fulfilled .undef)
  empty : t.jobs = #[]

/-- Delivery preserves the actual callable object in both directions at
the host boundary, even across the reentrant observer call. -/
theorem Delivered.held {view : Projection w} {value : Val}
    (e : Delivered fuel view value i s t) :
    PublicIdentity.Held s i.slot i.callback ∧ PublicIdentity.Held t i.slot i.callback :=
  ⟨PublicIdentity.retained_held e.before.writer.keeps, PublicIdentity.retained_held e.after.writer.keeps⟩

theorem invoke {n : Nat} {actual : Job} {r : Machine.ReactionResult w}
    (paused : Saved i s) (queue : s.jobs.toList = [job i.handler])
    (ran : Machine.stepJob (n + 1) s = .ok (some (actual, r)) t) :
    Resumed (n + 1) i s t := by
  obtain ⟨env, name, saved⟩ := paused
  unfold job at queue
  obtain ⟨_, answer, resumed, _⟩ := (AwaitReaction.stepJob_iff queue saved.1).mp ran
  refine ⟨n, env, name, answer, rfl, saved, ?_, resumed⟩
  rw [AwaitReaction.call_saved (s := { s with jobs := #[] }) (kind := .fulfill)
    (handler := i.handler) (frames := reportFrames env name) (promise := i.promise) saved.1]
  exact resumed

def checkPublic (i : Ids) (value : Val) (s : State w) : Except String (PLift (Public i value s)) := do
  let failure := "different public binding or handle"
  let ⟨obj, v, ⟨writer⟩⟩ ← PublicIdentity.checkWriter i.toCells i.slot s failure
  let ⟨callback⟩ ← PublicIdentity.requireFact (obj = i.callback) failure
  let ⟨current⟩ ← PublicIdentity.requireFact (v = value) failure
  let ⟨watch⟩ ← PublicIdentity.requireFact ((s.cellAt i.watch).bind Binding.value = some (.obj i.promise)) failure
  return ⟨callback ▸ current ▸ writer, watch⟩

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
    | .ok (some (_, _)) t =>
      let ⟨post⟩ ← checkPublic i value t
      let .isTrue report := (inferInstance : Decidable
        (view.reported t.world.state = some (i.slot, value))) | throw "missing live report"
      let .isTrue settled := (inferInstance : Decidable
        ((t.objAt i.promise).bind Obj.promise = some (.fulfilled .undef))) | throw "watch not fulfilled"
      let .isTrue empty := (inferInstance : Decidable (t.jobs = #[])) | throw "remaining jobs"
      let .isTrue clean := (inferInstance : Decidable (t.microtaskErrors = #[])) | throw "unhandled error"
      have drain : Machine.drainJobs (n + 1) (n + 1) s = .ok () t := by
        rw [Machine.drainJobs_of_stepJob ran, Machine.drainJobs_of_empty empty]
        exact Machine.finishCheckpoint_ok_iff.mpr ⟨clean, rfl⟩
      return ⟨t, by
        rw [bound]
        exact ⟨answer, pre, pending, queue, invoke paused queue ran, drain, post, report, settled, empty⟩⟩
    | _ => throw "observer did not run"


def ending (error : Option Val) (s t : State w) : Res w Unit :=
  MachineCheckpoint.ending error s t

/-- On refusal the second state belongs only to an explicit host checkpoint. -/
theorem Delivered.machine {view : Projection w} {value : Val} {error : Option Val}
    (e : Delivered fuel view value i s t)
    (paused : beforeJobs w d fuel p = ending error s s) :
    Machine.runProgram w d fuel p = ending error s t :=
  MachineCheckpoint.of_drain paused e.drain

def At (w : World) (d : Display) (fuel : Nat) (p : Program) (view : Projection w)
    (error : Option Val) (value : Val) (i : Ids) : Prop :=
  Linked w p i ∧ ∃ s t : State w, beforeJobs w d fuel p = ending error s s ∧
    Delivered fuel view value i s t ∧ Machine.runProgram w d fuel p = ending error s t

def checkpoint (r : Res w Unit) (error : Option Val) :
    Except String { s : State w // r = ending error s s } :=
  match MachineCheckpoint.select r error with
  | .ok reached => .ok ⟨reached.paused, reached.hit⟩
  | .error _ =>
    match r, error with
    | .throw .., some _ => .error "unexpected exception"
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

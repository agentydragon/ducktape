module

public import Operations.MachineCheckpoint
public import Operations.UnitTrace
public import EsmSplit.CoreJS.CheckedLink

public section

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior (CheckedLink)

/-- One scheduled machine step, with the unit's allocation region. -/
private def machineUnit (fuel : Nat) (u : LinkedUnit) : M w Flow :=
  inRegion u.id (Machine.execStmt fuel u.env u.stmt)

/-- Trace the actual suspending steps. Stop before draining so that failures
of queued jobs do not get attributed to the last synchronous unit. -/
def machineTrace (fuel count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  traceWith (machineUnit fuel) count units s

/-- Site checks can refuse or record receipts but cannot change a machine step.
A successful replay proves the exact pre-drain trace, including abrupt exits. -/
def replayUnits {α : Type} (fuel : Nat)
    (check : LinkedUnit → State w → Except String (Option α))
    (count : Nat) (units : List LinkedUnit) (s : State w) (sites : Array (Nat × α)) :
    Except String ((r : GraphTrace w) ×' Array (Nat × α) × PLift (machineTrace fuel count units s = r)) := do
  match us : units with
  | [] => return ⟨.normal count s, sites, ⟨by simp [us, machineTrace, traceWith]⟩⟩
  | u :: rest =>
    let site ← check u s
    let sites := site.elim sites (fun a => sites.push (count, a))
    match step : machineUnit fuel u s with
    | .ok _ t =>
      let ⟨out, receipts, ⟨done⟩⟩ ← replayUnits fuel check (count + 1) rest t sites
      return ⟨out, receipts, ⟨by simpa only [us, machineTrace, traceWith, step] using done⟩⟩
    | .unknown why t => return ⟨.stopped count t u (.unknown why), sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩
    | .throw v t => return ⟨.stopped count t u (.threw v), sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩
    | .fuel => return ⟨.stopped count s u .fuel, sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩
    | .violated why => return ⟨.stopped count s u (.violated why), sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩

theorem machineTrace_bind {w : World} (fuel start : Nat) (units : List LinkedUnit) (s : State w)
    (next : M w Unit) :
    (machineTrace fuel start units s).thenRun next =
      (Machine.runUnits fuel units >>= fun _ => next) s := by
  exact traceWith_bind (machineUnit fuel) (Machine.runUnits fuel) rfl
    (by rintro ⟨id, stmt, env⟩ rest; rfl) start units s next

theorem machineTrace_normal {w fuel start units s count final}
    (h : machineTrace (w := w) fuel start units s = .normal count final) :
    Machine.runUnits fuel units s = .ok () final := by
  have same := machineTrace_bind fuel start units s (pure ())
  rw [h] at same
  change Res.ok () final = (Machine.runUnits fuel units >>= pure) s at same
  rw [bind_pure] at same
  exact same.symm

theorem machineTrace_beforeJobs {p w d} (l : CheckedLink p w d) (fuel : Nat) :
    (machineTrace fuel 0 (unitsOf l.linked) l.ready).thenRun (pure ()) =
      beforeJobs w d fuel p := by
  rw [machineTrace_bind]
  change (Machine.runUnits fuel (unitsOf l.linked) >>= pure) l.ready = _
  rw [bind_pure]
  simp only [beforeJobs, M.bind_apply, l.equation]

/-- Only a normal checkpoint accounts for every linked unit. This is
before the FIFO drain, which can itself throw or stop. -/
theorem machineTrace_completed {p w d fuel final} (l : CheckedLink p w d) :
    beforeJobs w d fuel p = .ok () final ↔
      machineTrace fuel 0 (unitsOf l.linked) l.ready = .normal (unitsOf l.linked).length final := by
  rw [← machineTrace_beforeJobs l, GraphTrace.normal_iff]
  constructor
  · rintro ⟨n, trace⟩
    simpa [traceWith_count trace] using trace
  · exact fun trace => ⟨_, trace⟩

/-- A throw during evaluation identifies a failing unit and retains its
state, including any jobs still pending. A linking failure has no trace. -/
theorem machineTrace_threw {p w d fuel value final} (l : CheckedLink p w d) :
    beforeJobs w d fuel p = .throw value final ↔
      ∃ n unit, machineTrace fuel 0 (unitsOf l.linked) l.ready = .stopped n final unit (.threw value) := by
  rw [← machineTrace_beforeJobs l, GraphTrace.throw_iff]

/-- A job is a separate execution phase. A stop there has no failing
module unit, even when that unit registered the suspended activation. -/
@[expose]
def GraphTrace.finish (trace : GraphTrace w) (fuel : Nat) : Res w Unit :=
  trace.thenRun (Machine.drainJobs fuel fuel)

/-- Recover the production result of the exact checked link, including the
remaining FIFO and all saved frames on an abrupt exit during the drain. -/
theorem machineTrace_program {p w d} (link : CheckedLink p w d) (fuel : Nat) :
    (machineTrace fuel 0 (unitsOf link.linked) link.ready).finish fuel =
      Machine.runProgram w d fuel p := by
  rw [GraphTrace.finish, machineTrace_bind]
  simp only [Machine.runProgram, M.bind_apply, link.equation]

/-- Only a normal drain supplies a completed program. A stop in a queued
job has no failing module unit. -/
inductive MachineStartupTraceResult (p : Program) (w : World) (d : Display) (fuel : Nat) where
  | normal (units : Nat) (final : State w)
      (completed : Machine.runProgram w d fuel p = .ok () final)
  | stopped (position : Nat) (unit : LinkedUnit) (reason : GraphTraceStop)
  | drain (reason : GraphTraceStop)

/-- Execute the checked link in its own world. Both reference diagnostics
and deployment certification use this trace when they need a fresh run. -/
def traceStartup {p w d} (link : CheckedLink p w d) (fuel : Nat) : MachineStartupTraceResult p w d fuel :=
  match trace : machineTrace fuel 0 (unitsOf link.linked) link.ready with
  | .stopped position _ unit reason => .stopped position unit reason
  | .normal count paused =>
    match drain : (GraphTrace.normal count paused).finish fuel with
    | .ok () final => .normal count final (by
        rw [← machineTrace_program link, trace]
        exact drain)
    | .unknown why _ => .drain (.unknown why)
    | .fuel => .drain .fuel
    | .violated promise => .drain (.violated promise)
    | .throw value _ => .drain (.threw value)

/-- A job-phase diagnostic requires successful module evaluation and
the reported failure from the production runner at the same bound.
A synchronous failure can leave work queued with the very same reason. -/
theorem traceStartup_drain_iff {p w d fuel} (link : CheckedLink p w d) (reason : GraphTraceStop) :
    traceStartup link fuel = .drain reason ↔
      (∃ paused, beforeJobs w d fuel p = .ok () paused) ∧
      match reason with
      | .unknown why => ∃ final, Machine.runProgram w d fuel p = .unknown why final
      | .threw v => ∃ final, Machine.runProgram w d fuel p = .throw v final
      | .fuel => Machine.runProgram w d fuel p = .fuel
      | .violated promise => Machine.runProgram w d fuel p = .violated promise := by
  rw [← machineTrace_beforeJobs link, ← machineTrace_program link fuel]
  unfold traceStartup
  split
  · rename_i _ _ _ stop trace
    cases stop <;> simp [trace, GraphTrace.thenRun]
  · rename_i count paused trace
    split <;> rename_i drain <;> cases reason <;>
      simp [trace, drain, GraphTrace.thenRun, pure]

/-- A diagnostic without a failing unit covers module evaluation,
even if the following job checkpoint fails. -/
theorem traceStartup_units_iff {p w d fuel} (link : CheckedLink p w d) :
    (∃ paused, beforeJobs w d fuel p = .ok () paused) ↔
      ∀ position unit reason, traceStartup link fuel ≠ .stopped position unit reason := by
  rw [← machineTrace_beforeJobs link]
  unfold traceStartup
  split
  · rename_i position _ unit reason trace
    refine ⟨?_, fun h => False.elim (h position unit reason rfl)⟩
    cases reason <;> simp [trace, GraphTrace.thenRun]
  · rename_i _ _ trace
    split <;> simp [trace, GraphTrace.thenRun, pure]

end EsmSplit.Approaches.Operations

end

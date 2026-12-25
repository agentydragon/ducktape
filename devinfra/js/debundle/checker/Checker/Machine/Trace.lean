module

public import Checker.Machine.Checkpoint
public import Checker.UnitTrace
public import EsmSplit.CoreJS.Modules.CheckedLink

public section

namespace Debundle.Checker

open CoreJS
open CoreJS.LinkedBehavior (CheckedLink)

/-- One scheduled machine step, with the unit's allocation region. -/
private def machineUnit (fuel : Nat) (u : LinkedUnit) : M w Flow :=
  inRegion u.id (Machine.execStmt fuel u.env u.stmt)

/-- Trace the actual suspending steps. Stop before draining so that failures
of queued jobs do not get attributed to the last synchronous unit. -/
def machineTrace (fuel count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  traceWith (machineUnit fuel) count units s

theorem machineTrace_bind {w : World} (fuel start : Nat) (units : List LinkedUnit) (s : State w)
    (next : M w Unit) :
    (machineTrace fuel start units s).thenRun next =
      (Machine.runUnits fuel units >>= fun _ => next) s := by
  exact traceWith_bind (machineUnit fuel) (Machine.runUnits fuel) rfl
    (by rintro ⟨id, stmt, env⟩ rest; rfl) start units s next

theorem machineTrace_beforeJobs {p w d} (l : CheckedLink p w d) (fuel : Nat) :
    (machineTrace fuel 0 (unitsOf l.linked) l.ready).thenRun (pure ()) =
      beforeJobs w d fuel p := by
  rw [machineTrace_bind]
  change (Machine.runUnits fuel (unitsOf l.linked) >>= pure) l.ready = _
  rw [bind_pure]
  simp only [beforeJobs, M.bind_apply, l.equation]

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

end Debundle.Checker

end

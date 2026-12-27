module

public import CoreJS.Equivalence.OrderedRows
public import CoreJS.Equivalence.UnitMatch
public import CoreJS.Machine.Basic
public import CoreJS.Modules.LinkWorld

@[expose] public section

namespace Debundle.Checker.OrderedMachine

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

private theorem inert_step {stmt : Stmt} (idle : stmt.inert = true) (env : Env) (n : Nat) :
    (Machine.execStmt (n+1) env stmt : M w Flow) =
      Machine.run n (.ret (.flow .normal), []) >>= Machine.Ret.flow? := by
  apply Stmt.inertCases (P := fun row => (Machine.execStmt (n+1) env row : M w Flow) =
    (Machine.run n (.ret (.flow .normal), []) >>= Machine.Ret.flow?)) idle <;>
    intros <;> rfl

/-- Inert statements cost two machine ticks (enter and return). -/
theorem filter_inert (n : Nat) (us : List LinkedUnit) (s : State w) (root : s.region = 0) :
    Machine.runUnits (n + 2) us s =
      Machine.runUnits (n + 2) (us.filter fun u => !u.stmt.inert) s := by
  refine OrderedRows.filterInert (Machine.runUnits (n+2)) (Machine.execStmt (n+2)) (fun _ _ => rfl) ?_ us s root
  intro u idle
  rw [inert_step idle u.env (n+1)]
  rfl

open Machine

def activeRows (full : List LinkedUnit) :=
  full.filter fun u => !u.stmt.inert

def active {p : Program} {d : Display} (l : CheckedLink p w d) :=
  activeRows (unitsOf l.linked)

/-- Empty-schedule and first-tick checks see every linked row. The comparison
sees the rows left after removing inert declarations. -/
structure Rows {p : Program} {d : Display} (link : CheckedLink p w d) where
  full : List LinkedUnit
  units : List LinkedUnit
  all_eq : unitsOf link.linked = full
  active_eq : active link = units

def rows {p : Program} {d : Display} (link : CheckedLink p w d) : Rows link :=
  let full := unitsOf link.linked
  ⟨full, activeRows full, rfl, rfl⟩

structure ScheduleRows {p q : Program} (pair : CheckedProbePair p q) where
  before : Rows pair.before
  after : Rows pair.after

def scheduleRows {p q : Program} (pair : CheckedProbePair p q) : ScheduleRows pair :=
  ⟨rows pair.before, rows pair.after⟩

/-- Equality before draining suffices at the very same bound, even when
one of the queued jobs stops or schedules further work. -/
theorem run_eq_of_units {p q : Program} {d : Display} (l : CheckedLink p w d) (r : CheckedLink q w d) {n : Nat}
    (same : Machine.runUnits n (unitsOf l.linked) l.ready = Machine.runUnits n (unitsOf r.linked) r.ready) :
    Machine.runProgram w d n p = Machine.runProgram w d n q := by
  simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, same]

end Debundle.Checker.OrderedMachine

end

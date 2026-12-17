module

public import EsmSplit.CoreJS.HostPromise
public import Operations.NormalExport
public import Operations.TraceObservation

public section

namespace EsmSplit.Approaches.Operations.HostStopCrossing

open CoreJS CoreJS.LinkedBehavior

inductive Initial where
  | tdz
  | undefined

/-- Only a present cell at the specified unresolved read counts. The original
must have exactly the expected initial state; the moved value must be an object. -/
def stoppedBinding {w : World} (initial : Initial) (name : String) (cell : Addr) : Res w Unit → Option Bool
  | .unknown (.unansweredHostRef (.binding key)) s => do
    guard (key == name)
    let binding ← s.cellAt cell
    match initial, binding.value with
    | .tdz, none | .undefined, some .undef => some false
    | _, some (.obj _) => some true
    | _, _ => none
  | _ => none

theorem notAllOutcomes {ps : List HostPromise} {w : World} {a b : Program}
    {initial : Initial} {display : Display} {fuel : Nat} {name : String} {cell : Addr}
    (hw : HostPromise.Worlds ps w)
    (before : stoppedBinding initial name cell (Machine.runProgram w display fuel a) = some false)
    (after : stoppedBinding initial name cell (Machine.runProgram w display fuel b) = some true) :
    ¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds ps) a b := by
  intro eq
  rw [eq w hw display fuel, after] at before
  contradiction

/-- A stopped export cell need not be host-reachable. Only the machine's
full result comparison necessarily observes it. -/
def refute? {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w)
    (initial : Initial) (binding : String) (a b : Program) (exportName : String) (fuel : Nat) :
    Option (PLift (¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds ps) a b)) := do
  let ⟨cell, _⟩ ← NormalExport.sharedAddress? w a b exportName
  if before : stoppedBinding initial binding cell (Machine.runProgram w [] fuel a) = some false then
    if after : stoppedBinding initial binding cell (Machine.runProgram w [] fuel b) = some true then
      return ⟨notAllOutcomes hw before after⟩
  none

open CoreJS.LinkedBehavior.JobObservation

/-- A pending await makes this cell part of the stop observation, even
when the host has not received an object. The two runs may use different
budgets. No drain is assumed after either stop. -/
theorem savedCellMismatch {ps : List HostPromise} {w : World} {a b : Program}
    {d : Display} {n m : Nat} {s t : State w} {why why' : UnknownReason} {cell : Addr}
    {old new : CoreJS.Binding} (hw : HostPromise.Worlds ps w)
    (before : checkpointRun .completed w d n a = .unknown why s)
    (after : checkpointRun .completed w d m b = .unknown why' t)
    (left : savedByAwait s (.cell cell) = true) (right : savedByAwait t (.cell cell) = true)
    (first : s.cellAt cell = some old) (second : t.cellAt cell = some new) (changed : old ≠ new) :
    (¬ ∃ i j obs, Observes (Machine.runProgram w d i a) .stop obs ∧
      Observes (Machine.runProgram w d j b) .stop obs) ∧
    ¬ Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) a b := by
  have apart : ¬ ∃ i j obs, Observes (Machine.runProgram w d i a) .stop obs ∧
      Observes (Machine.runProgram w d j b) .stop obs := by
    rintro ⟨i, j, obs, one, two⟩
    have x := (checkpointRun_savedCell (actual := .stop) (v := .undef) before ⟨rfl, rfl⟩
      left first .stop obs.jobs (obs.retained (.cell cell))).mp ⟨i, obs, one, rfl, rfl⟩
    have y := (checkpointRun_savedCell (actual := .stop) (v := .undef) after ⟨rfl, rfl⟩
      right second .stop obs.jobs (obs.retained (.cell cell))).mp ⟨j, obs, two, rfl, rfl⟩
    exact changed (Sum.inr.inj (Option.some.inj (x.2.2.symm.trans y.2.2)))
  refine ⟨apart, fun same => ?_⟩
  have hit : Observes (Machine.runProgram w d n a) .stop (snapshot s .undef) := by
    change Observes (checkpointRun .completed w d n a) _ _
    rw [before]
    exact ⟨rfl, rfl⟩
  have transferred := (same.2 .stop w hw d _).mp (Machine.Suspending.reaches_iff_run.mpr ⟨n, hit⟩)
  obtain ⟨j, other⟩ := Machine.Suspending.reaches_iff_run.mp transferred
  exact apart ⟨n, j, _, hit, other⟩

end EsmSplit.Approaches.Operations.HostStopCrossing

end

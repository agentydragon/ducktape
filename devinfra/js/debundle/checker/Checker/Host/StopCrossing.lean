module

public import EsmSplit.CoreJS.VisibleFrame
public import EsmSplit.CoreJS.Host.HostPromise
public import Checker.NormalExport
public import Checker.TraceObservation

public section

namespace Debundle.Checker.HostStopCrossing

open CoreJS CoreJS.LinkedBehavior

inductive Initial where
  | tdz
  | undefined

/-- The evidence for a moved initializer must identify the expected
kind of value. A string comparison also checks the exact UTF-16 contents. -/
inductive Published where
  | object
  | string (text : JSString)

/-- Inspect the same cell at the same unanswered binding lookup. Neither
a missing cell nor an unrelated completion witnesses a crossing. -/
@[expose] def stoppedBinding {w : World} (initial : Initial) (published : Published)
    (name : String) (cell : Addr) : Res w Unit → Option Bool
  | .unknown (.unansweredHostRef (.binding key)) s => do
    guard (key == name)
    let binding ← s.cellAt cell
    match initial, published, binding.value with
    | .tdz, _, none | .undefined, _, some .undef => some false
    | _, .object, some (.obj _) => some true
    | _, .string expected, some (.str actual) =>
      guard (actual == expected)
      return true
    | _, _, _ => none
  | _ => none

theorem notAllOutcomes {ps : List HostPromise} {w : World} {a b : Program}
    {initial : Initial} {published : Published} {display : Display} {fuel : Nat} {name : String} {cell : Addr}
    (hw : HostPromise.Worlds ps w)
    (before : stoppedBinding initial published name cell (Machine.runProgram w display fuel a) = some false)
    (after : stoppedBinding initial published name cell (Machine.runProgram w display fuel b) = some true) :
    ¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds ps) a b := by
  intro eq
  rw [eq w hw display fuel, after] at before
  contradiction

/-- A stopped export cell need not be host-reachable. Only the machine's
full result comparison necessarily observes it. -/
def refute? {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w)
    (initial : Initial) (published : Published) (binding : String) (a b : Program) (exportName : String) (fuel : Nat) :
    Option (PLift (¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds ps) a b)) := do
  let ⟨cell, _⟩ ← NormalExport.sharedAddress? w a b exportName
  if before : stoppedBinding initial published binding cell (Machine.runProgram w [] fuel a) = some false then
    if after : stoppedBinding initial published binding cell (Machine.runProgram w [] fuel b) = some true then
      return ⟨notAllOutcomes hw before after⟩
  none

open CoreJS.LinkedBehavior.JobObservation

/-- At a model stop there is no thrown value. Without a handoff only the
built-ins remain reachable, so two states that agree on them look the same.
Their machine results can still distinguish a private cell. -/
theorem quietSnapshot {w : World} {s t : State w} (out : s.out = t.out) (world : s.world = t.world)
    (handed : s.world.handed = #[]) (left : s.jobs = #[]) (right : t.jobs = #[])
    (heap : s.heap[0]? = some builtins ∧ t.heap[0]? = some builtins)
    (cells : s.cells[0]? = some #[] ∧ t.cells[0]? = some #[]) :
    snapshot s .undef = snapshot t .undef := by
  refine snapshot_empty.mpr ⟨out, world, left, ?_⟩ |>.trans (snapshot_empty.mpr ⟨rfl, rfl, right, rfl⟩).symm
  refine view_congr (realm_access heap.1 cells.1 handed) (fun _ zero => zero)
    (by simp [SafeVal, Val.nodes]) (by rw [world]) fun node zero => ?_
  cases node with
  | obj a =>
    change a.region = 0 at zero
    simp only [content, State.objAt, zero, heap.1, heap.2]
  | cell a =>
    change a.region = 0 at zero
    simp only [content, State.cellAt, zero, cells.1, cells.2]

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

end Debundle.Checker.HostStopCrossing

end

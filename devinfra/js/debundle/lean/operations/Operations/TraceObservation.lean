module

public import Operations.GraphReadbackTrace
public import Operations.Reference
public import EsmSplit.CoreJS.JobObservation
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

variable {p : Program} {w : World} {d : Display} {fuel : Nat}

/-- The same traversal supplies the pre-drain checkpoint or the runner's
result. Abrupt exits bypass the drain and retain their pending jobs. -/
@[expose]
def GraphTrace.checkpoint (trace : GraphTrace w) (point : Checkpoint) (n : Nat) : Res w Unit :=
  match point with
  | .beforeDrain => trace.thenRun (pure ())
  | .completed => trace.finish n

@[expose]
def checkpointRun (point : Checkpoint) (w : World) (d : Display) (n : Nat) (p : Program) : Res w Unit :=
  match point with
  | .beforeDrain => beforeJobs w d n p
  | .completed => Machine.runProgram true w d n p

theorem machineTrace_checkpoint (link : CheckedLink p w d) (point : Checkpoint) :
    (machineTrace fuel 0 (unitsOf link.linked) link.ready).checkpoint point fuel =
      checkpointRun point w d fuel p := by
  cases point
  · exact machineTrace_beforeJobs link fuel
  · exact machineTrace_program link fuel

private theorem checkpoint_unique {point : Checkpoint} {n m : Nat}
    (a : checkpointRun point w d n p ≠ .fuel)
    (b : checkpointRun point w d m p ≠ .fuel) :
    checkpointRun point w d n p = checkpointRun point w d m p := by
  cases point with
  | completed => exact Machine.Suspending.Ends.unique ⟨n, rfl, a⟩ ⟨m, rfl, b⟩
  | beforeDrain =>
    have more {i : Nat} (le : i ≤ max n m) (nf : beforeJobs w d i p ≠ .fuel) :
        beforeJobs w d i p = beforeJobs w d (max n m) p := by
      have h : (beforeJobs w d i p).le (beforeJobs w d (max n m) p) :=
        M.le_bind (M.le_refl (link p)) (fun linked =>
          Machine.Suspending.runUnits_le le (unitsOf linked)) (initialState w p.regions d)
      exact h.resolve_left nf
    exact (more (Nat.le_max_left n m) a).trans (more (Nat.le_max_right n m) b).symm

/-- At either checkpoint, one non-exhausted trace decides all normal,
throw and stop observations at that checkpoint across budgets. -/
theorem machineTrace_observesAt (link : CheckedLink p w d) {r : Res w Unit} {point : Checkpoint}
    (run : (machineTrace fuel 0 (unitsOf link.linked) link.ready).checkpoint point fuel = r)
    (done : r ≠ .fuel) (obs : Observation w) :
    (∃ n, ObservesAt point (checkpointRun point w d n p) obs) ↔ ObservesAt point r obs := by
  rw [machineTrace_checkpoint] at run
  subst r
  constructor
  · rintro ⟨n, seen⟩
    rw [checkpoint_unique done seen.not_fuel]
    exact seen
  · exact fun seen => ⟨fuel, seen⟩

/-- A normal report always keeps the exact state. Only the completed
checkpoint discharges the empty-queue obligation by running the drain. -/
theorem machineTrace_normalAt (link : CheckedLink p w d) {s : State w} (point : Checkpoint) :
    ObservesAt point ((machineTrace fuel 0 (unitsOf link.linked) link.ready).checkpoint point fuel)
      (.normal s) ↔ checkpointRun point w d fuel p = .ok () s := by
  rw [machineTrace_checkpoint]
  refine ⟨fun h => h.1, fun h => ⟨h, ?_⟩⟩
  rintro rfl
  exact Machine.Suspending.normal_empty h

/-- A staged live read fixes the pre-drain observation at any sufficient
bound. In particular a throwing startup still roots its queued work.
No post-drain equivalence follows just from observing a live cell. -/
theorem StartupTraceReadback.observes {module name addr final ending reading}
    (checked : StartupTraceReadback (w := w) p d fuel module name addr final ending reading)
    (obs : Observation w) :
    (∃ n, ObservesAt .beforeDrain (beforeJobs w d n p) obs) ↔
      ObservesAt .beforeDrain (match ending with
        | .ok () => .ok () final
        | .error value => .throw value final) obs := by
  obtain ⟨target, _, _, _, trace, run, _⟩ := checked
  cases ending with
  | ok u =>
    cases u
    exact machineTrace_observesAt target (point := .beforeDrain) (trace.trans run) (by simp) obs
  | error _ =>
    exact machineTrace_observesAt target (point := .beforeDrain) (trace.trans run) (by simp) obs

/-- A completed diagnostic decides every abrupt observation of this program,
even if another run used a different budget. This includes a stop during a
resumption and the jobs still pending at the point where it stopped. -/
theorem machineTrace_observes (link : CheckedLink p w d) {r : Res w Unit}
    (run : (machineTrace fuel 0 (unitsOf link.linked) link.ready).finish fuel = r)
    (done : r ≠ .fuel) (exit : Exit) (obs : Snapshot w) :
    (∃ n, Observes (Machine.runProgram true w d n p) exit obs) ↔ Observes r exit obs := by
  exact machineTrace_observesAt link (point := .completed) run done (.abrupt exit obs)

/-- A queued continuation keeps every cell referenced by its saved frames.
In particular a different write to that cell changes the stop observation
even if output, host state and the FIFO of handler addresses all agree. -/
theorem machineTrace_pendingCell (link : CheckedLink p w d) {s : State w} {why : UnknownReason}
    (stopped : (machineTrace fuel 0 (unitsOf link.linked) link.ready).finish fuel = .unknown why s)
    {kind capability handler arg obj frames promise rejected frame cell binding}
    (queued : Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs)
    (found : s.objAt handler = some obj)
    (saved : obj.code = some (.awaitContinuation frames promise rejected))
    (paused : frame ∈ frames) (capture : HeapNode.cell cell ∈ Frame.nodes frame)
    (live : s.cellAt cell = some binding) (exit : Exit) (jobs : Array Job) (expected : CoreJS.Binding) :
    (∃ n obs, Observes (Machine.runProgram true w d n p) exit obs ∧
      obs.jobs = jobs ∧ obs.retained (.cell cell) = some (.inr expected)) ↔
    exit = .stop ∧ jobs = s.jobs ∧ expected = binding := by
  have read := snapshot_pendingCell queued found saved paused capture live .undef
  constructor
  · rintro ⟨n, obs, seen, queue, value⟩
    obtain ⟨rfl, rfl⟩ := (machineTrace_observes link stopped (by simp) exit obs).mp ⟨n, seen⟩
    rw [read] at value
    exact ⟨rfl, queue.symm, (Sum.inr.inj (Option.some.inj value)).symm⟩
  · rintro ⟨rfl, rfl, rfl⟩
    refine ⟨fuel, snapshot s .undef, ?_, rfl, read⟩
    rw [← machineTrace_program link, stopped]
    exact ⟨rfl, rfl⟩

end EsmSplit.Approaches.Operations

end

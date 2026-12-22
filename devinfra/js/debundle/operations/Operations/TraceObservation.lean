module

public import Operations.Machine.Trace
public import EsmSplit.CoreJS.Observation.JobObservation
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
  | .completed => Machine.runProgram w d n p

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

/-- A non-exhausted run fixes every observation at this checkpoint across budgets. -/
theorem checkpointRun_observesAt {r : Res w Unit} {point : Checkpoint}
    (run : checkpointRun point w d fuel p = r) (done : r ≠ .fuel) (obs : Observation w) :
    (∃ n, ObservesAt point (checkpointRun point w d n p) obs) ↔ ObservesAt point r obs := by
  subst r
  constructor
  · rintro ⟨n, seen⟩
    rw [checkpoint_unique done seen.not_fuel]
    exact seen
  · exact fun seen => ⟨fuel, seen⟩

/-- An abrupt observation fixes the FIFO and the contents of any node
retained by its jobs across budgets. The node can be a saved object or a
cell reached through it, even when no frame names that cell directly. -/
theorem checkpointRun_retained {point : Checkpoint} {r : Res w Unit} {actual : Exit}
    {s : State w} {v : Val} {node : HeapNode}
    (run : checkpointRun point w d fuel p = r) (seen : Observes r actual (snapshot s v))
    (kept : Retained s node) (exit : Exit) (jobs : Array Job) (expected : Option (Obj ⊕ CoreJS.Binding)) :
    (∃ n obs, Observes (checkpointRun point w d n p) exit obs ∧
      obs.jobs = jobs ∧ obs.retained node = expected) ↔
    exit = actual ∧ jobs = s.jobs ∧ expected = content s node := by
  have read := kept.read v
  constructor
  · rintro ⟨n, obs, other, queue, value⟩
    have recorded : ObservesAt point r (.abrupt actual (snapshot s v)) := seen
    have fixed : Observes r exit obs :=
      (checkpointRun_observesAt run recorded.not_fuel (.abrupt exit obs)).mp ⟨n, other⟩
    have same : exit = actual ∧ obs = snapshot s v := by
      cases r <;> simp only [Observes] at seen fixed
      all_goals first | contradiction | exact ⟨fixed.1.trans seen.1.symm, fixed.2.symm.trans seen.2⟩
    rw [same.2] at queue value
    exact ⟨same.1, queue.symm, value.symm.trans read⟩
  · rintro ⟨rfl, rfl, rfl⟩
    refine ⟨fuel, snapshot s v, ?_, rfl, read⟩
    rw [run]
    exact seen

/-- A direct capture in any queued await frame fixes the observed binding
at either checkpoint. Keep the address, mutability and initialization
state, including a write made after enqueueing. -/
theorem checkpointRun_savedCell {point : Checkpoint} {r : Res w Unit} {actual : Exit}
    {s : State w} {v : Val} {cell : Addr} {binding : CoreJS.Binding}
    (run : checkpointRun point w d fuel p = r) (seen : Observes r actual (snapshot s v))
    (capture : savedByAwait s (.cell cell) = true) (live : s.cellAt cell = some binding)
    (exit : Exit) (jobs : Array Job) (expected : Option (Obj ⊕ CoreJS.Binding)) :
    (∃ n obs, Observes (checkpointRun point w d n p) exit obs ∧
      obs.jobs = jobs ∧ obs.retained (.cell cell) = expected) ↔
    exit = actual ∧ jobs = s.jobs ∧ expected = some (.inr binding) := by
  simpa only [content, live, Option.map_some] using
    checkpointRun_retained run seen (.ofSaved capture) exit jobs expected

/-- At either checkpoint, one non-exhausted trace decides all normal,
throw and stop observations at that checkpoint across budgets. -/
theorem machineTrace_observesAt (link : CheckedLink p w d) {r : Res w Unit} {point : Checkpoint}
    (run : (machineTrace fuel 0 (unitsOf link.linked) link.ready).checkpoint point fuel = r)
    (done : r ≠ .fuel) (obs : Observation w) :
    (∃ n, ObservesAt point (checkpointRun point w d n p) obs) ↔ ObservesAt point r obs := by
  rw [machineTrace_checkpoint] at run
  exact checkpointRun_observesAt run done obs

/-- A normal report always keeps the exact state. Only the completed
checkpoint discharges the empty-queue obligation by running the drain. -/
theorem machineTrace_normalAt (link : CheckedLink p w d) {s : State w} (point : Checkpoint) :
    ObservesAt point ((machineTrace fuel 0 (unitsOf link.linked) link.ready).checkpoint point fuel)
      (.normal s) ↔ checkpointRun point w d fuel p = .ok () s := by
  rw [machineTrace_checkpoint]
  refine ⟨fun h => h.1, fun h => ⟨h, ?_⟩⟩
  rintro rfl
  exact Machine.Suspending.normal_empty h

/-- A completed diagnostic decides every abrupt observation of this program,
even if another run used a different budget. This includes a stop during a
resumption and the jobs still pending at the point where it stopped. -/
theorem machineTrace_observes (link : CheckedLink p w d) {r : Res w Unit}
    (run : (machineTrace fuel 0 (unitsOf link.linked) link.ready).finish fuel = r)
    (done : r ≠ .fuel) (exit : Exit) (obs : Snapshot w) :
    (∃ n, Observes (Machine.runProgram w d n p) exit obs) ↔ Observes r exit obs := by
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
    (∃ n obs, Observes (Machine.runProgram w d n p) exit obs ∧
      obs.jobs = jobs ∧ obs.retained (.cell cell) = some (.inr expected)) ↔
    exit = .stop ∧ jobs = s.jobs ∧ expected = binding := by
  have direct : savedByAwait s (.cell cell) = true := savedByAwait_iff.mpr
    ⟨_, _, _, _, _, _, _, _, queued, found, saved, List.mem_flatMap.mpr ⟨frame, paused, capture⟩⟩
  rw [machineTrace_program link] at stopped
  simpa only [checkpointRun, Option.some.injEq, Sum.inr.injEq] using
    checkpointRun_savedCell (point := .completed) (actual := .stop) (v := .undef) stopped
      ⟨rfl, rfl⟩ direct live exit jobs (some (.inr expected))

end EsmSplit.Approaches.Operations

end

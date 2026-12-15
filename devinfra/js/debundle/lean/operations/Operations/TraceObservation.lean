module

public import Operations.Reference
public import EsmSplit.CoreJS.JobObservation
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

variable {p : Program} {w : World} {d : Display} {fuel : Nat}

/-- A completed diagnostic decides every abrupt observation of this program,
even if another run used a different budget. This includes a stop during a
resumption and the jobs still pending at the point where it stopped. -/
theorem machineTrace_observes (link : CheckedLink p w d) {r : Res w Unit}
    (run : (machineTrace fuel 0 (unitsOf link.linked) link.ready).finish fuel = r)
    (done : r ≠ .fuel) (exit : Exit) (obs : Snapshot w) :
    (∃ n, Observes (Machine.runProgram true w d n p) exit obs) ↔ Observes r exit obs := by
  rw [machineTrace_program] at run
  constructor
  · rintro ⟨n, seen⟩
    have finished : Machine.runProgram true w d n p ≠ .fuel := by
      intro exhausted
      rw [exhausted] at seen
      exact seen
    have actual : Machine.Suspending.Ends w d p r := ⟨fuel, run, done⟩
    rw [actual.unique ⟨n, rfl, finished⟩]
    exact seen
  · exact fun seen => ⟨fuel, by rw [run]; exact seen⟩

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
  have root : Retained s (.obj handler) :=
    .root queued (by simp [Job.nodes, Val.nodes])
  have kept : Retained s (.cell cell) := root.edge (.obj found (by
    have member : HeapNode.cell cell ∈ frames.flatMap Frame.nodes := List.mem_flatMap.mpr ⟨frame, paused, capture⟩
    simp [Obj.nodes, saved, Code.nodes, member]))
  have read : (snapshot s .undef).retained (.cell cell) = some (.inr binding) := by
    change retainedView s _ = _
    rw [retainedView, ite_eq_left kept]
    simp [content, live]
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

module

public import EsmSplit.CoreJS.Observation.HostObservation

@[expose] public section

/-!
Observations at a checkpoint, including abrupt exits during a job. The queue
records order, multiplicity and scalar arguments. Its pointers also
retain heap nodes, including binding cells captured by a handler.
This compares saved work without running it.
-/

namespace CoreJS

namespace LinkedBehavior.JobObservation

variable {W : World}

/-- A suspended frame may keep an object, such as the callee of a call
whose argument awaits. Follow further edges from that object with `Retained.edge`. -/
theorem Retained.ofAwaitFrame {s : State W} {kind capability handler arg obj frames promise rejected node}
    (queued : Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs)
    (found : s.objAt handler = some obj)
    (saved : obj.code = some (.awaitContinuation frames promise rejected))
    (member : node ∈ frames.flatMap Frame.nodes) : Retained s node := by
  have root : Retained s (.obj handler) := .root queued (by simp [Job.nodes, Val.nodes])
  exact root.edge (.obj found (by simp [Obj.nodes, saved, Code.nodes, member]))

/-- Reading a retained node observes its contents at the exit, even when
the job was enqueued before the last write. -/
theorem Retained.read {s : State W} {node : HeapNode} (kept : Retained s node) (v : Val) :
    (snapshot s v).retained node = content s node := by
  change retainedView s node = _
  rw [retainedView, ite_eq_left kept]

theorem snapshot_pendingCell {s : State W} {kind capability handler arg obj frames promise rejected frame cell binding}
    (queued : Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs)
    (found : s.objAt handler = some obj)
    (saved : obj.code = some (.awaitContinuation frames promise rejected))
    (paused : frame ∈ frames) (capture : HeapNode.cell cell ∈ Frame.nodes frame)
    (live : s.cellAt cell = some binding) (v : Val) :
    (snapshot s v).retained (.cell cell) = some (.inr binding) := by
  have kept : Retained s (.cell cell) :=
    .ofAwaitFrame queued found saved (List.mem_flatMap.mpr ⟨frame, paused, capture⟩)
  rw [kept.read]
  simp [content, live]

end LinkedBehavior.JobObservation
end CoreJS

end

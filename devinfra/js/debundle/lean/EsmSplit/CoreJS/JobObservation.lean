module

public import EsmSplit.CoreJS.HostObservation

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
variable {point : Checkpoint} {r : Res W Unit} {obs : Observation W}

theorem snapshot_pendingCell {s : State W} {kind capability handler arg obj frames promise rejected frame cell binding}
    (queued : Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs)
    (found : s.objAt handler = some obj)
    (saved : obj.code = some (.awaitContinuation frames promise rejected))
    (paused : frame ∈ frames) (capture : HeapNode.cell cell ∈ Frame.nodes frame)
    (live : s.cellAt cell = some binding) (v : Val) :
    (snapshot s v).retained (.cell cell) = some (.inr binding) := by
  have root : Retained s (.obj handler) :=
    .root queued (by simp [Job.nodes, Val.nodes])
  have kept : Retained s (.cell cell) := root.edge (.obj found (by
    have member : HeapNode.cell cell ∈ frames.flatMap Frame.nodes := List.mem_flatMap.mpr ⟨frame, paused, capture⟩
    simp [Obj.nodes, saved, Code.nodes, member]))
  change retainedView s _ = _
  rw [retainedView, ite_eq_left kept]
  simp [content, live]

/-- Legacy model stops do not constrain the FIFO. Only embed a legacy
stop as an empty snapshot if this particular stop has no queued work. -/
theorem stop_empty {out world view}
    (empty : ∀ why s, r = .unknown why s → s.jobs = #[]) :
    ObservesAt point r (.abrupt .stop ⟨out, world, view, #[], fun _ => none⟩) ↔
      r.StopsWith out world view := by
  cases r with
  | throw v s => cases v <;> simp [ObservesAt, Observes, Val.engineError, snapshot_empty, Res.StopsWith, and_assoc]
  | unknown why s => simp [ObservesAt, Observes, snapshot_empty, Res.StopsWith, empty why s rfl, and_assoc]
  | _ => simp [ObservesAt, Observes, Res.StopsWith]

/-- Only the engine-error branch of the original stop observer requires
an empty queue. A model stop can still have pending jobs. -/
theorem engine_empty {s : State W} {kind msg out world view} :
    Observes (.throw (.error kind msg) s) .stop ⟨out, world, view, #[], fun _ => none⟩ ↔
      (Res.throw (.error kind msg) s : Res W Unit).StopsWith out world view := by
  simp [Observes, Val.engineError, snapshot_empty, Res.StopsWith, and_assoc]

end LinkedBehavior.JobObservation
end CoreJS

end

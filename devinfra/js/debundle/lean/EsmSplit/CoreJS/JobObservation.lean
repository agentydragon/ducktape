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

/-- A suspended frame may keep an object, such as the callee of a call
whose argument awaits. Follow further edges from that object with `Retained.edge`. -/
theorem Retained.ofAwaitFrame {s : State W} {kind capability handler arg obj frames promise rejected node}
    (queued : Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs)
    (found : s.objAt handler = some obj)
    (saved : obj.code = some (.awaitContinuation frames promise rejected))
    (member : node ∈ frames.flatMap Frame.nodes) : Retained s node := by
  have root : Retained s (.obj handler) := .root queued (by simp [Job.nodes, Val.nodes])
  exact root.edge (.obj found (by simp [Obj.nodes, saved, Code.nodes, member]))

/-- To exclude a node from the retained heap it suffices to exclude it from
a closed set containing every queued job's roots. -/
theorem Retained.envelope {s : State W} {node} {A : HeapNode → Prop} (kept : Retained s node)
    (roots : ∀ j ∈ s.jobs, ∀ n ∈ j.nodes, A n)
    (closed : ∀ a b, A a → Edge s a b → A b) : A node := by
  induction kept with
  | root queued member => exact roots _ queued _ member
  | edge _ edge ih => exact closed _ _ ih edge

theorem snapshot_pendingCell {s : State W} {kind capability handler arg obj frames promise rejected frame cell binding}
    (queued : Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs)
    (found : s.objAt handler = some obj)
    (saved : obj.code = some (.awaitContinuation frames promise rejected))
    (paused : frame ∈ frames) (capture : HeapNode.cell cell ∈ Frame.nodes frame)
    (live : s.cellAt cell = some binding) (v : Val) :
    (snapshot s v).retained (.cell cell) = some (.inr binding) := by
  have kept : Retained s (.cell cell) :=
    .ofAwaitFrame queued found saved (List.mem_flatMap.mpr ⟨frame, paused, capture⟩)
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

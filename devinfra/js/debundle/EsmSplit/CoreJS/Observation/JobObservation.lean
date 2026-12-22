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

/-- Inspect the frames of a queued await handler without dispatching it.
The queue can retain handlers that execution will never reach. -/
def awaitNodes (s : State W) : Job → List HeapNode
  | .reaction _ _ (some (.obj handler)) _ =>
    match (s.objAt handler).bind Obj.code with
    | some (.awaitContinuation frames _ _) => frames.flatMap Frame.nodes
    | _ => []
  | _ => []

/-- Direct references from saved frames, anywhere in the FIFO. This does
not search through a saved callee or receiver for further references. -/
def savedByAwait (s : State W) (node : HeapNode) : Bool :=
  s.jobs.toList.any fun job => (awaitNodes s job).contains node

/-- Both fulfillment and rejection retain their saved frames. The queue
entry and handler must come from the same state as the observation. -/
theorem savedByAwait_iff {s : State W} {node : HeapNode} :
    savedByAwait s node = true ↔
      ∃ kind capability handler arg obj frames promise rejected,
        Job.reaction kind capability (some (.obj handler)) arg ∈ s.jobs ∧
        s.objAt handler = some obj ∧
        obj.code = some (.awaitContinuation frames promise rejected) ∧
        node ∈ frames.flatMap Frame.nodes := by
  simp only [savedByAwait, List.any_eq_true, List.contains_iff_mem, Array.mem_toList_iff]
  constructor
  · rintro ⟨job, queued, member⟩
    cases job with
    | reaction kind capability handler arg =>
      cases handler with
      | some val =>
        cases val with
        | obj handler =>
          simp only [awaitNodes] at member
          split at member
          · rename_i frames promise rejected code
            obtain ⟨obj, found, saved⟩ := Option.bind_eq_some_iff.mp code
            exact ⟨kind, capability, handler, arg, obj, frames, promise, rejected, queued, found, saved, member⟩
          · simp at member
        | _ => simp [awaitNodes] at member
      | none => simp [awaitNodes] at member
    | _ => simp [awaitNodes] at member
  · rintro ⟨kind, capability, handler, arg, obj, frames, promise, rejected, queued, found, saved, member⟩
    exact ⟨_, queued, by simpa only [awaitNodes, found, Option.bind_some, saved] using member⟩

theorem Retained.ofSaved {s : State W} {node : HeapNode} (hit : savedByAwait s node = true) :
    Retained s node := by
  obtain ⟨_, _, _, _, _, _, _, _, queued, found, saved, member⟩ := savedByAwait_iff.mp hit
  exact .ofAwaitFrame queued found saved member

/-- Reading a retained node observes its contents at the exit, even when
the job was enqueued before the last write. -/
theorem Retained.read {s : State W} {node : HeapNode} (kept : Retained s node) (v : Val) :
    (snapshot s v).retained node = content s node := by
  change retainedView s node = _
  rw [retainedView, ite_eq_left kept]

/-- To exclude a node from the retained heap it suffices to exclude it from
a closed set containing every queued job's roots. -/
theorem Retained.envelope {s : State W} {node} {A : HeapNode → Prop} (kept : Retained s node)
    (roots : ∀ j ∈ s.jobs, ∀ n ∈ j.nodes, A n)
    (closed : ∀ a b, A a → Edge s a b → A b) : A node := by
  induction kept with
  | root queued member => exact roots _ queued _ member
  | edge _ edge ih => exact closed _ _ ih edge

/-- Replay the reachability proof from the same FIFO. The envelope must
contain every queued root and be closed under source edges, including the
edges from an await handler to its saved frames and their captures. -/
theorem Retained.transport {s t : State W} {node : HeapNode} {A : HeapNode → Prop}
    (kept : Retained s node) (jobs : s.jobs = t.jobs)
    (roots : ∀ j ∈ s.jobs, ∀ n ∈ j.nodes, A n)
    (closed : ∀ a b, A a → Edge s a b → A b)
    (edges : ∀ {a b}, A a → Edge s a b → Edge t a b) : Retained t node := by
  induction kept with
  | root member ptr => exact .root (jobs ▸ member) ptr
  | edge prev step ih => exact ih.edge (edges (prev.envelope roots closed) step)

/-- Retained views agree if the same nodes are reachable and the live
contents at those nodes agree. Unreachable slots need not match. -/
theorem retainedView_congr {s t : State W}
    (nodes : ∀ n, Retained s n ↔ Retained t n)
    (contents : ∀ n, Retained s n → content s n = content t n) :
    retainedView s = retainedView t := by
  funext n
  by_cases kept : Retained s n
  · rw [retainedView, retainedView, ite_eq_left kept, ite_eq_left ((nodes n).mp kept)]
    exact contents n kept
  · rw [retainedView, retainedView, ite_eq_right kept, ite_eq_right (mt (nodes n).mpr kept)]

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

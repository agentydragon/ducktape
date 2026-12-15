module

public import EsmSplit.CoreJS.ThrowEquivalent

@[expose] public section

/-!
Extra observations for synchronous exits with queued jobs. The queue
records order, multiplicity and scalar arguments. Its pointers also
retain heap nodes, including binding cells captured by a handler.
This compares saved work without running it.
-/

namespace CoreJS

def Job.nodes : Job → List HeapNode
  | .reaction _ capability handler argument =>
    capability.toList.flatMap PromiseCapability.nodes ++ handler.toList.flatMap Val.nodes ++ argument.nodes
  | .resolveThenable promise thenable then_ => .obj promise :: (thenable.nodes ++ then_.nodes)
  | .microtask callback => callback.nodes

namespace LinkedBehavior.JobObservation

variable {W : World}

/-- The same edges as the synchronous view, with each queued job as a root. -/
inductive Retained (s : State W) : HeapNode → Prop where
  | root {job node} : job ∈ s.jobs → node ∈ job.nodes → Retained s node
  | edge {a b} : Retained s a → Edge s a b → Retained s b

open Classical in
noncomputable def retainedView (s : State W) (node : HeapNode) : Option (Obj ⊕ Binding) :=
  if Retained s node then content s node else none

theorem retainedView_empty {s : State W} (empty : s.jobs = #[]) :
    retainedView s = fun _ => none := by
  have absent {node} (h : Retained s node) : False := by
    induction h with
    | root mem _ => simp [empty] at mem
    | edge _ _ ih => exact ih
  funext node
  exact ite_eq_right absent

/-- Keep synchronous roots and job roots separate. A host can distinguish
a handed object from one that is only reachable by a future callback. -/
structure Snapshot (W : World) where
  out : Array String
  world : Host W
  visible : HeapNode → Option (Obj ⊕ Binding)
  jobs : Array Job
  retained : HeapNode → Option (Obj ⊕ Binding)

noncomputable def snapshot (s : State W) (v : Val) : Snapshot W :=
  ⟨s.out, s.world, View s v, s.jobs, retainedView s⟩

theorem snapshot_empty {s : State W} {v : Val} {out world view} :
    snapshot s v = ⟨out, world, view, #[], fun _ => none⟩ ↔
      s.out = out ∧ s.world = world ∧ s.jobs = #[] ∧ View s v = view := by
  simp only [snapshot, Snapshot.mk.injEq]
  exact ⟨fun ⟨a, b, c, d, _⟩ => ⟨a, b, d, c⟩, fun ⟨a, b, d, c⟩ => ⟨a, b, c, d, retainedView_empty d⟩⟩

/-- A user throw carries its value. A stop carries neither the model's
diagnostic text nor an engine-specific message. -/
inductive Exit where
  | user (value : Val)
  | stop

def Observes (r : Res W Unit) (exit : Exit) (obs : Snapshot W) : Prop :=
  match r with
  | .throw v s => exit = (if v.engineError then .stop else .user v) ∧ snapshot s v = obs
  | .unknown _ s => exit = .stop ∧ snapshot s .undef = obs
  | _ => False

/-- Before the drain even a normal result may have pending work.
A completed run can still have pending work on an abrupt exit. -/
inductive Checkpoint where
  | beforeDrain
  | completed

/-- Normal observations retain the entire state, as required by normal
equivalence. Abrupt observations keep exactly the two rooted heap views. -/
inductive Observation (W : World) where
  | normal (final : State W)
  | abrupt (exit : Exit) (effects : Snapshot W)

def Observation.jobs : Observation W → Array Job
  | .normal s => s.jobs
  | .abrupt _ effects => effects.jobs

def ObservesAt (point : Checkpoint) (r : Res W Unit) : Observation W → Prop
  | .normal s => r = .ok () s ∧ (point = .completed → s.jobs = #[])
  | .abrupt exit effects => Observes r exit effects

variable {point : Checkpoint} {r : Res W Unit} {obs : Observation W}

theorem ObservesAt.not_fuel (seen : ObservesAt point r obs) : r ≠ .fuel := by
  rintro rfl
  cases obs <;> simp [ObservesAt, Observes] at seen

theorem ObservesAt.not_violated (seen : ObservesAt point r obs) (promise : String) :
    r ≠ .violated promise := by
  rintro rfl
  cases obs <;> simp [ObservesAt, Observes] at seen

/-- Equality of the recorded FIFO is array equality, not membership:
even a duplicate of an already queued job is observable. -/
theorem ObservesAt.jobs (seen : ObservesAt point r obs) :
    match r with
    | .ok _ s | .throw _ s | .unknown _ s => obs.jobs = s.jobs
    | _ => False := by
  cases obs with
  | normal s => obtain ⟨rfl, _⟩ := seen; rfl
  | abrupt exit effects =>
    cases r <;> simp only [ObservesAt, Observes] at seen
    all_goals first | contradiction | exact congrArg Snapshot.jobs seen.2.symm

/-- The same queued activation retains its captures for a throw, an engine
error or a model stop, regardless of the synchronous roots. -/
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

def Reaches (w : World) (d : Display) (p : Program) (exit : Exit) (obs : Snapshot w) : Prop :=
  ∃ n, Observes (runProgram w d n p) exit obs

theorem reaches_iff {w : World} {d : Display} {p : Program} {r : Res w Unit}
    (done : Ends w d p r) {exit obs} :
    Reaches w d p exit obs ↔ Observes r exit obs := by
  constructor
  · rintro ⟨n, seen⟩
    have nf : runProgram w d n p ≠ .fuel := by
      intro fuel
      rw [fuel] at seen
      exact seen
    rw [done.unique ⟨n, rfl, nf⟩]
    exact seen
  · obtain ⟨n, run, _⟩ := done
    exact fun seen => ⟨n, by rw [run]; exact seen⟩

/-- Preserve all existing obligations. In particular an unknown with
pending jobs is still observable as an ordinary stop, whereas an engine
error with pending jobs is absent from the old stop relation. -/
def Equivalent (worlds : World → Prop) (a b : Program) : Prop :=
  Strength.upToStop.Holds worlds a b ∧
  ∀ w, worlds w → ∀ d exit (obs : Snapshot w), obs.jobs ≠ #[] →
    (Reaches w d a exit obs ↔ Reaches w d b exit obs)

/-- With an empty FIFO the user observation is exactly the existing one. -/
theorem user_empty {w : World} {d : Display} {p : Program} {v : Val} {out world view} :
    Reaches w d p (.user v) ⟨out, world, view, #[], fun _ => none⟩ ↔
      ThrowsWith w d p v out world view := by
  constructor
  · rintro ⟨n, seen⟩
    cases run : runProgram w d n p with
    | throw x t =>
      rw [run] at seen
      simp only [Observes, snapshot_empty] at seen
      split at seen
      · cases seen.1
      · rename_i user
        cases seen.1
        exact ⟨Bool.eq_false_iff.mpr user, n, t, run, seen.2⟩
    | _ => simp [run, Observes] at seen
  · rintro ⟨user, n, t, run, effects⟩
    exact ⟨n, by rw [run]; exact ⟨by simp [user], snapshot_empty.mpr effects⟩⟩

/-- Only the engine-error branch of the original stop observer requires
an empty queue. A model stop can still have pending jobs. -/
theorem engine_empty {s : State W} {kind msg out world view} :
    Observes (.throw (.error kind msg) s) .stop ⟨out, world, view, #[], fun _ => none⟩ ↔
      (Res.throw (.error kind msg) s : Res W Unit).StopsWith out world view := by
  simp [Observes, Val.engineError, snapshot_empty, Res.StopsWith, and_assoc]

/-- Only abrupt and unknown results need a queue premise. Normal results
already compare the full final state. -/
def EmptyAtExit (worlds : World → Prop) (p : Program) : Prop :=
  ∀ w, worlds w → ∀ d n, match runProgram w d n p with
    | .throw _ t | .unknown _ t => t.jobs = #[]
    | _ => True

private theorem absent {worlds : World → Prop} {p : Program} (empty : EmptyAtExit worlds p)
    {w : World} (hw : worlds w) {d exit} {obs : Snapshot w} (pending : obs.jobs ≠ #[]) :
    ¬ Reaches w d p exit obs := by
  rintro ⟨n, seen⟩
  have noJobs := empty w hw d n
  cases run : runProgram w d n p <;> simp only [run, Observes] at seen noJobs
  all_goals first | contradiction | exact pending ((congrArg Snapshot.jobs seen.2).symm.trans noJobs)

theorem equivalent_of_empty {worlds : World → Prop} {a b : Program}
    (left : EmptyAtExit worlds a) (right : EmptyAtExit worlds b) :
    Equivalent worlds a b ↔ Strength.upToStop.Holds worlds a b := by
  refine ⟨And.left, fun h => ⟨h, ?_⟩⟩
  intro w hw d exit obs pending
  exact iff_of_false (absent left hw pending) (absent right hw pending)

theorem of_allOutcomes {worlds : World → Prop} {a b : Program}
    (h : ScheduleEquivalent .allOutcomes worlds a b) : Equivalent worlds a b := by
  refine ⟨⟨preserves_of_runs h, stopEquivalent_of_runs h⟩, ?_⟩
  intro w hw d exit obs _
  simp only [Reaches, h w hw d]

end LinkedBehavior.JobObservation
end CoreJS

end

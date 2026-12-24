module

public import EsmSplit.CoreJS.Footprint.HeapGraph

@[expose] public section

/-! Shared observations of exits, host effects and heap reachable by the host or queued jobs. -/

namespace CoreJS

variable {W : World}

def Job.nodes : Job → List HeapNode
  | .reaction _ capability handler argument =>
    capability.toList.flatMap PromiseCapability.nodes ++ handler.toList.flatMap Val.nodes ++ argument.nodes
  | .resolveThenable promise thenable then_ => .obj promise :: (thenable.nodes ++ then_.nodes)
  | .microtask callback => callback.nodes

namespace LinkedBehavior

/-- What a heap node holds. -/
def content (s : State W) : HeapNode → Option (Obj ⊕ Binding)
  | .obj a => (s.objAt a).map .inl
  | .cell a => (s.cellAt a).map .inr

/-- The nodes any later code can reach after an uncaught `v`: the built-ins and
the global object (heap region 0), the handed objects, the thrown value, and
everything they point to. A callback installed on a prototype stays callable. -/
inductive Exposed (s : State W) (v : Val) : HeapNode → Prop where
  | realm {node : HeapNode} : node.addr.region = 0 → Exposed s v node
  | handed {a} : a ∈ s.world.handed → Exposed s v (.obj a)
  | thrown {node} : node ∈ v.nodes → Exposed s v node
  | edge {a b} : Exposed s v a → Edge s a b → Exposed s v b

open Classical in
/-- The heap as the host can observe it after an uncaught `v`. -/
noncomputable def View (s : State W) (v : Val) (node : HeapNode) : Option (Obj ⊕ Binding) :=
  if Exposed s v node then content s node else none

end LinkedBehavior

namespace LinkedBehavior.JobObservation

/-- The result's exit kind, separated from the state effects it produced. -/
inductive Exit where
  | user (value : Val)
  | stop

/-- State the host may inspect at an abrupt exit, including deferred work and
the heap retained only by that work. -/
structure Snapshot (W : World) where
  out : Array String
  world : Host W
  visible : HeapNode → Option (Obj ⊕ Binding)
  jobs : Array Job
  retained : HeapNode → Option (Obj ⊕ Binding)

/-- The same edges as the synchronous view, with each queued job as a root. -/
inductive Retained (s : State W) : HeapNode → Prop where
  | root {job node} : job ∈ s.jobs → node ∈ job.nodes → Retained s node
  | edge {a b} : Retained s a → Edge s a b → Retained s b

open Classical in
noncomputable def retainedView (s : State W) (node : HeapNode) : Option (Obj ⊕ Binding) :=
  if Retained s node then LinkedBehavior.content s node else none

theorem retainedView_empty {s : State W} (empty : s.jobs = #[]) :
    retainedView s = fun _ => none := by
  have absent {node} (h : Retained s node) : False := by
    induction h with
    | root mem _ => simp [empty] at mem
    | edge _ _ ih => exact ih
  funext node
  exact ite_eq_right absent

noncomputable def snapshot (s : State W) (v : Val) : Snapshot W :=
  ⟨s.out, s.world, LinkedBehavior.View s v, s.jobs, retainedView s⟩

theorem snapshot_empty {s : State W} {v : Val} {out world view} :
    snapshot s v = ⟨out, world, view, #[], fun _ => none⟩ ↔
      s.out = out ∧ s.world = world ∧ s.jobs = #[] ∧ LinkedBehavior.View s v = view := by
  simp only [snapshot, Snapshot.mk.injEq]
  exact ⟨fun ⟨a, b, c, d, _⟩ => ⟨a, b, d, c⟩, fun ⟨a, b, d, c⟩ => ⟨a, b, c, d, retainedView_empty d⟩⟩

def Observes (r : Res W Unit) (exit : Exit) (obs : Snapshot W) : Prop :=
  match r with
  | .throw v s => exit = (if v.engineError then .stop else .user v) ∧ snapshot s v = obs
  | .unknown _ s => exit = .stop ∧ snapshot s .undef = obs
  | _ => False

theorem observes_user_empty {s : State W} {v : Val} {out : Array String} {world : Host W}
    {view : HeapNode → Option (Obj ⊕ Binding)} :
    Observes (.throw v s) (.user v) ⟨out, world, view, #[], fun _ => none⟩ ↔
      v.engineError = false ∧ s.out = out ∧ s.world = world ∧ s.jobs = #[] ∧ LinkedBehavior.View s v = view := by
  simp only [Observes]
  constructor
  · rintro ⟨hexit, hSnapshot⟩
    have ⟨hout, hworld, hjobs, hview⟩ :=
      (snapshot_empty (s := s) (v := v) (out := out) (world := world) (view := view)).mp hSnapshot
    have hengine : v.engineError = false := by
      cases v <;> simp [Val.engineError] at hexit ⊢
    exact ⟨hengine, hout, hworld, hjobs, hview⟩
  · rintro ⟨hengine, hout, hworld, hjobs, hview⟩
    refine ⟨?_, (snapshot_empty (s := s) (v := v) (out := out) (world := world) (view := view)).mpr
      ⟨hout, hworld, hjobs, hview⟩⟩
    simp [hengine]

/-- A model stop carries no model diagnostic text or engine-specific message. -/
def _root_.CoreJS.Res.StopsWith (r : Res W Unit) (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  (∃ why t, r = .unknown why t ∧ t.out = out ∧ t.world = world ∧ LinkedBehavior.View t .undef = view) ∨
    ∃ kind msg t, r = .throw (.error kind msg) t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧
      LinkedBehavior.View t (.error kind msg) = view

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

end LinkedBehavior.JobObservation
end CoreJS

end

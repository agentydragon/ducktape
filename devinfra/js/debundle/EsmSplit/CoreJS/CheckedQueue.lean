module

public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.Machine.MachineCallIsolation
public import EsmSplit.CoreJS.Machine.Frame.MachineJobFrame
public import EsmSplit.CoreJS.Private.PrivateDrain
import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {fuel r : Nat} {s : State W} {hidden : Addr}

/-- Running a job can enqueue work and report exceptions, but it cannot
consume earlier entries. Pick a fresh region just for the frame proof,
so this holds even before the checker has established heap closure. -/
theorem runJob_prefixes {t : State W} {job : Job} (ran : runJob fuel job s = .ok () t) :
    s.jobs.toList <+: t.jobs.toList ∧ s.microtaskErrors.toList <+: t.microtaskErrors.toList := by
  obtain ⟨spare, nz, outside, safe, access⟩ := existsUnusedRegion s job.nodes
  have away : Away spare (fun _ => False) (fun n => n.addr.region ≠ spare) :=
    ⟨fun _ h => h, fun _ _ h => h⟩
  have frames := machineFrames (W := W) (G := fun _ => True) fuel away
    (fun _ h => h.1) (fun _ h => h.1) (fun _ => Ne.symm nz)
  have framed := runJob_frame (frames.calls [] (by simp)) job safe
  have kept := framed.preserves s access ⟨outside, trivial⟩
  simp only [ran, Res.Preserves] at kept
  exact ⟨kept.jobs, kept.errors⟩

/-- Evidence about one source queue and its actual successors. Each step
runs on the popped FIFO, including any work left by an earlier callback.
An empty queue can still hold reported exceptions. -/
inductive CheckedQueue (fuel r : Nat) : State W → Prop where
  | empty {s : State W} (roots : CheckpointRoots (OutsideRow r) s) (fifo : s.jobs.toList = []) :
      CheckedQueue fuel r s
  | next {s t : State W} {job : Job} {later : List Job}
      (roots : CheckpointRoots (OutsideRow r) s)
      (fifo : s.jobs.toList = job :: later)
      (ran : runJob fuel job { s with jobs := later.toArray } = .ok () t)
      (rest : CheckedQueue fuel r t) : CheckedQueue fuel r s

namespace CheckedQueue

theorem roots (checked : CheckedQueue fuel r s) : CheckpointRoots (OutsideRow r) s := by
  cases checked <;> assumption

/-- Increasing the per-call bound keeps the entire certified chain.
Each completed job reaches the same successor, including its new jobs. -/
theorem mono {more : Nat} (checked : CheckedQueue fuel r s) (le : fuel ≤ more) :
    CheckedQueue more r s := by
  induction checked with
  | empty roots fifo => exact .empty roots fifo
  | @next s t job later roots fifo ran _ ih =>
    refine .next roots fifo ?_ ih
    rcases Suspending.runJob_le le job { s with jobs := later.toArray } with exhausted | same
    · rw [ran] at exhausted
      contradiction
    · exact same.symm.trans ran

/-- Continue from an admitted checkpoint. Only the suffixes appended by
the running job need new evidence before the recursive call. -/
def checkFrom (fuel r : Nat) (budget : Nat) (s : State W)
    (safe : CheckpointRoots (OutsideRow r) s) : Except String (PLift (CheckedQueue fuel r s)) := do
  match fifo : s.jobs.toList with
  | [] => return ⟨.empty safe fifo⟩
  | job :: later =>
    match budget with
    | 0 => throw "checkpoint traversal exhausted with pending jobs"
    | k+1 =>
      let before := { s with jobs := later.toArray }
      match ran : runJob fuel job before with
      | .ok () t =>
        have ⟨jobs, errors⟩ := runJob_prefixes ran
        have pending : CheckpointRoots (fun n => CallIsolation.outside r n) before := by
          simpa only [outside_iff] using safe.pop fifo
        let ⟨extended⟩ ← pending.checkExtension _ jobs errors
        let ⟨rest⟩ ← checkFrom fuel r k t (by simpa only [outside_iff] using extended)
        return ⟨.next safe fifo ran rest⟩
      | _ => throw "checkpoint job did not return"

/-- Inspect each saved payload when it enters the queue or error log.
A job that fails to return or pending work at zero budget still refuses. -/
def check (fuel r : Nat) (budget : Nat) (s : State W) :
    Except String (PLift (CheckedQueue fuel r s)) := do
  let ⟨pending⟩ ← CheckpointRoots.check (CallIsolation.outside r) s
  checkFrom fuel r budget s (by simpa only [outside_iff] using pending)

/-- Heap closure is supplied once, separately from the source trace.
The machine frame maintains it, as well as the running region, after
each dispatch. No target job or private value is needed by the check. -/
def Ready (fuel r : Nat) (s : State W) : Prop :=
  s.region ≠ r ∧ CheckedQueue fuel r s

theorem step (nonzero : hidden.region ≠ 0) (flag : Val) :
    PrivateFrame.DrainStep (w := W) fuel hidden flag (fun s =>
      Ready fuel hidden.region s ∧ VisibleFrame (OutsideRow hidden.region) s (s.assign hidden flag)) := by
  apply PrivateFrame.DrainStep.of_frames
  rintro s ⟨⟨region, checked⟩, visible⟩ job later fifo
  have safe := visible.queued job (Array.mem_toList_iff.mp (by rw [fifo]; exact List.mem_cons_self))
  have framed := outsideRowFrames W nonzero fuel
  have jobFrame := runJob_frame (framed.calls [] (by simp)) job safe
  let before := { s with jobs := later.toArray }
  have access := visible.access.withCheckpoint later.toArray s.microtaskErrors
  have frame := jobFrame.framesAt before access ⟨region, trivial⟩
  refine ⟨frame, ?_⟩
  have graph := jobFrame.accessible before access ⟨region, trivial⟩
  have keep := frame.preserves
  cases checked with
  | empty _ empty => rw [empty] at fifo; contradiction
  | @next _ t head tail _ first ran rest =>
    obtain ⟨same, more⟩ := List.cons.inj (first.symm.trans fifo)
    subst head tail
    simp only [before, ran, Res.Preserves, Res.Accessible, Res.StateOutcome] at graph keep ⊢
    exact ⟨⟨fun eq => region (keep.region.symm.trans eq), rest⟩, rest.roots.visible graph.2 (outsideRow_realm nonzero) (fun h => h.1 rfl) flag⟩

end CheckedQueue

end CoreJS.Machine

end

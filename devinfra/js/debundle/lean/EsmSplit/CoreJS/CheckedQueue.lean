module

public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.MachineCallIsolation
public import EsmSplit.CoreJS.MachineJobFrame
public import EsmSplit.CoreJS.PrivateDrain
import EsmSplit.CoreJS.SuspendingFuel

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {fuel r : Nat} {s : State W} {hidden : Addr}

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

/-- Check saved operands and callback errors at every source boundary.
The traversal bound limits certification only. Running out of it with
pending work, or a job that does not return, refuses the certificate. -/
def check (fuel r : Nat) (budget : Nat) (s : State W) :
    Except String (PLift (CheckedQueue fuel r s)) := do
  let ⟨pending⟩ ← CheckpointRoots.check (CallIsolation.outside r) s
  have safe : CheckpointRoots (OutsideRow r) s := by simpa only [outside_iff] using pending
  match fifo : s.jobs.toList with
  | [] => return ⟨.empty safe fifo⟩
  | job :: later =>
    match budget with
    | 0 => throw "checkpoint traversal exhausted with pending jobs"
    | k+1 =>
      match ran : runJob fuel job { s with jobs := later.toArray } with
      | .ok () t =>
        let ⟨rest⟩ ← check fuel r k t
        return ⟨.next safe fifo ran rest⟩
      | _ => throw "checkpoint job did not return"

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
    exact ⟨⟨fun eq => region (keep.region.symm.trans eq), rest⟩, rest.roots.visible graph.2 (fun h => h.1 rfl) flag⟩

end CheckedQueue

end CoreJS.Machine

end

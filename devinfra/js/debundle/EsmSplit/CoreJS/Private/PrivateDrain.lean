module

public import EsmSplit.CoreJS.Machine.MachineJob
public import EsmSplit.CoreJS.Private.PrivateReplay

@[expose] public section

namespace CoreJS.PrivateFrame

open Machine

variable {w : World} {fuel : Nat} {hidden : Addr} {flag : Val} {I : State w → Prop}

/-- Dispatch the actual head on the remaining FIFO. The invariant must hold
again on the resulting queue, including any jobs added by the handler and
settlement. Only the drain's unobserved reaction record is erased. -/
def DrainStep (fuel : Nat) (hidden : Addr) (flag : Val) (I : State w → Prop) : Prop :=
  ∀ ⦃s⦄, I s → ∀ ⦃job later⦄, s.jobs.toList = job :: later →
    let before := { s with jobs := later.toArray }
    runJob fuel job (before.assign hidden flag) = replay hidden flag (runJob fuel job before) ∧
    (runJob fuel job before).StateOutcome (fun t => I t ∧ t.cellAt hidden = s.cellAt hidden)

/-- A frame for each popped job supplies the private part of the step.
The client separately proves closure of its roots under that job. -/
theorem DrainStep.of_frames
    (frames : ∀ ⦃s⦄, I s → ∀ ⦃job later⦄, s.jobs.toList = job :: later →
      let before := { s with jobs := later.toArray }
      FramesAt hidden.region (fun _ => False) (runJob fuel job) before ∧
      (runJob fuel job before).StateOutcome I) :
    DrainStep fuel hidden flag I := by
  intro s initial job later fifo
  obtain ⟨frame, ready⟩ := frames initial fifo
  obtain ⟨same, kept⟩ := frame.replayAssign hidden flag
  refine ⟨same, ?_⟩
  cases ran : runJob fuel job { s with jobs := later.toArray } <;>
    rw [ran] at ready kept <;> first | exact ⟨ready, kept⟩ | trivial

theorem DrainStep.empty :
    DrainStep (w := w) fuel hidden flag (fun s => s.jobs.toList = []) := by
  intro s empty job later fifo
  rw [empty] at fifo
  contradiction

/-- The job budget counts dispatches independently of call fuel. Reapply
the step to the actual successor, even if the queue grew. An empty queue
still reports any accumulated microtask errors at budget zero. -/
theorem DrainStep.drain (step : DrainStep fuel hidden flag I) {s : State w}
    (initial : I s) (budget : Nat) :
    drainJobs fuel budget (s.assign hidden flag) = replay hidden flag (drainJobs fuel budget s) ∧
    (drainJobs fuel budget s).StateOutcome (fun t => I t ∧ t.cellAt hidden = s.cellAt hidden) := by
  induction budget generalizing s <;> cases fifo : s.jobs.toList
  case zero.nil | succ.nil =>
    have empty : s.jobs = #[] := Array.toList_inj.mp fifo
    have other : (s.assign hidden flag).jobs = #[] := empty
    rw [drainJobs_of_empty other, drainJobs_of_empty empty]
    cases h : s.microtaskErrors.isEmpty <;>
      simp only [finishCheckpoint, State.assign, h, Bool.false_eq_true, ↓reduceIte] <;>
      exact ⟨rfl, initial, rfl⟩
  case zero.cons job later =>
    have ne : s.jobs ≠ #[] := by intro h; simp [h] at fifo
    simp [drainJobs, Array.isEmpty_iff, State.assign, ne, replay, Res.StateOutcome]
  case succ.cons budget ih job later =>
    have other : (s.assign hidden flag).jobs.toList = job :: later := fifo
    rw [drainJobs_cons other, drainJobs_cons fifo, M.bind_result, M.bind_result]
    obtain ⟨same, kept⟩ := step initial fifo
    let before := { s with jobs := later.toArray }
    change (runJob fuel job (before.assign hidden flag)).bindM _ = _ ∧ _
    rw [same]
    cases ran : runJob fuel job { s with jobs := later.toArray } <;> rw [ran] at kept
    case ok _ t =>
      obtain ⟨next, cell⟩ := kept
      rw [← cell]
      exact ih next
    all_goals exact ⟨rfl, kept⟩

end CoreJS.PrivateFrame

end

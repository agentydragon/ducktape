module

public import EsmSplit.CoreJS.VisibleFrame

@[expose] public section

namespace CoreJS

/-- Roots held by the checkpoint in addition to the heap and host handles
covered by Access. A reaction retains its capability, handler and argument. -/
structure CheckpointRoots {W : World} (A : HeapNode → Prop) (s : State W) : Prop where
  queued : ∀ job ∈ s.jobs, ∀ node ∈ job.nodes, A node
  errors : ∀ v ∈ s.microtaskErrors, SafeVal A v

variable {W : World} {A : HeapNode → Prop} {s : State W} {hidden : Addr}

/-- A private assignment leaves the entire visible graph and checkpoint
unchanged. Only the source needs the reachability proof. -/
theorem CheckpointRoots.visible {cells : List (Option Addr)} (roots : CheckpointRoots A s)
    (access : Access cells A s) (away : ¬ A (.cell hidden)) (flag : Val) :
    VisibleFrame A s (s.assign hidden flag) := by
  refine ⟨rfl, rfl, rfl, rfl, access.handed, roots.queued, roots.errors, access.closed,
    fun _ _ => rfl, fun a ha => ?_⟩
  exact (State.cellAt_assign_other s hidden flag a (by intro eq; exact away (eq ▸ ha))).symm

/-- Inspect the saved payloads without invoking any job or requiring an
empty queue. The heap closure and supplied roots are checked separately. -/
def CheckpointRoots.check (allowed : HeapNode → Bool) (s : State W) :
    Except String (PLift (CheckpointRoots (fun n => allowed n) s)) := do
  if jobs : s.jobs.all fun j => j.nodes.all allowed then
    if errors : s.microtaskErrors.all fun v => v.nodes.all allowed then
      return ⟨by
        simp only [Array.all_eq_true_iff_forall_mem, List.all_eq_true] at jobs errors
        exact ⟨jobs, errors⟩⟩
    else throw "callback error exposes private state"
  else throw "queued job exposes private state"

end CoreJS

end

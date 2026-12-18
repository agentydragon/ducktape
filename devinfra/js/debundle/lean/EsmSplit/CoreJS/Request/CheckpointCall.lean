module

public import EsmSplit.CoreJS.CheckpointRoots
public import EsmSplit.CoreJS.Request.Call

@[expose] public section

namespace CoreJS

/-- Compose a state invariant at the reached result. A caught throw may enter
a continuation; a refusal or an exhausted computation cannot. -/
theorem Res.StateOutcome.bind {I : State W → Prop} {m : M W α} {f : α → M W β} {s}
    (before : (m s).StateOutcome I)
    (next : ∀ a t, m s = .ok a t → I t → (f a t).StateOutcome I) :
    ((m >>= f) s).StateOutcome I := by
  rw [M.bind_apply]
  cases eq : m s with
  | ok a t => exact next a t eq (by simpa only [eq, StateOutcome] using before)
  | throw | unknown | fuel | violated => simpa only [eq, StateOutcome] using before

theorem Res.StateOutcome.attempt {I : State W → Prop} {m : M W α} {s}
    (before : (m s).StateOutcome I) : (CoreJS.attempt m s).StateOutcome I := by
  unfold CoreJS.attempt
  cases eq : m s <;> simpa only [eq, StateOutcome] using before

namespace CheckpointRoots

private theorem toldRoots {s : State W} (reply : Except Val Told) (roots : CheckpointRoots A s) :
    (toldOf reply s).StateOutcome (CheckpointRoots A) := by
  cases reply with
  | ok => exact roots
  | error v =>
    apply Res.StateOutcome.bind (m := toW v)
    · cases v <;> try exact roots
      case obj a => simp only [toW]; split <;> exact ⟨roots.queued, roots.errors⟩
      case symbol id => cases id <;> exact roots
    · intro _ _ _ safe; exact safe

/-- Carry the nested operation's roots through catching and publishing its
result. Publishing a thrown object may hand it to the world but cannot enqueue. -/
theorem report {m : M W Told} {s : State W} (roots : (m s).StateOutcome (CheckpointRoots A)) :
    ((attempt m >>= toldOf) s).StateOutcome (CheckpointRoots A) :=
  roots.attempt.bind fun reply _ _ safe => toldRoots reply safe

/-- Admit a reached host call using the existing call frame, without requiring
a payload theorem about every operation the nested handler might perform. -/
def checkCall (allow : HeapNode → Bool) {s : State W} {cells r R G}
    {call : Call W} {construct code f receiver args}
    (frame : CallFramed G r R cells (fun n => allow n) call)
    (access : Access cells (fun n => allow n) s) (active : Runs G r s.region)
    (roots : CheckpointRoots (fun n => allow n) s) (result : Res W Told)
    (ran : perform call construct code cells (.call f receiver args) s = result) :
    Except String (PLift (result.StateOutcome (CheckpointRoots (fun n => allow n)))) := by
  have kept := (perform_call call construct code frame f receiver args).preserves s access active
  rw [ran] at kept
  cases result with
  | ok _ t | throw _ t | unknown _ t => exact roots.checkExtension allow kept.jobs kept.errors
  | fuel | violated _ => exact .ok ⟨trivial⟩

end CheckpointRoots
end CoreJS
end

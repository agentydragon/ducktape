module

public import EsmSplit.CoreJS.Runtime.HostInteraction
public import EsmSplit.CoreJS.VisibleFrame

@[expose] public section

namespace CoreJS

/-- Roots held by the checkpoint in addition to the heap and host handles
covered by Access. A reaction retains its capability, handler and argument. -/
structure CheckpointRoots {W : World} (A : HeapNode → Prop) (s : State W) : Prop where
  queued : ∀ job ∈ s.jobs, ∀ node ∈ job.nodes, A node
  errors : ∀ v ∈ s.microtaskErrors, SafeVal A v

variable {W : World} {A : HeapNode → Prop} {s : State W} {hidden : Addr}

/-- Only the selected handler, the capability and the argument are
retained when a reaction becomes a job. -/
theorem PromiseReaction.job_safe {reaction : PromiseReaction} {value : Val}
    (stored : ∀ node ∈ reaction.nodes, A node) (safe : SafeVal A value) (kind : ReactionType) :
    ∀ node ∈ (reaction.job kind value).nodes, A node := by
  intro node edge
  simp only [PromiseReaction.job, Job.nodes, List.mem_append] at edge
  rcases edge with retained | argument
  · apply stored
    simp only [PromiseReaction.nodes, List.mem_append]
    cases kind
    · exact Or.inl retained
    · exact Or.imp Or.inl id retained
  · exact safe node argument

/-- Batch insertion retains all old jobs and only adds the supplied roots. -/
theorem CheckpointRoots.append (roots : CheckpointRoots A s) (jobs : List Job)
    (safe : ∀ job ∈ jobs, ∀ node ∈ job.nodes, A node) :
    CheckpointRoots A {s with jobs := s.jobs ++ jobs.toArray} := by
  refine ⟨?_,roots.errors⟩
  intro job mem
  have member : job ∈ s.jobs ∨ job ∈ jobs := by simpa using mem
  exact member.elim (roots.queued job) (safe job)

/-- A host enqueue retains only the decoded callback. Recover its roots
from the incoming handle table, before dispatching any pending work. -/
theorem CheckpointRoots.enqueueMicrotask {cells call construct code callback reply t}
    (roots : CheckpointRoots A s) (access : Access cells A s)
    (ran : perform call construct code cells (.enqueueMicrotask callback) s = .ok reply t) :
    CheckpointRoots A t ∧ Access cells A t := by
  rcases access.decode callback with ⟨v, decoded, safe⟩ | ⟨_, stopped⟩
  case inr => simp [perform, M.bind_apply, stopped] at ran
  simp only [perform, M.bind_apply, decoded] at ran
  cases ran
  exact ⟨roots.append [.microtask v] (by simpa [Job.nodes, SafeVal] using safe),access.withCheckpoint _ _⟩

/-- Dispatch removes the head before the handler starts. All other
roots, including earlier reports, are still admitted. -/
theorem CheckpointRoots.pop {job later} (roots : CheckpointRoots A s)
    (fifo : s.jobs.toList = job :: later) : CheckpointRoots A { s with jobs := later.toArray } := by
  refine ⟨fun j mem => roots.queued j (Array.mem_toList_iff.mp ?_), roots.errors⟩
  rw [fifo]
  exact List.mem_cons_of_mem _ (by simpa using mem)

private theorem all_of_suffix {α : Type} {P : α → Prop} {xs ys : Array α}
    (kept : xs.toList <+: ys.toList) (old : ∀ x ∈ xs, P x)
    (added : ∀ x ∈ ys.extract xs.size ys.size, P x) : ∀ x ∈ ys, P x := by
  obtain ⟨tail, full⟩ := kept
  have suffix : (ys.extract xs.size ys.size).toList = tail := by
    rw [Array.toList_extract, ← Array.length_toList, ← Array.length_toList, ← full]
    simp
  intro x mem
  have both := Array.mem_toList_iff.mpr mem
  rw [← full] at both
  rcases List.mem_append.mp both with h | h
  · exact old x (Array.mem_toList_iff.mp h)
  · exact added x (Array.mem_toList_iff.mp (suffix.symm ▸ h))

/-- The portion of the checkpoint to inspect after one job has run.
The input is the state after popping the head of the FIFO. -/
def CheckpointRoots.additions (before after : State W) : State W :=
  { after with
    jobs := after.jobs.extract before.jobs.size after.jobs.size
    microtaskErrors := after.microtaskErrors.extract before.microtaskErrors.size after.microtaskErrors.size }

/-- Reuse the admission of both prefixes. New handler and settlement
jobs and newly reported exceptions still need their own root checks. -/
theorem CheckpointRoots.extend {t : State W} (roots : CheckpointRoots A s)
    (jobs : s.jobs.toList <+: t.jobs.toList) (errors : s.microtaskErrors.toList <+: t.microtaskErrors.toList)
    (added : CheckpointRoots A (additions s t)) :
    CheckpointRoots A t :=
  ⟨all_of_suffix jobs roots.queued added.queued, all_of_suffix errors roots.errors added.errors⟩

/-- A private assignment leaves the entire visible graph and checkpoint
unchanged. Only the source needs the reachability proof. -/
theorem CheckpointRoots.visible {cells : List (Option Addr)} (roots : CheckpointRoots A s)
    (access : Access cells A s) (realm : ∀ node : HeapNode, node.addr.region = 0 → A node)
    (away : ¬ A (.cell hidden)) (flag : Val) :
    VisibleFrame A s (s.assign hidden flag) := by
  refine ⟨rfl, rfl, rfl, rfl, realm, access.handed, roots.queued, roots.errors, access.closed,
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

/-- Reuse admitted prefixes and check only the payloads appended by this transition. -/
def CheckpointRoots.checkExtension (allow : HeapNode → Bool) {s t : State W}
    (roots : CheckpointRoots (fun n => allow n) s) (jobs : s.jobs.toList <+: t.jobs.toList)
    (errors : s.microtaskErrors.toList <+: t.microtaskErrors.toList) :
    Except String (PLift (CheckpointRoots (fun n => allow n) t)) := do
  let ⟨added⟩ ← check allow (additions s t)
  return ⟨roots.extend jobs errors added⟩

/-- A previously admitted checkpoint. Comparing the two persistent prefixes needs no
payload policy; only newly appended jobs and errors are submitted to that policy. -/
abbrev CheckpointRoots.Prior (allow : HeapNode → Bool) (W : World) :=
  Option { s : State W // CheckpointRoots (fun n => allow n) s }

structure CheckpointRoots.Since {allow : HeapNode → Bool} (prior : Prior allow W) (s : State W) : Prop where
  roots : CheckpointRoots (fun n => allow n) s
  kept : ∀ old ∈ prior, old.val.jobs.toList <+: s.jobs.toList ∧
    old.val.microtaskErrors.toList <+: s.microtaskErrors.toList

def CheckpointRoots.checkSince (allow : HeapNode → Bool) : (prior : Prior allow W) → (s : State W) →
    Except String (PLift (Since prior s))
  | none, s => do
    let ⟨roots⟩ ← check allow s
    return ⟨roots, by simp⟩
  | some old, s => do
    let .isTrue jobs := (inferInstance : Decidable (old.val.jobs.toList <+: s.jobs.toList))
      | throw "lost queued prefix"
    let .isTrue errors := (inferInstance : Decidable (old.val.microtaskErrors.toList <+: s.microtaskErrors.toList))
      | throw "lost error prefix"
    let ⟨roots⟩ ← old.property.checkExtension allow jobs errors
    return ⟨roots, by intro x hx; cases hx; exact ⟨jobs, errors⟩⟩

end CoreJS

end

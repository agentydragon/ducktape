module

public import EsmSplit.CoreJS.Observation.HostObservation
public import EsmSplit.CoreJS.Footprint.HeapAccess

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

end CoreJS

end

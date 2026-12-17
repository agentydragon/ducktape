module

public import EsmSplit.CoreJS.MachineJob
public import EsmSplit.CoreJS.Request.Call

@[expose] public section

namespace CoreJS

/-- Popping a job or reporting an exception leaves heap edges intact.
Reachability of the new checkpoint roots is a separate obligation. -/
theorem Access.withCheckpoint {W cells A} {s : State W} (access : Access cells A s)
    (jobs : Array Job) (errors : Array Val) :
    Access cells A { s with jobs, microtaskErrors := errors } := by
  refine access.transport ?_ ?_
  · exact access.handed
  intro _ _ _ edge
  cases edge with
  | obj found mem => exact .obj found mem
  | cell found mem => exact .cell found mem

namespace Machine

variable {W : World} {G : Nat → Prop} {r fuel : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- The drain discards the reaction record, including its snapshot of the
intermediate state. A callback exception is still reported in the state. -/
theorem runJob_microtask (callback : Val) :
    (runJob fuel (.microtask callback) : M W Unit) = (do
      match ← attempt (call fuel callback .undef []) with
      | .ok _ => pure ()
      | .error e => modifyState fun s => { s with microtaskErrors := s.microtaskErrors.push e }) := by
  funext s
  simp only [runJob, executeJob, M.bind_apply, attempt, getState]
  cases call fuel callback .undef [] s <;> rfl

theorem runJob_thenable (promise receiver : Addr) (method : Val) :
    (runJob fuel (.resolveThenable promise (.obj receiver) method) : M W Unit) = (do
      let _ ← call fuel (.host Promise.runThenable) (.obj promise) [.obj receiver, method]) := by
  funext s
  simp only [runJob, executeJob, M.bind_apply, getState]
  cases call fuel (.host Promise.runThenable) (.obj promise) [.obj receiver, method] s <;> rfl

private theorem report_frame (e : Val) :
    ReachFrame G r R cells A (fun _ => True)
      (modifyState (W := W) fun s => { s with microtaskErrors := s.microtaskErrors.push e }) := by
  refine ⟨fun _ _ _ _ _ => rfl, fun _ _ _ => ?_, fun _ hs _ => ⟨trivial, ?_⟩⟩
  · exact ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h, fun _ _ _ => rfl,
      fun _ _ _ _ h => h, fun _ h => h, ⟨rfl, rfl⟩⟩
  · exact hs.withCheckpoint _ _

/-- Dispatch one job whose stored operands are safe. A handler may return
or throw a fresh value, so its call frame supplies the argument to the
resolver. Heap closure alone says nothing about newly enqueued jobs. -/
theorem runJob_frame (calls : CallFramed G r R cells A (call (W := W) fuel))
    (job : Job) (roots : ∀ node ∈ job.nodes, A node) :
    ReachFrame G r R cells A (fun _ => True) (runJob (W := W) fuel job) := by
  have undef : SafeVal A .undef := by simp [SafeVal, Val.nodes]
  cases job with
  | microtask callback =>
    rw [runJob_microtask]
    apply (calls callback .undef [] roots undef (by simp)).request
    intro result _
    cases result with
    | ok => exact reachFrame_pure r R cells A () trivial
    | error e => exact report_frame e
  | resolveThenable promise receiver method =>
    have target := roots (.obj promise) (by simp [Job.nodes])
    have recv : SafeVal A receiver := fun n h => roots n (by simp [Job.nodes, h])
    have fn : SafeVal A method := fun n h => roots n (by simp [Job.nodes, h])
    cases receiver
    case obj addr =>
      rw [runJob_thenable]
      apply (calls (.host Promise.runThenable) (.obj promise) [.obj addr, method]
        (by simp [SafeVal, Val.nodes]) (safeVal_obj.mpr target) (by simp [recv, fn])).bind
      exact fun _ _ => reachFrame_pure r R cells A () trivial
    all_goals exact reachFrame_unknown r R cells A _ "invalid thenable job receiver"
  | reaction kind capability handler argument =>
    simp only [Job.nodes, List.mem_append, List.mem_flatMap, Option.mem_toList] at roots
    have arg : SafeVal A argument := fun n h => roots n (.inr h)
    rw [runJob_reaction]
    apply ReachFrame.request (P := SafeVal A)
    · cases handler with
      | some f =>
        have fn : SafeVal A f := fun n h => roots n (.inl (.inr ⟨f, rfl, h⟩))
        exact calls f .undef [argument] fn undef (by simp [arg])
      | none =>
        cases kind with
        | fulfill => exact reachFrame_pure r R cells A argument arg
        | reject => exact .of_frames (frames_throwVal r R argument) (fun _ hs _ => ⟨arg, hs⟩)
    · intro result safe
      cases capability with
      | none =>
        cases result with
        | ok => exact reachFrame_pure r R cells A () trivial
        | error => exact reachFrame_unknown r R cells A _ _
      | some cap =>
        have held : ∀ n ∈ cap.nodes, A n := fun n h => roots n (.inl (.inl ⟨cap, rfl, h⟩))
        cases result with
        | ok v =>
          have fn : SafeVal A cap.resolve := fun n h => held n (by simp [PromiseCapability.nodes, h])
          apply (calls cap.resolve .undef [v] fn undef (by simpa using safe)).bind
          exact fun _ _ => reachFrame_pure r R cells A () trivial
        | error e =>
          have fn : SafeVal A cap.reject := fun n h => held n (by simp [PromiseCapability.nodes, h])
          apply (calls cap.reject .undef [e] fn undef (by simpa using safe)).bind
          exact fun _ _ => reachFrame_pure r R cells A () trivial

end Machine

end CoreJS

end

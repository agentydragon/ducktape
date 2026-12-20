module

public import EsmSplit.CoreJS.Machine.Frame.MachineExceptionFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineForOfFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineInvocationFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

theorem cursorSafe_of_nodes (cursor : IteratorCursor)
    (roots : ∀ node ∈ cursor.nodes, A node) : cursor.Safe A := by
  exact (cursorNodes_safe cursor).mp roots

/-- Abrupt array binding closes a live iterator. An exhausted guard
rethrows directly. Neither path reaches the remaining pattern. -/
theorem unwindBindElemGuard_frame (away : Away r R A) (h : Hooks W)
    (calls : CallFramed G r R cells A h.call) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (v : Val) (hv : SafeVal A v) (env : Env) (kind : DeclKind)
    (elements : List (Option BindingPattern)) (cursor : Option IteratorCursor)
    (rest : Option BindingPattern)
    (ok : ∀ it, cursor = some it → it.Safe A) :
    ReachFrame G r R cells A (fun _ => False)
      (unwind h v (.bindElemGuard env kind elements cursor rest)) := by
  cases cursor with
  | none => exact reachFrame_errorValue v hv
  | some it =>
    simp only [unwind]
    apply (iteratorClose_reachFrame (α := Option IteratorCursor) (P := fun _ => False)
      away h.call calls (intrinsic _) (intrinsic _) intrinsic (intrinsic _) it (ok it rfl) (.error v) hv).bind
    intro _ impossible
    contradiction

/-- The only possible successors of a throw are a handler, a finalizer
remembering that throw, or a raise on the remaining stack. -/
def UnwindSafe (A : HeapNode → Prop) (stack : List Frame) (c : Config) : Prop :=
  SavedRoots A c.2 ∧
    ((∃ w, SafeVal A w ∧ c = (.raise w, stack)) ∨
      ∃ env stmt, Env.Safe A env ∧ c.1 = .stmt env stmt)

private theorem stepClose_frame (h : Hooks W) (v : Val) (f : Frame) (stack : List Frame)
    (roots : SavedRoots A stack)
    (close : ReachFrame G r R cells A (fun _ => False) (unwind h v f)) :
    ReachFrame G r R cells A (UnwindSafe A stack) (step h (.raise v, f :: stack)) := by
  exact guardedOverCases_frame stack close (fun _ impossible => impossible.elim)
    (fun w ok => ⟨roots, .inl ⟨w, ok, rfl⟩⟩)

theorem stepRaise_frame (away : Away r R A) (h : Hooks W)
    (calls : CallFramed G r R cells A h.call) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (v : Val) (hv : SafeVal A v) (f : Frame) (stack : List Frame)
    (roots : SavedRoots A (f :: stack)) :
    ReachFrame G r R cells A (UnwindSafe A stack) (step h (.raise v, f :: stack)) := by
  obtain ⟨head, tail⟩ := savedRoots_cons.mp roots
  cases f
  case «catch» env param handler =>
    apply weakenFrame (stepCatch_frame away outside h env param handler v hv stack roots)
    rintro _ ⟨saved, (⟨localEnv, he, rfl⟩ | ⟨w, hw, rfl⟩)⟩
    · exact ⟨saved, .inr ⟨localEnv, handler, he, rfl⟩⟩
    · exact ⟨saved, .inl ⟨w, hw, rfl⟩⟩
  case «finally» env stmt =>
    apply weakenFrame (stepFinally_frame h env stmt (.error v) hv stack roots)
    rintro _ ⟨rfl, he, saved⟩
    exact ⟨saved, .inr ⟨env, stmt, he, rfl⟩⟩
  case forOfTurn env kind pattern body it =>
    have ok := cursorSafe_of_nodes (A := A) it fun n hn => head n (List.mem_append_right _ hn)
    exact stepClose_frame h v _ stack tail (unwindForOfTurn_reachFrame away h calls (intrinsic _)
      (intrinsic _) intrinsic (intrinsic _) env kind pattern body it ok v hv)
  case bindElemGuard env kind elements cursor rest =>
    apply stepClose_frame h v _ stack tail
    apply unwindBindElemGuard_frame away h calls intrinsic v hv
    rintro it rfl
    exact cursorSafe_of_nodes it fun n hn =>
      head n (List.mem_append_right _ (by simpa using hn))
  all_goals exact reachFrame_pure r R cells A (Control.raise v, stack) ⟨tail, .inl ⟨v, hv, rfl⟩⟩

/-- A terminal throw is already handled by stop_frame. When a frame
remains, every possible successor of unwind is a safe configuration. -/
theorem stepRaise_config (away : Away r R A) (h : Hooks W)
    (calls : CallFramed G r R cells A h.call) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (v : Val) (stack : List Frame) (safe : ConfigSafe A (.raise v, stack))
    (moving : Config.stop? (W := W) (.raise v, stack) = none) :
    ReachFrame G r R cells A (ConfigSafe A) (step h (.raise v, stack)) := by
  cases stack with
  | nil => contradiction
  | cons f rest =>
    apply weakenFrame (stepRaise_frame away h calls intrinsic outside v safe.1 f rest safe.2)
    rintro c ⟨roots, (⟨w, hw, rfl⟩ | ⟨env, stmt, he, control⟩)⟩
    · exact ⟨hw, roots⟩
    · refine ⟨?_, roots⟩
      rw [control]
      exact he

/-- Ordinary step operations supply only the frames they push. On a
throw the guard supplies an empty prefix and raises over the old tail. -/
theorem guardedOver_frame (stack : List Frame) (tail : SavedRoots A stack)
    {m : M W Next} (operation : ReachFrame G r R cells A (ConfigSafe A) m) :
    ReachFrame G r R cells A (ConfigSafe A) (Next.over stack <$> guarded m) := by
  apply guardedOverCases_frame stack operation
  · intro next hn
    refine ⟨hn.1, fun node member => ?_⟩
    simp only [Next.over, List.flatMap_append, List.mem_append] at member
    exact member.elim (hn.2 node) (tail node)
  · exact fun _ hv => ⟨hv, tail⟩

/-- Only the entry operation and ordinary resume operation are left.
The step wrapper preserves the tail and handles every raised control. -/
theorem step_of_enter_resume (away : Away r R A) (h : Hooks W)
    (calls : CallFramed G r R cells A h.call) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (entry : ∀ control, ControlSafe A control →
      (∀ out, control ≠ .ret out) → (∀ v, control ≠ .raise v) →
      ReachFrame G r R cells A (ConfigSafe A) (enter h control))
    (resumeFrame : ∀ out f, ResultSafe A out → (∀ n ∈ CoreJS.Frame.nodes f, A n) →
      ReachFrame G r R cells A (ConfigSafe A) (resume h out f))
    (c : Config) (safe : ConfigSafe A c) (moving : c.stop? (W := W) = none) :
    ReachFrame G r R cells A (ConfigSafe A) (step h c) := by
  obtain ⟨control, stack⟩ := c
  cases control
  case raise v => exact stepRaise_config away h calls intrinsic outside v stack safe moving
  case ret out =>
    cases stack with
    | nil => contradiction
    | cons f tail =>
      obtain ⟨head, roots⟩ := savedRoots_cons.mp safe.2
      exact guardedOver_frame tail roots (resumeFrame out f safe.1 head)
  all_goals
    exact guardedOver_frame stack safe.2
      (entry _ safe.1 (fun _ eq => by cases eq) (fun _ eq => by cases eq))

/-- Supply the induction with entry and resume proofs at smaller fuel.
Only the captures of the active invocation are needed for iterator close. -/
theorem machineFrames_of_enter_resume (fuel : Nat) (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (entry : ∀ k < fuel, MachineFramed W G r R A k →
      ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
      ∀ control, ControlSafe A control →
        (∀ out, control ≠ .ret out) → (∀ v, control ≠ .raise v) →
        ReachFrame G r R inner A (ConfigSafe A) (enter (hooks W k) control))
    (resumeFrame : ∀ k < fuel, MachineFramed W G r R A k →
      ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
      ∀ out f, ResultSafe A out → (∀ n ∈ CoreJS.Frame.nodes f, A n) →
        ReachFrame G r R inner A (ConfigSafe A) (resume (hooks W k) out f)) :
    MachineFramed W G r R A fuel := by
  apply machineFrames_of_steps fuel away objects cell intrinsic
  intro k hk prev inner roots
  exact step_of_enter_resume away (hooks W k) (prev.calls inner roots) intrinsic cell
    (entry k hk prev inner roots) (resumeFrame k hk prev inner roots)

end CoreJS.Machine

end

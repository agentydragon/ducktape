module

public import EsmSplit.CoreJS.Machine.Frame.MachineConstructFrame
public import EsmSplit.CoreJS.Request.ConversationFrame
public import EsmSplit.CoreJS.Request.Dispatch

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- The world chooses requests; only requests it can issue need frames.
Each reply, including a reported exception, uses one round of fuel. -/
theorem converse_frame (code n : Nat)
    (requests : ∀ k < n, ∀ req, (∃ msg state, (W.talk msg state).1 = req) →
      ReachFrame G r R cells A (fun _ => True)
        (perform (call k) (fun f args => construct k f f args) code cells req : M W Told))
    (told : Told) : ReachFrame G r R cells A (SafeVal A) (converse n code cells told : M W Val) := by
  induction n generalizing told with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) (fun _ _ _ _ => trivial) fun _ _ _ => trivial
  | succ n ih =>
    rw [converse]
    refine conversationStep_reachFrame _ _ told ?_ ?_
    · rintro req ⟨state, issued⟩
      exact requests n (by omega) req ⟨told, state, issued⟩
    · exact fun next => ih (fun k hk req possible => requests k (by omega) req possible) next

/-- Requests run with the callee's captures. A constructor request uses
the requested function as its own newTarget. -/
theorem conversation_frame (n : Nat) (away : Away r R A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (calls : ∀ k < n, ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
      CallFramed G r R inner A (call (W := W) k))
    (constructors : ∀ k < n, ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
      ∀ f args, SafeVal A f → (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R inner A (SafeVal A) (construct (W := W) k f f args)) :
    ConversationFramed G r R A (converse (W := W) n) := by
  intro code inner told roots
  apply converse_frame code n _ told
  intro k hk req _
  exact perform_reachFrame away outside intrinsic (call k) (fun f args => construct k f f args)
    code (calls k hk inner roots) (constructors k hk inner roots) req

/-- A constructor can enter the world with new captures; a request can
construct another receiver. Both use the same fuel bound. -/
structure ReentryFramed (W : World) (G : Nat → Prop) (r : Nat) (R : Addr → Prop)
    (A : HeapNode → Prop) (n : Nat) : Prop where
  conversation : ConversationFramed G r R A (converse (W := W) n)
  constructorFrame : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
    ∀ target callee args, SafeVal A target → SafeVal A callee → (∀ v ∈ args, SafeVal A v) →
      ReachFrame G r R inner A (SafeVal A) (construct (W := W) n target callee args)

theorem reentry_zero : ReentryFramed W G r R A 0 := by
  constructor
  · intro code inner told _
    exact ReachFrame.of_frames (frames_outOfFuel r R) (fun _ _ _ _ => trivial) fun _ _ _ => trivial
  · intro inner _ target callee args _ _ _
    exact ReachFrame.of_frames (frames_outOfFuel r R) (fun _ _ _ _ => trivial) fun _ _ _ => trivial

/-- Advance both paths together. Each reentry uses the other path at
strictly smaller fuel, with the cells supplied by that invocation. -/
theorem reentry_succ (n : Nat) (prev : ReentryFramed W G r R A n) (away : Away r R A)
    (iteratorRoot : A (.obj arrayIteratorProto)) (root : A (.obj objectProto))
    (collectionRoot : ∀ k, A (.obj (collectionProto k)))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (regexpRoot : A (.obj regexpProto))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (instanceRoot : ∀ k : FuncKind, A (.obj k.instanceProto))
    (functionRoot : ∀ f : Func, A (.obj f.intrinsicProto))
    (errors : ∀ inner, NativeErrorsFramed W G r R inner A)
    (calls : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) → CallFramed G r R inner A (call (W := W) n))
    (fields : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) → ∀ env a fs, Env.Safe A env → A (.obj a) →
      ReachFrame G r R inner A (fun _ => True) (run (W := W) n (.fields env a fs, [])))
    (stmts : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) → ∀ env ss, Env.Safe A env →
      ReachFrame G r R inner A (ConstructorResultSafe A) (run (W := W) n (.stmts env ss, [])))
    (arguments : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) → ∀ env es, Env.Safe A env →
      ReachFrame G r R inner A (ConstructorResultSafe A) (run (W := W) n (.args env es, []))) :
    ReentryFramed W G r R A (n + 1) := by
  constructor
  · intro code inner told roots
    rw [converse]
    refine conversationStep_reachFrame _ _ told ?_ (fun msg => prev.conversation code inner msg roots)
    intro req _
    exact perform_reachFrame away outside intrinsic (call n) (fun f args => construct n f f args)
      code (calls inner roots) (fun f args hf => prev.constructorFrame inner roots f f args hf hf) req
  · intro inner roots
    exact construct_frame n away (errors inner) iteratorRoot root collectionRoot arrayRoot intrinsic
      regexpRoot outside cell instanceRoot functionRoot (calls inner roots) prev.conversation
      (fields inner roots) (stmts inner roots) (arguments inner roots) (prev.constructorFrame inner roots)

end CoreJS.Machine

end

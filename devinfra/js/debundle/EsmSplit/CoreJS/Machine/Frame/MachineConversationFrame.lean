module

public import EsmSplit.CoreJS.Machine.Frame.MachineConstructFrame
public import EsmSplit.CoreJS.Request.ConversationFrame
public import EsmSplit.CoreJS.Request.Dispatch

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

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

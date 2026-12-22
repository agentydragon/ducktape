module

public import EsmSplit.CoreJS.ConstructFrame
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.StatementFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- Construction projects only flow and argument results. A mismatched
return stops the machine before the constructor can use it. -/
def ConstructorResultSafe (A : HeapNode → Prop) : Ret → Prop
  | .flow f => FlowSafe A f
  | .vals vs => ∀ v ∈ vs, SafeVal A v
  | _ => True

private theorem projectFlow {m : M W Ret}
    (frame : ReachFrame G r R cells A (ConstructorResultSafe A) m) :
    ReachFrame G r R cells A (FlowSafe A) (m >>= Ret.flow?) := by
  apply frame.bind
  intro out safe
  cases out
  case flow f => exact reachFrame_pure r R cells A f safe
  all_goals exact reachFrame_unknown r R cells A _ _

private theorem projectArgs {m : M W Ret}
    (frame : ReachFrame G r R cells A (ConstructorResultSafe A) m) :
    ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (m >>= Ret.vals?) := by
  apply frame.bind
  intro out safe
  cases out
  case vals vs => exact reachFrame_pure r R cells A vs safe
  all_goals exact reachFrame_unknown r R cells A _ _

private theorem projectFields {m : M W Ret}
    (frame : ReachFrame G r R cells A (fun _ => True) m) :
    ReachFrame G r R cells A (fun _ => True) (m >>= Ret.unit?) := by
  apply frame.bind
  intro out _
  cases out
  case unit => exact reachFrame_pure r R cells A () trivial
  all_goals exact reachFrame_unknown r R cells A _ _

/-- Parent construction retains the original newTarget, even when the
derived constructor evaluates a different list of super arguments. -/
theorem construct_frame (n : Nat) (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (iteratorRoot : A (.obj arrayIteratorProto)) (root : A (.obj objectProto))
    (collectionRoot : ∀ k, A (.obj (collectionProto k)))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (regexpRoot : A (.obj regexpProto))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (instanceRoot : ∀ k : FuncKind, A (.obj k.instanceProto))
    (functionRoot : ∀ f : Func, A (.obj f.intrinsicProto))
    (getter : CallFramed G r R cells A (call (W := W) n))
    (conversation : ConversationFramed G r R A (converse (W := W) n))
    (fields : ∀ env a fs, Env.Safe A env → A (.obj a) →
      ReachFrame G r R cells A (fun _ => True) (run (W := W) n (.fields env a fs, [])))
    (stmts : ∀ env ss, Env.Safe A env →
      ReachFrame G r R cells A (ConstructorResultSafe A) (run (W := W) n (.stmts env ss, [])))
    (arguments : ∀ env es, Env.Safe A env →
      ReachFrame G r R cells A (ConstructorResultSafe A) (run (W := W) n (.args env es, [])))
    (smaller : ∀ target callee args, SafeVal A target → SafeVal A callee →
      (∀ a ∈ args, SafeVal A a) →
      ReachFrame G r R cells A (SafeVal A) (construct (W := W) n target callee args))
    (target callee : Val) (args : List Val) (safeTarget : SafeVal A target)
    (safeCallee : SafeVal A callee) (safeArgs : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (construct (W := W) (n + 1) target callee args) := by
  rw [construct]
  refine dispatchConstruct_reachFrame _ _ _ _ _ _ away errors iteratorRoot root collectionRoot
    arrayRoot intrinsic regexpRoot (fun o safe => reachFrame_alloc o safe outside) getter
    conversation ?_ ?_ ?_ ?_ smaller target callee args safeTarget safeCallee safeArgs
  · exact fun env a fs he ha => projectFields (fields env a fs he ha)
  · intro f closed this args target hc ht ha hn
    exact reachFrame_enterFunction away cell instanceRoot functionRoot arrayRoot
      (fun o safe => reachFrame_alloc o safe outside) f closed hc this ht args ha target hn
  · exact fun env ss he => projectFlow (stmts env ss he)
  · exact fun env es he => projectArgs (arguments env es he)

end CoreJS.Machine

end

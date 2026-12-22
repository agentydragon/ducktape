module

public import EsmSplit.CoreJS.Machine.Frame.MachineRunFrame
public import EsmSplit.CoreJS.OperatorFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- Change only the postcondition on a normal result. Other outcomes retain their frame. -/
theorem weakenFrame {P Q : α → Prop} {m : M W α}
    (frame : ReachFrame G r R cells A P m) (pick : ∀ v, P v → Q v) :
    ReachFrame G r R cells A Q m := by
  refine ⟨frame.replace, frame.preserves, ?_, frame.checkpoint⟩
  intro s access runs
  have result := frame.accessible s access runs
  cases eq : m s <;> rw [eq] at result <;> simp only [Res.Accessible] at result ⊢
  case ok v _ => exact ⟨pick v result.1, result.2⟩
  all_goals exact result

@[simp] theorem savedRoots_nil : SavedRoots A [] := by simp [SavedRoots]

@[simp] theorem savedRoots_cons {f : Frame} {fs : List Frame} :
    SavedRoots A (f :: fs) ↔ (∀ n ∈ CoreJS.Frame.nodes f, A n) ∧ SavedRoots A fs := by
  simp only [SavedRoots, List.flatMap_cons, List.mem_append]
  exact ⟨fun h => ⟨fun n hn => h n (.inl hn), fun n hn => h n (.inr hn)⟩,
    fun ⟨head, tail⟩ n hn => hn.elim (head n) (tail n)⟩

/-- The root lists saved by the machine contain precisely the operands needed by the runtime laws. -/
@[simp] theorem refNodes_safe (ref : Ref) :
    (∀ n ∈ ref.nodes, A n) ↔ RefSafe A ref := by
  cases ref with
  | name | frozen => simp [Ref.nodes, RefSafe]
  | prop base key => exact List.forall_mem_append
  | superProp home parent receiver key =>
    simp only [Ref.nodes, RefSafe, List.forall_mem_cons, List.forall_mem_append, SafeVal]
    cases parent <;> simp [and_assoc]

@[simp] theorem cursorNodes_safe (it : IteratorCursor) :
    (∀ n ∈ it.nodes, A n) ↔ it.Safe A := by
  cases it <;> simp [IteratorCursor.nodes, IteratorCursor.Safe, SafeVal]

@[simp] theorem optionalCursorNodes_safe (cursor : Option IteratorCursor) :
    (∀ n ∈ cursor.toList.flatMap IteratorCursor.nodes, A n) ↔ ∀ it, cursor = some it → it.Safe A := by
  cases cursor <;> simp

@[simp] theorem flowNodes_safe (flow : Flow) :
    (∀ n ∈ flow.nodes, A n) ↔ FlowSafe A flow := by
  cases flow <;> simp [Flow.nodes, FlowSafe, SafeVal]

/-- A finalizer saves either the body's flow or its thrown value. -/
def CompletionSafe (A : HeapNode → Prop) : Except Val Flow → Prop
  | .ok flow => FlowSafe A flow
  | .error v => SafeVal A v

@[simp] theorem afterFinallyNodes_safe (body : Except Val Flow) :
    (∀ n ∈ CoreJS.Frame.nodes (.afterFinally body), A n) ↔ CompletionSafe A body := by
  cases body with
  | ok flow => exact flowNodes_safe flow
  | error _ => exact Iff.rfl

theorem pureNext_frame {control : Control} {stack : List Frame}
    (safe : ControlSafe A control) (roots : SavedRoots A stack) :
    ReachFrame G r R cells A (ConfigSafe A) (pure (control, stack) : M W Next) :=
  reachFrame_pure r R cells A _ ⟨safe, roots⟩

theorem valuesNodes_safe (vs : List Val) :
    (∀ n ∈ vs.flatMap Val.nodes, A n) ↔ ∀ v ∈ vs, SafeVal A v := by
  constructor
  · exact fun h v hv n hn => h n (List.mem_flatMap.mpr ⟨v, hv, hn⟩)
  · intro h n hn
    obtain ⟨v, hv, member⟩ := List.mem_flatMap.mp hn
    exact h v hv n member

theorem envNodes_safe (env : Env) : (∀ n ∈ env.nodes, A n) ↔ Env.Safe A env := Iff.rfl

theorem valNodes_safe (v : Val) : (∀ n ∈ v.nodes, A n) ↔ SafeVal A v := Iff.rfl

/-- Finish a pure successor from the current operands and the actual saved frame nodes. -/
macro "machine_next_safe" : tactic =>
  `(tactic| (apply pureNext_frame <;>
    simp_all only [ConfigSafe, ControlSafe, ResultSafe, savedRoots_cons, savedRoots_nil,
      afterFinallyNodes_safe, CoreJS.Frame.nodes, List.forall_mem_append, List.forall_mem_cons,
      List.not_mem_nil, false_implies, implies_true, and_true, refNodes_safe,
      optionalCursorNodes_safe, cursorNodes_safe, flowNodes_safe, valuesNodes_safe,
      envNodes_safe, valNodes_safe] <;>
    first | solve_by_elim [And.intro, Env.Safe.this, Env.Safe.home] | grind only [Env.Safe.this, Env.Safe.home]))

/-- A guard keeps the pushed frames on success and only the original tail on a throw. -/
theorem guardedOverCases_frame {P Q : Next → Prop} {m : M W Next} (tail : List Frame)
    (operation : ReachFrame G r R cells A P m)
    (normal : ∀ next, P next → Q (Next.over tail next)) (raised : ∀ v, SafeVal A v → Q (.raise v, tail)) :
    ReachFrame G r R cells A Q (Next.over tail <$> guarded m) := by
  simp only [map_eq_pure_bind, guarded, bind_assoc]
  apply operation.request
  intro result ok
  cases result with
  | ok c => simpa only [pure_bind] using reachFrame_pure r R cells A _ (normal c ok)
  | error v => simpa only [pure_bind, Next.over, List.nil_append] using reachFrame_pure r R cells A _ (raised v ok)

/-- Each typed result projection either returns its reachable payload or stops at mismatch. -/
theorem ResultSafe.val_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (SafeVal A) (out.val? : M W Val) := by
  cases out <;> first | exact reachFrame_pure r R cells A _ safe | exact reachFrame_unknown r R cells A _ _

theorem ResultSafe.vals_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (out.vals? : M W (List Val)) := by
  cases out <;> first | exact reachFrame_pure r R cells A _ safe | exact reachFrame_unknown r R cells A _ _

theorem ResultSafe.ref_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (fun ref => ∀ node ∈ ref.nodes, A node) (out.ref? : M W Ref) := by
  cases out <;> first | exact reachFrame_pure r R cells A _ safe | exact reachFrame_unknown r R cells A _ _

theorem ResultSafe.safeRef_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (RefSafe A) (out.ref? : M W Ref) :=
  weakenFrame safe.ref_frame fun ref => (refNodes_safe ref).mp

theorem ResultSafe.flow_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (FlowSafe A) (out.flow? : M W Flow) := by
  cases out <;> first | exact reachFrame_pure r R cells A _ safe | exact reachFrame_unknown r R cells A _ _

theorem ResultSafe.keys_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (fun _ => True) (out.keys? : M W (List (Bool × PropertyKey))) := by
  cases out <;> first | exact reachFrame_pure r R cells A _ safe | exact reachFrame_unknown r R cells A _ _

theorem ResultSafe.unit_frame {out : Ret} (safe : ResultSafe A out) :
    ReachFrame G r R cells A (fun _ => True) (out.unit? : M W Unit) := by
  cases out <;> first | exact reachFrame_pure r R cells A _ safe | exact reachFrame_unknown r R cells A _ _

/-- The expression hook runs at the smaller invocation bound and with its actual capture cells. -/
theorem hooksExpr_frame {n : Nat}
    (execute : ∀ c, ConfigSafe A c → ReachFrame G r R cells A (ResultSafe A) (run (W := W) n c))
    (env : Env) (e : Expr) (safe : Env.Safe A env) :
    ReachFrame G r R cells A (SafeVal A) ((hooks W n).expr env e) :=
  (execute (.expr env e, []) ⟨safe, savedRoots_nil⟩).bind fun _ ok => ok.val_frame

end CoreJS.Machine

end

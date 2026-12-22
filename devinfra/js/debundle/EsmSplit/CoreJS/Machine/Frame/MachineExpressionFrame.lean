module

public import EsmSplit.CoreJS.ExpressionFrame
public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- A computed super assignment keeps its raw key and original receiver. -/
theorem resumeTargetSuperKey_reachFrame (away : Away r R A) (h : Hooks W)
    (env : Env) (safe : Env.Safe A env) (key : Val) (hk : SafeVal A key) :
    ReachFrame G r R cells A (fun c => ∃ home parent, env.home = some home ∧
      RefSafe A (.superProp home parent env.this key) ∧
      c = (.ret (.ref (.superProp home parent env.this key)), []))
      (resume h (.val key) (.targetSuperKey env)) := by
  have ref := reachFrame_makeSuperRef_of (W := W) (G := G) (cells := cells) away safe hk
    (P := fun ref => ∃ home parent, env.home = some home ∧ RefSafe A ref ∧
      ref = .superProp home parent env.this key)
    (fun home parent found ok => ⟨home, parent, found, ok, rfl⟩)
  apply ref.bind
  rintro _ ⟨home, parent, found, ok, rfl⟩
  exact reachFrame_pure r R cells A _ ⟨home, parent, found, ok, rfl⟩

/-- A read returns the result of the getter directly. -/
theorem resumeSuperGetKey_reachFrame (away : Away r R A) (h : Hooks W)
    (call : CallFramed G r R cells A h.call) (env : Env) (safe : Env.Safe A env) (key : Val) :
    ReachFrame G r R cells A (fun c => ∃ v, SafeVal A v ∧ c = (.ret (.val v), []))
      (resume h (.val key) (.superGetKey env)) := by
  apply (reachFrame_getSuperProp away h.call call env safe key).bind
  intro v hv
  exact reachFrame_pure r R cells A _ ⟨v, hv, rfl⟩

/-- A super call evaluates the arguments with the looked-up callee and the
original receiver saved together in the pending call frame. -/
theorem resumeSuperCallKey_reachFrame (away : Away r R A) (h : Hooks W)
    (call : CallFramed G r R cells A h.call) (env : Env) (safe : Env.Safe A env)
    (key : Val) (args : List Expr) :
    ReachFrame G r R cells A (fun c => ∃ f, SafeVal A f ∧ SafeVal A env.this ∧
      c = (.args env args, [.callArgs f env.this]))
      (resume h (.val key) (.superCallKey env args)) := by
  apply (reachFrame_getSuperProp away h.call call env safe key).bind
  intro f hf
  exact reachFrame_pure r R cells A _ ⟨f, hf, safe.this, rfl⟩

/-- The left operand either survives as the result or gives way to the
right expression in its original environment, with no pending frame. -/
theorem resumeLogicalLeft_reachFrame (h : Hooks W) (env : Env) (op : LogOp)
    (rhs : Expr) (x : Val) (safe : SafeVal A x) :
    ReachFrame G r R cells A (fun c => (SafeVal A x ∧ c = (.ret (.val x), [])) ∨
      c = (.expr env rhs, []))
      (resume h (.val x) (.logicalLeft env op rhs)) := by
  apply (reachFrame_shortCircuits op x).bind
  intro stop _
  cases stop
  · exact reachFrame_pure r R cells A _ (.inr rfl)
  · exact reachFrame_pure r R cells A _ (.inl ⟨safe, rfl⟩)

/-- A pending write retains both the lexical roots and the computed reference.
Short-circuiting instead returns the value from the read. -/
theorem resumeAssignLogicalTarget_reachFrame (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (h : Hooks W)
    (call : CallFramed G r R cells A h.call) (root : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (env : Env) (safe : Env.Safe A env) (ref : Ref) (hr : RefSafe A ref)
    (op : LogOp) (rhs : Expr) :
    ReachFrame G r R cells A (fun c =>
      (∃ old, SafeVal A old ∧ c = (.ret (.val old), [])) ∨
      (Env.Safe A env ∧ RefSafe A ref ∧ c = (.expr env rhs, [.assignPut env ref])))
      (resume h (.ref ref) (.assignLogicalTarget env op rhs)) := by
  apply (reachFrame_getRef away errors h.call call root arrayRoot intrinsic env safe ref hr).bind
  intro old held
  apply (reachFrame_shortCircuits op old).bind
  intro stop _
  cases stop
  · exact reachFrame_pure r R cells A _ (.inr ⟨safe, hr, rfl⟩)
  · exact reachFrame_pure r R cells A _ (.inl ⟨old, held, rfl⟩)

/-- Guarded resumption restores the caller stack on return or throw. Only
evaluation of the right operand pushes a write, retaining its local roots. -/
theorem stepAssignLogicalTarget_reachFrame (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (h : Hooks W)
    (call : CallFramed G r R cells A h.call) (root : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (env : Env) (safe : Env.Safe A env) (ref : Ref) (hr : RefSafe A ref)
    (op : LogOp) (rhs : Expr) (stack : List Frame) :
    ReachFrame G r R cells A (fun c =>
      (∃ old, SafeVal A old ∧ c = (.ret (.val old), stack)) ∨
      (∃ v, SafeVal A v ∧ c = (.raise v, stack)) ∨
      (Env.Safe A env ∧ RefSafe A ref ∧ c = (.expr env rhs, .assignPut env ref :: stack)))
      (step h (.ret (.ref ref), .assignLogicalTarget env op rhs :: stack)) := by
  have next := resumeAssignLogicalTarget_reachFrame away errors h call root arrayRoot intrinsic
    env safe ref hr op rhs
  let start := resume h (.ref ref) (.assignLogicalTarget env op rhs)
  have control : ReachFrame G r R cells A (fun c =>
      (∃ old, SafeVal A old ∧ c = (.ret (.val old), [])) ∨
      (∃ v, SafeVal A v ∧ c = (.raise v, [])) ∨
      (Env.Safe A env ∧ RefSafe A ref ∧ c = (.expr env rhs, [.assignPut env ref])))
      (guarded start) := by
    unfold guarded start
    apply next.request
    intro result ok
    cases result with
    | ok c =>
      rcases ok with stop | pending
      · exact reachFrame_pure r R cells A c (.inl stop)
      · exact reachFrame_pure r R cells A c (.inr (.inr pending))
    | error v => exact reachFrame_pure r R cells A _ (.inr (.inl ⟨v, ok, rfl⟩))
  simp only [step, map_eq_pure_bind]
  apply control.bind
  rintro _ (⟨old, held, rfl⟩ | ⟨v, hv, rfl⟩ | ⟨he, href, rfl⟩)
  · exact reachFrame_pure r R cells A _ (.inl ⟨old, held, rfl⟩)
  · exact reachFrame_pure r R cells A _ (.inr (.inl ⟨v, hv, rfl⟩))
  · exact reachFrame_pure r R cells A _ (.inr (.inr ⟨he, href, rfl⟩))

/-- A completed right operand invokes the saved write, including any
setter effects. A successful write yields that same operand; a throw takes
the caller stack without retrying the write. -/
theorem stepAssignPut_reachFrame (away : Away r R A) (h : Hooks W)
    (call : CallFramed G r R cells A h.call) (env : Env) (safe : Env.Safe A env)
    (ref : Ref) (hr : RefSafe A ref) (v : Val) (hv : SafeVal A v) (stack : List Frame) :
    ReachFrame G r R cells A (fun c => c = (.ret (.val v), stack) ∨
      ∃ e, SafeVal A e ∧ c = (.raise e, stack))
      (step h (.ret (.val v), .assignPut env ref :: stack)) := by
  let write := resume h (.val v) (.assignPut env ref)
  have put : ReachFrame G r R cells A (fun c => c = (.ret (.val v), [])) write := by
    unfold write
    apply (reachFrame_putRef away h.call call env safe ref hr v hv).bind
    intro _ _
    exact reachFrame_pure r R cells A _ rfl
  have guard : ReachFrame G r R cells A (fun c => c = (.ret (.val v), []) ∨
      ∃ e, SafeVal A e ∧ c = (.raise e, [])) (guarded write) := by
    unfold guarded
    apply put.request
    intro result ok
    cases result with
    | ok c => exact reachFrame_pure r R cells A c (.inl ok)
    | error e => exact reachFrame_pure r R cells A _ (.inr ⟨e, ok, rfl⟩)
  simp only [step, map_eq_pure_bind]
  apply guard.bind
  rintro _ (rfl | ⟨e, he, rfl⟩)
  · exact reachFrame_pure r R cells A _ (.inl rfl)
  · exact reachFrame_pure r R cells A _ (.inr ⟨e, he, rfl⟩)

/-- A throw from the operand bypasses the saved write entirely. The state,
thrown value and remaining stack are unchanged. -/
theorem stepAssignPut_raise (h : Hooks W) (env : Env) (ref : Ref) (v : Val)
    (stack : List Frame) (s : State W) :
    step h (.raise v, .assignPut env ref :: stack) s = .ok (.raise v, stack) s := by
  rfl

end CoreJS.Machine

end

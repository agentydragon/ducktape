module

public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.OperatorFrame
public import EsmSplit.CoreJS.Runtime.ClassOps
import EsmSplit.CoreJS.Request.Property

@[expose] public section

/-! Shared frames for super references, prototype reads and short-circuit decisions. -/

namespace CoreJS

variable {W : World}

/-- A super reference retains the home, its current parent if present,
the receiver and the computed key. -/
theorem reachFrame_makeSuperRef_of {r R cells A} {P : Ref → Prop} (away : Away r R A) {env : Env}
    (safe : Env.Safe A env) {key : Val} (hk : SafeVal A key)
    (done : ∀ home parent, env.home = some home →
      RefSafe A (.superProp home parent env.this key) → P (.superProp home parent env.this key)) :
    ReachFrame G r R cells A P (makeSuperRef env.home env.this key : M W Ref) := by
  unfold makeSuperRef
  split
  · rename_i home found
    apply (reachFrame_getNonProxyObj away (safe.home found)).bind
    intro obj safeObj
    exact reachFrame_pure r R cells A (Ref.superProp home obj.proto env.this key)
      (done home obj.proto found ⟨safe.home found, fun p hp => safeObj _ (by simp [Obj.nodes, Option.mem_def.1 hp]), safe.this, hk⟩)
  · exact reachFrame_unknown r R cells A _ _

theorem reachFrame_makeSuperRef {r R cells A} (away : Away r R A) {env : Env}
    (safe : Env.Safe A env) {key : Val} (hk : SafeVal A key) :
    ReachFrame G r R cells A (RefSafe A) (makeSuperRef env.home env.this key : M W Ref) := by
  exact reachFrame_makeSuperRef_of away safe hk fun _ _ _ ok => ok

theorem reachFrame_shortCircuits {r R cells A} (op : LogOp) (v : Val) :
    ReachFrame G r R cells A (fun _ => True) (lift (shortCircuits op v W.hostObject) : M W Bool) :=
  reachFrame_lift _ (fun _ _ => trivial)

theorem reachFrame_getSuperProp {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (env : Env) (safe : Env.Safe A env)
    (key : Val) : ReachFrame G r R cells A (SafeVal A) (getSuperProp call env.home env.this key) := by
  unfold getSuperProp
  split
  · rename_i home found
    apply (reachFrame_toKey r R cells A key).bind
    intro k _
    apply (reachFrame_getNonProxyObj away (safe.home found)).bind
    intro obj safeObj
    cases hparent : obj.proto with
    | some parent =>
      have hp : A (.obj parent) := safeObj _ (by simp [Obj.nodes, hparent])
      exact reachFrame_getFrom away call framed hp env.this safe.this k
    | none => exact reachFrame_typeError "cannot read properties of null super base"
  · exact reachFrame_unknown r R cells A _ _

end CoreJS

end

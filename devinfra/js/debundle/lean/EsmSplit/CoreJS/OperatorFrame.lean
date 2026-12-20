module

public import EsmSplit.CoreJS.Request.Call
public import EsmSplit.CoreJS.Request.Property

@[expose] public section

/-! Frames for primitive conversions, operators and references with a supplied call implementation. -/

namespace CoreJS

variable {W : World}

private theorem binopNumeric_nodes (op : BinOp) (a b v : Val) (hostObject : String → Option HostObjectIdentity)
    (h : binopNumeric op a b hostObject = .ok v) :
    v.nodes = [] := by
  cases op <;> simp only [binopNumeric, Functor.map, Except.map, bind, Except.bind, pure, Except.pure] at h
  all_goals
    repeat' (split at h)
    all_goals cases h <;> rfl

private theorem bigintArith_nodes (op : BinOp) (x y : Int) (v : Val) (h : bigintArith op x y = .ok v) :
    v.nodes = [] := by
  simp only [bigintArith, Functor.map, Except.map] at h
  split at h <;> cases h <;> rfl

private theorem binop_nodes (op : BinOp) (a b v : Val) (hostObject : String → Option HostObjectIdentity)
    (h : binop op a b hostObject = .ok v) :
    v.nodes = [] := by
  unfold binop at h
  split at h <;> (repeat' split at h) <;>
    first
    | exact binopNumeric_nodes _ _ _ _ _ h
    | exact bigintArith_nodes _ _ _ _ h
    | cases h

/-- The primitive binary operators cannot return an object. -/
theorem reachFrame_binop {r R cells A} (op : BinOp) (left right : Val) :
    ReachFrame G r R cells A (SafeVal A) (lift (binop op left right W.hostObject) : M W Val) :=
  reachFrame_lift _ fun value result node edge => by
    rw [binop_nodes op left right value W.hostObject result] at edge; cases edge

private theorem reachFrame_getOrdinaryFrom {r R cells A} (away : Away r R A) (call : Call W)
    (framed :
      ∀ f base, SafeVal A f → SafeVal A base → ReachFrame G r R cells A (SafeVal A) (call f base []))
    {a} (ha : A (.obj a)) (base : Val) (hb : SafeVal A base) (key : PropertyKey) :
    ReachFrame G r R cells A (SafeVal A) (getOrdinaryFromWith (fun x => x) call a base key) := by
  unfold getOrdinaryFromWith
  apply (reachFrame_lookupProp away ha key).bind
  intro result safe
  cases result with
  | none => exact reachFrame_pure r R cells A (P := SafeVal A) Val.undef (by simp [SafeVal, Val.nodes])
  | some prop =>
    have hp := safe prop rfl
    cases prop with
    | data v _ _ _ => exact reachFrame_pure r R cells A v hp
    | accessor getter setter _ _ =>
      have hg : SafeVal A getter := fun node hn => hp node (List.mem_append_left _ hn)
      cases getter with
      | undef => exact reachFrame_pure r R cells A (P := SafeVal A) Val.undef (by simp [SafeVal, Val.nodes])
      | _ => exact framed _ _ hg hb
    | named key _ _ _ => exact reachFrame_displayName key
    | unobserved => exact reachFrame_unknown r R cells A _ _

private theorem reachFrame_primitiveResult {r R cells A} (v : Val) (hv : SafeVal A v)
    {next : M W Val} (hn : ReachFrame G r R cells A (SafeVal A) next) :
    ReachFrame G r R cells A (SafeVal A) (primitiveResult v next) := by
  cases v <;> first
    | exact hn
    | exact reachFrame_unknown _ _ _ _ _ _
    | exact reachFrame_pure _ _ _ _ _ hv

private theorem reachFrame_ordinaryPrimitiveStep {r R cells A} (away : Away r R A) {call : Call W}
    (framed : CallFramed G r R cells A call) {a} (ha : A (.obj a)) (name : String)
    {next : M W Val} (hn : ReachFrame G r R cells A (SafeVal A) next) :
    ReachFrame G r R cells A (SafeVal A) (ordinaryPrimitiveStep call a name next) := by
  have hv := safeVal_obj.mpr ha
  unfold ordinaryPrimitiveStep
  apply (reachFrame_getOrdinaryFrom away call
    (fun f b hf hb => framed f b [] hf hb (by simp)) ha (.obj a) hv _).bind
  intro method hm
  cases method <;> try exact hn
  case obj f =>
    apply (reachFrame_getNonProxyObj away (safeVal_obj.mp hm)).bind
    intro o _
    split
    · exact (framed (.obj f) _ [] hm hv (by simp)).bind fun result safe =>
        reachFrame_primitiveResult result safe hn
    · exact hn
  case host => dsimp only; split <;> first | exact hn | exact reachFrame_unknown _ _ _ _ _ _

theorem reachFrame_defaultPrimitive {r R cells A} (away : Away r R A) {call : Call W}
    (framed : CallFramed G r R cells A call) (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A) (defaultPrimitive call v) := by
  cases v <;> try exact reachFrame_pure _ _ _ _ _ hv
  all_goals try exact reachFrame_unknown _ _ _ _ _ _
  case obj a =>
    have ha := safeVal_obj.mp hv
    have fail : ReachFrame G r R cells A (SafeVal A) (conversionFailure : M W Val) :=
      reachFrame_typeError _
    have ordinary := reachFrame_ordinaryPrimitiveStep away framed ha "valueOf"
      (reachFrame_ordinaryPrimitiveStep away framed ha "toString" fail)
    unfold defaultPrimitive
    apply (reachFrame_getOrdinaryFrom away call
      (fun f b hf hb => framed f b [] hf hb (by simp)) ha (.obj a) hv _).bind
    intro hook hh
    cases hook <;> first
      | exact ordinary
      | exact reachFrame_unknown _ _ _ _ _ _
      | exact (framed _ _ [.str "default"] hh hv (by simp [SafeVal, Val.nodes])).bind fun result safe =>
          reachFrame_primitiveResult result safe fail

theorem reachFrame_applyBinary {r R cells A} (away : Away r R A) {call : Call W}
    (framed : CallFramed G r R cells A call) (op : BinOp) (x y : Val) (hx : SafeVal A x) (hy : SafeVal A y) :
    ReachFrame G r R cells A (SafeVal A) (applyBinary call op x y) := by
  unfold applyBinary
  split
  · exact (reachFrame_defaultPrimitive away framed x hx).bind fun left _ =>
      (reachFrame_defaultPrimitive away framed y hy).bind fun right _ => reachFrame_binop op left right
  · exact reachFrame_binop op x y

private theorem unop_nodes (s : State W) (op : UnOp) (a v : Val) (h : unop s op a = .ok v) :
    v.nodes = [] := by
  cases op <;> simp only [unop, Functor.map, Except.map, pure, Except.pure] at h
  all_goals
    repeat' (split at h)
    all_goals cases h <;> rfl

theorem reachFrame_unop {r R cells A} (away : Away r R A) (op : UnOp) (v : Val)
    (safe : SafeVal A v) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        lift (unop (← getState) op v) : M W Val) := by
  constructor
  · intro s H C _ _
    have same : unop (s.put r H C) op v = unop s op v := by
      cases op <;> try rfl
      cases v <;> try rfl
      case obj a =>
        have outside : a.region ≠ r := away.region _ (safeVal_obj.1 safe)
        simp [unop, typeOf, isCallable, State.objAt_put, outside]
        rfl
    simp only [M.bind_apply, getState]
    rw [same]
    cases unop s op v with
    | ok value => rfl
    | error why => cases why <;> rfl
  · intro s _ _
    simp only [M.bind_apply, getState]
    cases unop s op v with
    | ok value => exact Preserves.refl r R s
    | error why => cases why <;> exact Preserves.refl r R s
  · intro s hs _
    simp only [M.bind_apply, getState]
    cases h : unop s op v with
    | ok value =>
      exact
        ⟨(fun node edge => by
            rw [unop_nodes s op v value h] at edge; cases edge),
          hs⟩
    | error why =>
      cases why with
      | error kind message => exact ⟨(fun _ hn => by cases hn), hs⟩
      | unknown why => exact hs
  · intro s _ _ roots
    simp only [M.bind_apply, getState]
    cases unop s op v with
    | ok value => exact roots
    | error why => cases why <;> exact roots

def RefSafe (A : HeapNode → Prop) : Ref → Prop
  | .name _ | .frozen _ => True
  | .prop o k => SafeVal A o ∧ SafeVal A k
  | .superProp home parent receiver k =>
    A (.obj home) ∧ (∀ p ∈ parent, A (.obj p)) ∧ SafeVal A receiver ∧ SafeVal A k

theorem reachFrame_getRef {r R cells A} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (call : Call W)
    (framed : CallFramed G r R cells A call) (root : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (env : Env)
    (safe : Env.Safe A env) (ref : Ref) (hr : RefSafe A ref) :
    ReachFrame G r R cells A (SafeVal A) (getRef call env ref) := by
  cases ref with
  | name x
  | frozen x => exact reachFrame_readVar away errors env x safe
  | prop o k => exact reachFrame_getProp away call framed root arrayRoot intrinsic o k hr.1
  | superProp home parent receiver k =>
    cases parent with
    | none => exact reachFrame_typeError "cannot read properties of null super base"
    | some parent =>
      exact
        (reachFrame_toKey r R cells A k).bind fun key _ =>
          reachFrame_getFrom away call framed (hr.2.1 parent rfl) receiver hr.2.2.1 key

theorem reachFrame_putRef {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (env : Env) (safe : Env.Safe A env)
    (ref : Ref) (hr : RefSafe A ref) (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (putRef call env ref v) := by
  cases ref with
  | name x => exact reachFrame_writeVar away env x v safe hv
  | frozen _ => exact reachFrame_typeError "assignment to constant variable"
  | prop o k => exact reachFrame_setProp away call framed o k v hr.1 hv
  | superProp home parent receiver k =>
    apply (reachFrame_getNonProxyObj away hr.1).bind
    intro obj _
    split
    · exact reachFrame_unknown r R cells A _ _
    · cases parent with
      | none => exact reachFrame_typeError "cannot set properties of null super base"
      | some parent =>
        exact
          (reachFrame_toKey r R cells A k).bind fun key _ =>
            reachFrame_setFromWith away call framed (hr.2.1 parent rfl) receiver hr.2.2.1 key v
              hv

end CoreJS

end

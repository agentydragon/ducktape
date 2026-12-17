module

public import EsmSplit.CoreJS.InvocationFrame

@[expose] public section

/-! Frame the expression evaluator's cases, given frames for its smaller evaluations and calls. -/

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

theorem evalArgs_reachFrame_step {r R cells A n} {env : Env}
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (tail :
      ∀ es, ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs n env es : M W _))
    (iterate :
      ∀ v,
        SafeVal A v →
          ReachFrame G r R cells A (fun vs => ∀ x ∈ vs, SafeVal A x)
            (iteratorValues n (callFn n) v : M W _))
    (es : List Expr) :
    ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs (n + 1) env es : M W _) := by
  cases es with
  | nil => exact reachFrame_pure r R cells A [] (by simp)
  | cons e es =>
    unfold evalArgs
    generalize e.argument = arg
    obtain ⟨spread, operand⟩ := arg
    apply (eval operand).bind
    intro v hv
    have expanded :
      ReachFrame G r R cells A (fun vs => ∀ x ∈ vs, SafeVal A x)
        (if spread then iteratorValues n (callFn n) v else pure [v] : M W (List Val)) := by
      cases spread
      · exact reachFrame_pure r R cells A [v] (by simpa using hv)
      · exact iterate v hv
    cases spread <;> apply expanded.bind <;> intro vs hs <;>
      exact
        (tail es).bind fun rest hr =>
          reachFrame_pure r R cells A (vs ++ rest) fun x h =>
            (List.mem_append.mp h).elim (hs x) (hr x)

/-- A super reference retains the home, its current parent if present,
the receiver and the computed key. -/
theorem reachFrame_makeSuperRef {r R cells A} (away : Away r R A) {env : Env}
    (safe : Env.Safe A env) {key : Val} (hk : SafeVal A key) :
    ReachFrame G r R cells A (RefSafe A) (makeSuperRef env.home env.this key : M W Ref) := by
  unfold makeSuperRef
  split
  · rename_i home found
    apply (reachFrame_getNonProxyObj away (safe.home found)).bind
    intro obj safeObj
    exact reachFrame_pure r R cells A (Ref.superProp home obj.proto env.this key)
      ⟨safe.home found, fun p hp => safeObj _ (by simp [Obj.nodes, Option.mem_def.1 hp]), safe.this, hk⟩
  · exact reachFrame_unknown r R cells A _ _

theorem evalTarget_reachFrame_step {r R cells A n} (away : Away r R A) {env : Env}
    (safe : Env.Safe A env)
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (target : Target) :
    ReachFrame G r R cells A (RefSafe A) (evalTarget (n + 1) env target : M W Ref) := by
  cases target with
  | var x => exact reachFrame_pure r R cells A (Ref.name x) trivial
  | frozen x => exact reachFrame_pure r R cells A (Ref.frozen x) trivial
  | member o k =>
    exact
      (eval o).bind fun base hb =>
        (eval k).bind fun key hk => reachFrame_pure r R cells A (Ref.prop base key) ⟨hb, hk⟩
  | superMember k =>
    exact (eval k).bind fun _ hk => reachFrame_makeSuperRef away safe hk

private theorem reachFrame_shortCircuits {r R cells A} (op : LogOp) (v : Val) :
    ReachFrame G r R cells A (fun _ => True) (lift (shortCircuits op v W.hostObject) : M W Bool) :=
  reachFrame_lift _ (fun _ _ => trivial)

private theorem reachFrame_toNumber {r R cells A} (v : Val) :
    ReachFrame G r R cells A (fun _ => True) (lift (toNumber v) : M W Float) :=
  reachFrame_lift _ (fun _ _ => trivial)

private theorem reachFrame_getSuperProp {r R cells A} (away : Away r R A) (call : Call W)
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

theorem evalExpr_reachFrame_step {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A) (env : Env)
    (safe : Env.Safe A env) (root : A (.obj objectProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (primitive :
      ∀ p vs,
        (∀ v ∈ vs, SafeVal A v) →
          ReachFrame G r R cells A (SafeVal A) (prim (callFn n) p vs : M W Val))
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (args :
      ∀ es, ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs n env es : M W _))
    (target : ∀ t, ReachFrame G r R cells A (RefSafe A) (evalTarget n env t : M W Ref))
    (call : CallFramed G r R cells A (callFn n : Call W))
    (construct :
      ∀ f vs,
        SafeVal A f →
          (∀ v ∈ vs, SafeVal A v) → ReachFrame G r R cells A (SafeVal A) (construct n f vs : M W Val))
    (make : ∀ f, ReachFrame G r R cells A (SafeVal A) (makeFunc env f : M W Val))
    (regexpRoot : A (.obj regexpProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (makeObject :
      ∀ ps, ReachFrame G r R cells A (SafeVal A) (evalExpr (n + 1) env (.obj ps) : M W Val))
    (makeArray :
      ∀ es, ReachFrame G r R cells A (SafeVal A) (evalExpr (n + 1) env (.arr es) : M W Val))
    (makeClass :
      ∀ name self f members,
        ReachFrame G r R cells A (SafeVal A)
          (evalExpr (n + 1) env (.cls name self f members) : M W Val))
    (extendClass :
      ∀ name self base members ctor,
        ReachFrame G r R cells A (SafeVal A)
          (evalExpr (n + 1) env (.derived name self base members ctor) : M W Val))
    (e : Expr) : ReachFrame G r R cells A (SafeVal A) (evalExpr (n + 1) env e : M W Val) := by
  have get := reachFrame_getProp away (callFn n) call root arrayRoot intrinsic
  have getRef' := reachFrame_getRef away errors (callFn n) call root arrayRoot intrinsic env safe
  have putRef' := reachFrame_putRef away (callFn n) call env safe
  have undef : ReachFrame G r R cells A (SafeVal A) (pure Val.undef : M W Val) :=
    reachFrame_pure r R cells A Val.undef (fun _ hn => by cases hn)
  have unary op input := (eval input).bind fun v hv => reachFrame_unop away op v hv
  cases e with
  | undef => exact undef
  | null
  | bool _
  | num _
  | str _
  | host _ => exact reachFrame_pure r R cells A _ (fun _ hn => by cases hn)
  | var x => exact reachFrame_readVar away errors env x safe
  | this => exact reachFrame_pure r R cells A env.this safe.this
  | func f => exact make f
  | regexp
    data =>
    have edges : ∀ node ∈ (regexpObject data).nodes, A node := by
      simpa [regexpObject, Obj.nodes, Property.nodes, Val.nodes] using regexpRoot
    exact
      (allocate _ edges).bind fun a ha => reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
  | obj ps => exact makeObject ps
  | arr es => exact makeArray es
  | cls name self f members => exact makeClass name self f members
  | derived name self base members ctor => exact extendClass name self base members ctor
  | spreadArg _ => exact reachFrame_unknown r R cells A _ _
  | get o k => exact (eval o).bind fun base hb => (eval k).bind fun key _ => get base key hb
  | getSuper k =>
    exact (eval k).bind fun key _ => reachFrame_getSuperProp away (callFn n) call env safe key
  | chain base steps superReceiver =>
    apply (eval base).bind
    intro value hv
    have hu : SafeVal A .undef := fun _ hn => by cases hn
    have frame (steps : List (ChainStep Expr)) (value receiver : Val) (skipped : Bool)
        (hv : SafeVal A value) (hr : SafeVal A receiver) :
        ReachFrame G r R cells A (SafeVal A)
          (evalChain (evalExpr n env) (evalArgs n env) (callFn n) steps value receiver skipped : M W _) := by
      induction steps generalizing value receiver skipped with
      | nil => exact reachFrame_pure r R cells A value hv
      | cons step rest next =>
        cases step with
        | boundary => exact next value receiver false hv hr
        | guard =>
          cases skipped
          · apply (reachFrame_shortCircuits .nullish value).bind
            intro present _
            cases present
            · exact next .undef .undef true hu hu
            · exact next value receiver false hv hr
          · exact next value receiver true hv hr
        | get key =>
          cases skipped
          · exact (eval key).bind fun k _ =>
              (get value k hv).bind fun p hp => next p value false hp hv
          · exact next value receiver true hv hr
        | call argv =>
          cases skipped
          · exact (args argv).bind fun vs hs =>
              (call value receiver vs hv hr hs).bind fun result h => next result .undef false h hu
          · exact next value receiver true hv hr
    exact frame steps value _ false hv (by cases superReceiver <;> first | exact hu | exact safe.this)
  | hasProp k o =>
    exact
      (eval k).bind fun key _ => (eval o).bind fun base hb => reachFrame_hasProp away root key base hb
  | delete o k =>
    exact
      (eval o).bind fun base hb => (eval k).bind fun key _ => reachFrame_deleteProp away base key hb
  | assign t rhs =>
    exact
      (target t).bind fun ref hr =>
        (eval rhs).bind fun v hv =>
          (putRef' ref hr v hv).bind fun _ _ => reachFrame_pure r R cells A v hv
  | assignOp t op rhs =>
    exact
      (target t).bind fun ref hr =>
        (getRef' ref hr).bind fun old ho =>
          (eval rhs).bind fun right hy =>
            (reachFrame_applyBinary away call op old right ho hy).bind fun v hv =>
              (putRef' ref hr v hv).bind fun _ _ => reachFrame_pure r R cells A v hv
  | assignLogical t op rhs =>
    simp only [evalExpr]
    apply (target t).bind
    intro ref hr
    apply (getRef' ref hr).bind
    intro old ho
    apply (reachFrame_shortCircuits op old).bind
    intro skip _
    cases skip
    · exact
        (eval rhs).bind fun v hv =>
          (putRef' ref hr v hv).bind fun _ _ => reachFrame_pure r R cells A v hv
    · exact reachFrame_pure r R cells A old ho
  | update t inc pre =>
    simp only [evalExpr]
    apply (target t).bind
    intro ref hr
    apply (getRef' ref hr).bind
    intro v _
    split
    · rename_i old _
      exact
        (putRef' ref hr (.bigint (if inc then old + 1 else old - 1)) (fun _ hn => by cases hn)).bind fun _ _ =>
          reachFrame_pure r R cells A
            (Val.bigint (if pre then (if inc then old + 1 else old - 1) else old)) (fun _ hn => by cases hn)
    · exact
        (reachFrame_toNumber v).bind fun old _ =>
          let new := if inc then old + 1.0 else old - 1.0
          (putRef' ref hr (.num new) (fun _ hn => by cases hn)).bind fun _ _ =>
            reachFrame_pure r R cells A (Val.num (if pre then new else old))
              (fun _ hn => by cases hn)
  | call f es =>
    exact
      (eval f).bind fun v hv =>
        (args es).bind fun vs hs => call v .undef vs hv (fun _ hn => by cases hn) hs
  | callMethod o k es =>
    exact
      (eval o).bind fun base hb =>
        (eval k).bind fun key _ =>
          (get base key hb).bind fun f hf => (args es).bind fun vs hvs => call f base vs hf hb hvs
  | callSuper k es =>
    simp only [evalExpr]
    apply (eval k).bind
    intro key _
    apply (reachFrame_getSuperProp away (callFn n) call env safe key).bind
    intro f hf
    exact (args es).bind fun vs hvs => call f env.this vs hf safe.this hvs
  | new f es => exact (eval f).bind fun c hc => (args es).bind fun vs hs => construct c vs hc hs
  | prim p es => exact (args es).bind fun vs hs => primitive p vs hs
  | unary op input =>
    cases op
    case typeof =>
      cases input
      case var x =>
        simp only [evalExpr]
        split
        · exact reachFrame_pure r R cells A _ (fun _ hn => by cases hn)
        · exact
            (reachFrame_readVar away errors env x safe).bind fun v hv => reachFrame_unop away .typeof v hv
      all_goals exact unary .typeof _
    all_goals exact unary _ _
  | binary op a b =>
    exact (eval a).bind fun x hx => (eval b).bind fun y hy => reachFrame_applyBinary away call op x y hx hy
  | logical op a b =>
    simp only [evalExpr]
    apply (eval a).bind
    intro v hv
    apply (reachFrame_shortCircuits op v).bind
    intro skip _
    cases skip
    · exact eval b
    · exact reachFrame_pure r R cells A v hv
  | cond c t e =>
    simp only [evalExpr]
    apply (eval c).bind
    intro v _
    apply (reachFrame_lift (toBoolean v W.hostObject) (P := fun _ => True) fun _ _ => trivial).bind
    intro test _
    cases test
    · exact eval e
    · exact eval t
  | seq a b => exact (eval a).bind fun _ _ => eval b

end CoreJS

end

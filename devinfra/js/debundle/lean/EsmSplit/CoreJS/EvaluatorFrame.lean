module

public import EsmSplit.CoreJS.ExpressionFrame
public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.IteratorFrame
public import EsmSplit.CoreJS.ObjectFrame
public import EsmSplit.CoreJS.OpaqueClosureFrame
public import EsmSplit.CoreJS.Request.Dispatch
public import EsmSplit.CoreJS.Request.EvalFrame
public import EsmSplit.CoreJS.StatementFrame

@[expose] public section

/-! Prove the reachability frame for the actual mutually recursive CoreJS evaluator by fuel induction. -/

namespace CoreJS

variable {W : World}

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

private theorem reachFrame_toNumber {r R cells A} (v : Val) :
    ReachFrame G r R cells A (fun _ => True) (lift (toNumber v) : M W Float) :=
  reachFrame_lift _ (fun _ _ => trivial)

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

theorem evalFields_reachFrame_step {r R cells A n} (away : Away r R A) (env : Env) {a : Addr}
    (ha : A (.obj a)) (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (rest : ∀ fs, ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit))
    (fs : List (PropertyKey × Expr)) :
    ReachFrame G r R cells A (fun _ => True) (evalFields (n + 1) env a fs : M W Unit) := by
  cases fs with
  | nil => exact reachFrame_pure r R cells A () trivial
  | cons f fs =>
    obtain ⟨key, initial⟩ := f
    apply (eval initial).bind
    intro v hv
    cases initial.installsPrivate <;> simp only [Bool.false_eq_true, ↓reduceIte]
    · exact (reachFrame_createData away ha key v hv).bind fun _ _ => rest fs
    · exact (reachFrame_pure r R cells A (P := fun _ => True) () trivial).bind fun _ _ => rest fs

theorem evalProps_reachFrame_step {r R cells A n} (away : Away r R A) (env : Env) {a : Addr}
    (ha : A (.obj a))
    (getter :
      CallFramed G r R cells A (callFn n : Call W))
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (make :
      ∀ home : Addr,
        A (.obj home) →
          ∀ key : PropertyKey,
            ∀ affix : String,
              ∀ f,
                ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val))
    (rest : ∀ ps, ReachFrame G r R cells A (fun _ => True) (evalProps n env a ps : M W Unit))
    (ps : List PropDef) :
    ReachFrame G r R cells A (fun _ => True) (evalProps (n + 1) env a ps : M W Unit) := by
  cases ps with
  | nil => exact reachFrame_pure r R cells A () trivial
  | cons head tail =>
    simp only [evalProps]
    cases head with
    | init k v =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      exact
        (eval v).bind fun value hv =>
          (reachFrame_createData away ha key value hv).bind fun _ _ => rest tail
    | method k f =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      exact
        (make a ha key "" f).bind fun value hv =>
          (reachFrame_createData away ha key value hv).bind fun _ _ => rest tail
    | getter k f =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      apply (make a ha key "get " f).bind
      intro getter safe
      exact
        (reachFrame_defineOwn away ha key _
              ⟨descriptorNone_safe, descriptorField_safe safe, descriptorNone_safe⟩).bind
          fun _ _ => rest tail
    | setter k f =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      apply (make a ha key "set " f).bind
      intro setter safe
      exact
        (reachFrame_defineOwn away ha key _
              ⟨descriptorNone_safe, descriptorNone_safe, descriptorField_safe safe⟩).bind
          fun _ _ => rest tail
    | spread e excluded =>
      exact
        (eval e).bind fun source hs =>
          (reachFrame_copySpread away (callFn n) getter ha excluded source hs).bind fun _ _ =>
            rest tail
    | proto e =>
      apply (eval e).bind
      intro v hv
      cases v
      case obj parent =>
        exact
          (reachFrame_directProto away ha (some parent)
                (fun p hp => by
                  cases hp; exact safeVal_obj.1 hv)).bind
            fun _ _ => rest tail
      case null =>
        exact
          (reachFrame_directProto away ha none (fun _ h => by cases h)).bind fun _ _ => rest tail
      case host name => exact reachFrame_unknown r R cells A _ _
      all_goals exact rest tail

theorem evalMembers_reachFrame_step {r R cells A n} (away : Away r R A) (env : Env) {proto c : Addr}
    (hp : A (.obj proto)) (hc : A (.obj c))
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (make :
      ∀ home : Addr,
        A (.obj home) →
          ∀ key affix f,
            ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val))
    (rest : ∀ ms, ReachFrame G r R cells A (fun _ => True) (evalMembers n env proto c ms : M W _))
    (ms : List ClassMember) :
    ReachFrame G r R cells A (fun _ => True) (evalMembers (n + 1) env proto c ms : M W _) := by
  cases ms with
  | nil => exact reachFrame_pure r R cells A [] trivial
  | cons head tail =>
    simp only [evalMembers]
    have hs (static : Bool) : A (.obj (if static then c else proto)) := by
      cases static
      · exact hp
      · exact hc
    cases head with
    | method static k f =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      apply (make _ (hs static) key "" f).bind
      intro v hv
      apply
        (reachFrame_defineOwn away (hs static) key _
            ⟨descriptorField_safe hv, descriptorNone_safe, descriptorNone_safe⟩).bind
      intro _ _
      exact (rest tail).bind fun xs _ => reachFrame_pure r R cells A xs trivial
    | getter static k f =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      apply (make _ (hs static) key "get " f).bind
      intro v hv
      apply
        (reachFrame_defineOwn away (hs static) key _
            ⟨descriptorNone_safe, descriptorField_safe hv, descriptorNone_safe⟩).bind
      intro _ _
      exact (rest tail).bind fun xs _ => reachFrame_pure r R cells A xs trivial
    | setter static k f =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      apply (make _ (hs static) key "set " f).bind
      intro v hv
      apply
        (reachFrame_defineOwn away (hs static) key _
            ⟨descriptorNone_safe, descriptorNone_safe, descriptorField_safe hv⟩).bind
      intro _ _
      exact (rest tail).bind fun xs _ => reachFrame_pure r R cells A xs trivial
    | field static k _ =>
      apply (eval k).bind
      intro kv _
      apply (reachFrame_toKey r R cells A kv).bind
      intro key _
      exact (rest tail).bind fun xs _ => reachFrame_pure r R cells A ((static, key) :: xs) trivial
    | staticBlock _ => exact (rest tail).bind fun xs _ => reachFrame_pure r R cells A xs trivial

theorem evalArray_reachFrame_step {r R cells A n} (env : Env) (root : A (.obj arrayProto))
    (args :
      ∀ es, ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs n env es : M W _))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (es : List Expr) :
    ReachFrame G r R cells A (SafeVal A) (evalExpr (n + 1) env (.arr es) : M W Val) :=
  (args es).bind fun values hv =>
    (allocate _ (literalArray_nodes root values hv)).bind fun a ha =>
      reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)

theorem evalClass_reachFrame_step {r R cells A n} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (bindings : ∀ a : Addr, Runs G r a.region → A (.cell a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto)) (env : Env) (safe : Env.Safe A env)
    (evalMemberList :
      ∀ e proto c ms,
        (∀ node ∈ Env.nodes e, A node) →
          A (.obj proto) →
          A (.obj c) → ReachFrame G r R cells A (fun _ => True) (evalMembers n e proto c ms : M W _))
    (eval :
      ∀ e exp,
        (∀ node ∈ Env.nodes e, A node) →
          ReachFrame G r R cells A (SafeVal A) (evalExpr n e exp : M W Val))
    (name : DisplayName) (self : Bool) (ctor : Func) (members : List ClassMember) :
    ReachFrame G r R cells A (SafeVal A)
      (evalExpr (n + 1) env (.cls name self ctor members) : M W Val) := by
  simp only [evalExpr]
  apply (reachFrame_selfScope away bindings env self name.spelling safe).bind
  intro localEnv hlocal
  exact classAfterScope_frame (evalExpr n) (evalMembers n) away objects objectRoot functionRoot localEnv hlocal name self ctor members
    (fun proto c => evalMemberList localEnv proto c members hlocal)
    (fun c _ e safe hc => reachFrame_staticInitializers away _ (fun exp => eval e exp safe) c hc _)

theorem evalDerived_reachFrame_step {r R cells A n} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (bindings : ∀ a : Addr, Runs G r a.region → A (.cell a)) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (functionRoot : A (.obj functionProto))
    (env : Env) (safe : Env.Safe A env)
    (call : CallFramed G r R cells A (callFn n : Call W))
    (eval :
      ∀ e exp,
        (∀ node ∈ Env.nodes e, A node) →
          ReachFrame G r R cells A (SafeVal A) (evalExpr n e exp : M W Val))
    (evalMemberList :
      ∀ e proto c ms,
        (∀ node ∈ Env.nodes e, A node) →
          A (.obj proto) →
          A (.obj c) → ReachFrame G r R cells A (fun _ => True) (evalMembers n e proto c ms : M W _))
    (name : DisplayName) (self : Bool) (base : Expr) (members : List ClassMember)
    (ctor : Option (List Stmt × SuperCall × Func)) :
    ReachFrame G r R cells A (SafeVal A)
      (evalExpr (n + 1) env (.derived name self base members ctor) : M W Val) := by
  simp only [evalExpr]
  apply (reachFrame_selfScope away bindings env self name.spelling safe).bind
  intro localEnv hlocal
  apply (eval localEnv base hlocal).bind
  intro proto hp
  apply (reachFrame_classParents away (callFn n) call objectRoot arrayRoot intrinsic functionRoot proto hp).bind
  intro parents guard
  refine
    reachFrame_finishDerived away objects localEnv hlocal name self members parents ctor guard
      (evalMembers n) (fun a b ha hb => evalMemberList localEnv a b members hlocal ha hb) _ ?_
  intro c keys hc
  have staticEnv :=
    Env.Safe.setHome (Env.Safe.setThis hlocal (safeVal_obj.2 hc)) (some c) (by simpa)
  exact reachFrame_staticInitializers away _ (fun e => eval _ e staticEnv) c hc _

theorem callFn_reachFrame_of_steps {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (prev : CallFramed G r R cells A (callFn n : Call W))
    (promiseRoot : A (.obj promiseProto)) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (regexpRoot : A (.obj regexpProto))
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (conversation : ConversationFramed G r R A (converse (W := W) n))
    (reflectGet :
      ∀ args, (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A)
          (reflectedGetWith (W := W) (m := M W) (fun run => run) (callFn (W := W) n) args))
    (reflectSet :
      ∀ args, (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A)
          (reflectedSetWith (W := W) (m := M W) (fun run => run) (callFn (W := W) n) args))
    (primitive :
      ∀ op args, (∀ value ∈ args, SafeVal A value) →
        ReachFrame G r R cells A (SafeVal A)
          (prim (W := W) (callFn (W := W) n) op args))
    (run :
      ∀ f closed this args,
        Env.Safe A closed →
          SafeVal A this →
          (∀ a ∈ args, SafeVal A a) →
          ReachFrame G r R cells A (SafeVal A)
            (do
              let env ← enterFunction f closed this args
              Flow.functionResult (← execStmts n env f.body) : M W Val))
    (runAsync :
      AsyncPrefix.ObjectFramed G r R cells A (callFn n : Call W) →
      ∀ f closed this args promise,
        Env.Safe A closed →
          SafeVal A this →
          (∀ a ∈ args, SafeVal A a) →
          A (.obj promise) →
          ReachFrame G r R cells A (fun result => ∀ value, result = some value → SafeVal A value)
            (do runAsyncBody (callFn n) (execStmts n) promise (← enterFunction f closed this args) f.body : M W (Option Val))) :
    CallFramed G r R cells A (callFn (n + 1) : Call W) := by
  intro callee this args hc ht ha
  by_cases reflectedGet : callee = .host IntrinsicName.reflectGet
  · subst callee
    exact reflectGet args ha
  by_cases reflectedSet : callee = .host IntrinsicName.reflectSet
  · subst callee
    exact reflectSet args ha
  by_cases native : callee = .host Object.definePropertiesHandle
  · subst callee
    exact primitive .defineProperties args ha
  by_cases reflected : callee = .host IntrinsicName.reflectDefineProperty
  · subst callee
    exact primitive .reflectDefineProperty args ha
  by_cases define : callee = .host Object.definePropertyHandle
  · subst callee
    exact primitive .defineProperty args ha
  by_cases read : callee = .host IntrinsicName.objectGetOwnPropertyDescriptor
  · subst callee
    exact primitive .getOwnPropertyDescriptor args ha
  have regular : callFn (W := W) (n + 1) callee this args =
      withArgumentsTag (callFn n) callee this
        (withKeyReflection (callFn n) callee (args.headD .undef)
          (dispatchCall (fun run => run) (runLocalCall (callFn n) (execStmts n)) (converse n) callee this args)) := by
    cases callee with
    | host name =>
      have notReflectGet : name ≠ IntrinsicName.reflectGet :=
        fun same => reflectedGet (congrArg Val.host same)
      have notReflectSet : name ≠ IntrinsicName.reflectSet :=
        fun same => reflectedSet (congrArg Val.host same)
      have different : name ≠ Object.definePropertiesHandle :=
        fun same => native (congrArg Val.host same)
      have notReflected : name ≠ IntrinsicName.reflectDefineProperty :=
        fun same => reflected (congrArg Val.host same)
      have notDefine : name ≠ Object.definePropertyHandle :=
        fun same => define (congrArg Val.host same)
      have notRead : name ≠ IntrinsicName.objectGetOwnPropertyDescriptor :=
        fun same => read (congrArg Val.host same)
      simp [callFn]
    | _ => rfl
  rw [regular]
  apply reachFrame_withArgumentsTag away (callFn n) prev callee this ht
  apply reachFrame_withKeyReflection away errors arrayRoot outside (callFn n) prev
  · cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons target rest => exact ha target (by simp)
  refine dispatchCall_reachFrame away errors objectRoot arrayRoot regexpRoot outside conversation
    (runLocalCall (callFn n) (execStmts n)) ?_ callee this args hc ht ha
  intro f closed self vs caps hs hv
  unfold runLocalCall
  split
  · have framed := AsyncPrefix.resolveObject_reachFrame away errors prev primitive
    exact AsyncPrefix.invokeBody_reachFrame away promiseProto promiseRoot outside framed
      fun promise hp => runAsync framed f closed self vs promise caps hs hv hp
  · exact run f closed self vs caps hs hv

private theorem objectProto_safe {A : HeapNode → Prop} {o : Obj} (safe : ∀ n ∈ o.nodes, A n)
    {parent : Addr} (hp : o.proto = some parent) : SafeVal A (.obj parent) :=
  safeVal_obj.2 (safe (.obj parent) (by simp [Obj.nodes, hp]))

private theorem reachFrame_constructorReceiver {r R cells A} (root : A (.obj objectProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (proto : Val) (safe : SafeVal A proto) :
    ReachFrame G r R cells A (fun a => A (.obj a))
      (constructorReceiver proto : M W Addr) := by
  cases proto with
  | obj parent =>
    simp only [constructorReceiver, constructorProto, pure_bind]
    apply allocate
    simpa [Obj.nodes] using (safeVal_obj.1 safe)
  | host _ =>
    exact reachFrame_unknown r R cells A _ _
  | error _ _ =>
    exact reachFrame_unknown r R cells A _ _
  | _ =>
    simp only [constructorReceiver, constructorProto, pure_bind]
    apply allocate
    simpa [Obj.nodes] using root

private theorem reachFrame_baseConstructorResult {r R cells A}
    (receiver : Addr) (hr : SafeVal A (.obj receiver)) (result : Val) (hs : SafeVal A result) :
    ReachFrame G r R cells A (SafeVal A)
      (baseConstructorResult (.obj receiver) result : M W Val) := by
  cases result with
  | obj _ => exact reachFrame_pure r R cells A _ hs
  | error _ _ => exact reachFrame_pure r R cells A _ hs
  | host name =>
    by_cases object : (W.hostObject name).isSome
    · simp [baseConstructorResult, object]
      exact reachFrame_pure r R cells A _ hs
    · simp [baseConstructorResult, object]
      exact reachFrame_unknown r R cells A _ _
  | _ =>
    exact reachFrame_pure r R cells A _ hr

private theorem reachFrame_initDerivedFields {r R cells A n}
    (run :
      ∀ env a fs,
        Env.Safe A env →
          A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit))
    (closed : Env) (safe : Env.Safe A closed) (receiver : Val) (hr : SafeVal A receiver)
    (fields : List (PropertyKey × Expr)) :
    ReachFrame G r R cells A (fun _ => True)
      (initDerivedFields (evalFields n) closed receiver fields : M W Unit) := by
  unfold initDerivedFields
  split
  · exact reachFrame_pure r R cells A () trivial
  · cases receiver <;> try exact reachFrame_unknown r R cells A _ _
    exact run _ _ _ (safe.setThis hr) (safeVal_obj.1 hr)

/-- Constructor dispatch preserves reachability through allocation, argument evaluation and smaller calls. -/
theorem constructTarget_reachFrame_of_steps {r R cells A n} (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (iteratorRoot : A (.obj arrayIteratorProto)) (root : A (.obj objectProto))
    (collectionRoot : ∀ k, A (.obj (collectionProto k)))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (regexpRoot : A (.obj regexpProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (getter :
      CallFramed G r R cells A (callFn n : Call W))
    (conversation : ConversationFramed G r R A (converse (W := W) n))
    (fields :
      ∀ env a fs,
        Env.Safe A env →
          A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit))
    (enter :
      ∀ f closed this args target,
        Env.Safe A closed →
          SafeVal A this →
          (∀ a ∈ args, SafeVal A a) →
          SafeVal A target →
          ReachFrame G r R cells A (fun env => Env.Safe A env)
            (enterFunction f closed this args target : M W Env))
    (stmts :
      ∀ env ss,
        Env.Safe A env →
          ReachFrame G r R cells A (fun flow => ∀ v, flow = .ret v → SafeVal A v)
            (execStmts n env ss : M W Flow))
    (evalArgsFrame :
      ∀ env es,
        Env.Safe A env →
          ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
            (evalArgs n env es : M W (List Val)))
    (smaller :
      ∀ target callee args,
        SafeVal A target →
          SafeVal A callee →
          (∀ a ∈ args, SafeVal A a) →
          ReachFrame G r R cells A (SafeVal A) (constructTarget n target callee args : M W Val))
    (target callee : Val) (args : List Val) (safeTarget : SafeVal A target)
    (safeCallee : SafeVal A callee) (safeArgs : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (constructTarget (n + 1) target callee args : M W Val) := by
  cases callee
  case host name =>
    exact
      reachFrame_constructHost away intrinsic errors collectionRoot iteratorRoot arrayRoot regexpRoot allocate
        (reachFrame_hostNew conversation name target args safeTarget safeArgs) name target args
        safeArgs
  case obj a =>
    simp only [constructTarget, dispatchConstruct]
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safeCallee)).bind
    intro o safe
    cases hc : o.code with
    | none => exact reachFrame_typeError "not a constructor"
    | some code =>
      have caps := objectCode_safe safe hc
      have parentRun (original : Obj) (safeObj : ∀ node ∈ original.nodes, A node) (vs : List Val)
        (hvs : ∀ v ∈ vs, SafeVal A v) :
        ReachFrame G r R cells A (SafeVal A)
          (constructParent (constructTarget n target) original.proto vs : M W Val) := by
        unfold constructParent
        cases hp : original.proto with
        | none => exact reachFrame_typeError "superclass is not a constructor"
        | some p =>
          have parent := objectProto_safe safeObj hp
          apply (reachFrame_isConstructor away (.obj p) parent).bind
          intro test _
          cases test
          · exact reachFrame_typeError "superclass is not a constructor"
          · exact smaller target (.obj p) vs safeTarget parent hvs
      have active := reachFrame_getNonProxyObj (W := W) (G := G) (cells := cells) away (safeVal_obj.1 safeCallee)
      cases code with
      | host name =>
        simp only []
        split
        · simp only [constructDirectObject]
          split
          · exact reachFrame_unknown r R cells A _ _
          split
          · refine (allocate _ ?_).bind fun a ha =>
              reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
            simpa [Obj.nodes] using root
          · apply reachFrame_objectIdentity away
            cases args with
            | nil => simp [SafeVal, Val.nodes]
            | cons v rest => exact safeArgs v (by simp)
        split
        · unfold constructCollectionParent
          split
          · apply (reachFrame_getProp away (callFn n) getter root arrayRoot intrinsic target (.str "prototype")
              safeTarget).bind
            intro proto hp
            cases proto <;> try exact reachFrame_unknown r R cells A _ _
            case obj parent =>
              refine (allocate _ fun node h => ?_).bind fun a ha =>
                reachFrame_pure r R cells A (Val.obj a) (safeVal_obj.2 ha)
              split at h <;>
                simp [collectionObject, Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData,
                  Obj.mapValueCursor, Obj.proxy] at h <;> subst node <;> exact safeVal_obj.1 hp
          · exact reachFrame_unknown r R cells A _ _
        · exact reachFrame_hostNew conversation name target args safeTarget safeArgs
      | awaitResume | awaitContinuation => exact reachFrame_typeError "not a constructor"
      | derived =>
        exact active.bind fun original safeObj => parentRun original safeObj args safeArgs
      | derivedFields closed fs =>
        apply active.bind
        intro original safeObj
        apply (parentRun original safeObj args safeArgs).bind
        intro receiver hr
        exact
          (reachFrame_initDerivedFields fields closed caps receiver hr fs).bind fun _ _ =>
            reachFrame_pure r R cells A receiver hr
      | derivedBody before superArgs body closed
        fs =>
        let captured := capturesDerivedReceiver before superArgs
        apply
          (enter (derivedScope before superArgs body captured) closed .undef args target caps
              (fun _ h => by cases h) safeArgs safeTarget).bind
        intro env he
        apply (stmts env before he).bind
        intro initialFlow _
        cases initialFlow <;> try exact reachFrame_unknown r R cells A _ _
        case normal =>
          apply active.bind
          intro original safeObj
          have argvFrame :
            ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
              (evalSuperArguments (evalArgs n env) env args superArgs : M W (List Val)) := by
            cases superArgs with
            | explicit es => exact evalArgsFrame env es he
            | conditional choice yes
              no =>
              apply (reachFrame_readVar away errors env choice he).bind
              intro branch safeBranch
              clear safeBranch
              cases branch <;> try exact reachFrame_unknown r R cells A _ _
              case bool chosen =>
                cases chosen
                · exact evalArgsFrame env no he
                · exact evalArgsFrame env yes he
            | forward =>
              unfold evalSuperArguments forwardFreshArguments
              apply (reachFrame_checkOwnDataMethod away iteratorRoot _ _ _).bind
              exact fun _ _ => reachFrame_pure r R cells A args safeArgs
          apply argvFrame.bind
          intro argv hargv
          apply active.bind
          intro current _
          split
          · exact reachFrame_unknown r R cells A _ _
          · apply (parentRun original safeObj argv hargv).bind
            intro receiver hr
            have initializeReceiver :
              ReachFrame G r R cells A (fun _ => True)
                (initCapturedReceiver env receiver captured : M W Unit) := by
              unfold initCapturedReceiver
              split
              · exact reachFrame_initVar away env derivedReceiverName receiver he hr
              · exact reachFrame_pure r R cells A () trivial
            apply initializeReceiver.bind
            intro _ _
            apply (reachFrame_initDerivedFields fields closed caps receiver hr fs).bind
            intro _ _
            apply (stmts { env with this := receiver } body.body (Env.Safe.setThis he hr)).bind
            intro flow hflow
            cases flow
            case ret v =>
              have hv := hflow v rfl
              cases v <;>
                first
                | exact reachFrame_pure r R cells A _ hv
                | exact reachFrame_pure r R cells A _ hr
                | exact reachFrame_typeError _
                | exact reachFrame_unknown r R cells A _ _
            all_goals
              first
              | exact reachFrame_pure r R cells A _ hr
              | exact reachFrame_unknown r R cells A _ _
      | «opaque» code part inner ctor =>
        cases ctor
        · exact reachFrame_typeError "not a constructor"
        · simp only []
          apply
            (reachFrame_getProp away (callFn n) getter root arrayRoot intrinsic target (.str "prototype")
                safeTarget).bind
          intro proto hp
          apply (reachFrame_constructorReceiver root allocate proto hp).bind
          intro receiver hra
          have hr := safeVal_obj.2 hra
          apply (reachFrame_toW r R cells A (.obj a) safeCallee).bind
          intro f _
          apply (reachFrame_toW r R cells A (.obj receiver) hr).bind
          intro this _
          apply (reachFrame_toWList args safeArgs).bind
          intro argv _
          have roots (b : Addr) (hb : some b ∈ inner) : A (.cell b) := opaque_cells_safe caps hb
          apply
            ((conversation code inner (.run code part f this argv true) roots).withCells roots).bind
          intro result hs
          exact reachFrame_baseConstructorResult receiver hr result hs
      | closure f closed fs =>
        simp only []
        split
        · exact reachFrame_typeError "not a constructor"
        · apply
            (reachFrame_getProp away (callFn n) getter root arrayRoot intrinsic target (.str "prototype")
                safeTarget).bind
          intro proto hp
          apply (reachFrame_constructorReceiver root allocate proto hp).bind
          intro receiver hra
          have hr := safeVal_obj.2 hra
          have fieldEnv := Env.Safe.setThis caps hr
          apply (fields { closed with this := .obj receiver } receiver fs fieldEnv hra).bind
          intro _ _
          have finish (result : Val) (hs : SafeVal A result) :
            ReachFrame G r R cells A (SafeVal A)
              (baseConstructorResult (.obj receiver) result : M W Val) :=
            reachFrame_baseConstructorResult receiver hr result hs
          cases h : f.opaqueBody with
          | none =>
            simp only []
            apply (enter f closed (.obj receiver) args target caps hr safeArgs safeTarget).bind
            intro env he
            apply (stmts env f.body he).bind
            intro flow hflow
            cases flow
            case ret v => exact finish v (hflow v rfl)
            all_goals exact finish Val.undef (fun _ hn => by cases hn)
          | some data =>
            rcases data with ⟨code, part, free, invocation⟩
            cases invocation with
            | refused reason => exact reachFrame_unknown r R cells A _ _
            | suspended => exact reachFrame_unknown r R cells A _ _
            | world =>
              simp only []
              apply (reachFrame_toW r R cells A (.obj a) safeCallee).bind
              intro f _
              apply (reachFrame_toW r R cells A (.obj receiver) hr).bind
              intro this _
              apply (reachFrame_toWList args safeArgs).bind
              intro argv _
              let inner := free.map (closed.vars.lookup ·)
              have roots (b : Addr) (hb : some b ∈ inner) : A (.cell b) := env_cells_safe caps hb
              exact
                ((conversation code inner (.run code part f this argv true) roots).withCells
                      roots).bind
                  finish
  all_goals exact reachFrame_typeError "not a constructor"

/- The fuel-indexed steps specialize the statement frames to the recursive evaluator. -/

theorem execStmts_reachFrame_step {r R cells A n}
    (step :
      ∀ env st,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A) (execStmt n env st : M W Flow))
    (tail :
      ∀ env ss,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A) (execStmts n env ss : M W Flow))
    (env : Env) (h : Env.Safe A env) (ss : List Stmt) :
    ReachFrame G r R cells A (FlowSafe A) (execStmts (n + 1) env ss : M W Flow) := by
  cases ss with
  | nil => exact reachFrame_pure r R cells A Flow.normal (FlowSafe.normal A)
  | cons head body =>
    simp only [execStmts]
    apply (step env head h).bind
    intro flow safe
    cases flow
    case normal => exact tail env body h
    all_goals exact reachFrame_pure r R cells A _ safe

private theorem reachFrame_truth {r R cells A} (v : Val) :
    ReachFrame G r R cells A (fun _ => True) (lift (toBoolean v W.hostObject) : M W Bool) :=
  reachFrame_lift (toBoolean v W.hostObject) (fun _ _ => trivial)

theorem loop_reachFrame_step {r R cells A n} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (eval :
      ∀ e env,
        Env.Safe A env →
          ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (step :
      ∀ env st,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A) (execStmt n env st : M W Flow))
    (tail :
      ∀ env fresh test update body postTest,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A)
            (loop n env fresh test update body postTest : M W Flow))
    (env : Env) (safe : Env.Safe A env) (fresh : List Name) (test update : Expr)
    (body : Stmt) (postTest : Bool) :
    ReachFrame G r R cells A (FlowSafe A)
      (loop (n + 1) env fresh test update body postTest : M W Flow) := by
  have condition (phase : Bool) :
    ReachFrame G r R cells A (fun _ => True)
      (loopCondition phase (evalExpr n env test) : M W Bool) := by
    cases phase
    · exact reachFrame_pure r R cells A true trivial
    · exact (eval test env safe).bind fun value _ => reachFrame_truth value
  simp only [loop]
  apply (condition (!postTest)).bind
  intro testVal _
  cases testVal
  · exact reachFrame_pure r R cells A Flow.normal (FlowSafe.normal A)
  · apply (step env body safe).bind
    intro flow hflow
    cases flow
    case brk => exact reachFrame_pure r R cells A Flow.normal (FlowSafe.normal A)
    case ret value => exact reachFrame_pure r R cells A (Flow.ret value) hflow
    case breakTo label => exact reachFrame_pure r R cells A (Flow.breakTo label) hflow
    case continueTo label => exact reachFrame_pure r R cells A (Flow.continueTo label) hflow
    all_goals
      apply (condition postTest).bind
      intro again _
      cases again
      · exact reachFrame_pure r R cells A Flow.normal (FlowSafe.normal A)
      · exact
          (reachFrame_copyBindings away outside env fresh safe).bind
            (fun next hn =>
              (eval update next hn).bind fun _ _ => tail next fresh test update body postTest hn)

theorem forOf_reachFrame_step {r R cells A n} (away : Away r R A)
    (framed : CallFramed G r R cells A (callFn n : Call W)) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (arrayIteratorRoot : A (.obj arrayIteratorProto))
    (eval :
      ∀ e env,
        Env.Safe A env →
          ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (binding :
      ∀ env kind p v,
        Env.Safe A env →
          SafeVal A v →
          ReachFrame G r R cells A (fun _ => True) (bindPattern n env kind p v : M W Unit))
    (step :
      ∀ env st,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A) (execStmt n env st : M W Flow))
    (enter :
      ∀ env ss,
        Env.Safe A env →
          ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
            (enterBlock env ss : M W Env))
    (env : Env) (safe : Env.Safe A env) (kind : DeclKind) (pattern : BindingPattern)
    (source : Expr) (body : Stmt) :
    ReachFrame G r R cells A (FlowSafe A)
      (execStmt (n + 1) env (.forOf kind pattern source body) : M W Flow) := by
  simp only [execStmt]
  let head := [Stmt.bind kind pattern .undef]
  refine (enter env head safe).bind fun sourceEnv hs => ?_
  refine (eval source sourceEnv hs).bind fun v hv => ?_
  refine
    (getIterator_reachFrame away (callFn n) framed objectRoot arrayRoot intrinsic arrayIteratorRoot v hv).bind
      fun cursor hc => ?_
  apply loopIterator_reachFrame away (callFn n) framed objectRoot arrayRoot intrinsic arrayIteratorRoot _ _ _ _ hc
  intro value hv
  exact
    (enter env head safe).bind fun next hn =>
      (binding next kind pattern value hn hv).bind fun _ _ => step next body hn

theorem bindPattern_reachFrame_step {r R cells A n} (away : Away r R A) (env : Env)
    (safe : Env.Safe A env)
    (eval : ∀ e, ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (get :
      ∀ base key,
        SafeVal A base → ReachFrame G r R cells A (SafeVal A) (getProp (callFn n) base key : M W Val))
    (step :
      ∀ kind p v,
        SafeVal A v →
          ReachFrame G r R cells A (fun _ => True) (bindPattern n env kind p v : M W Unit))
    (array :
      ∀ kind items rest v,
        SafeVal A v →
          ReachFrame G r R cells A (fun _ => True)
            (bindArrayPattern (callFn n) n (bindPattern n env kind) items rest v : M W Unit))
    (kind : DeclKind) (p : BindingPattern) (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (bindPattern (n + 1) env kind p v : M W Unit) := by
  cases p with
  | name x =>
    cases kind
    · exact reachFrame_writeVar away env x v safe hv
    all_goals exact reachFrame_initVar away env x v safe hv
  | defaultValue target fallback =>
    cases v <;> simp only [bindPattern]
    case undef => exact (eval fallback).bind fun value h => step kind target value h
    all_goals exact step kind target _ hv
  | array elements rest => exact array kind elements rest v hv
  | object
    props =>
    have fields :
      ∀ props : List (Expr × BindingPattern),
        ReachFrame G r R cells A (fun _ => True)
          (props.forM fun (key, target) => do
              let key ← evalExpr n env key
              let value ← getProp (callFn n) v key
              bindPattern n env kind target value :
            M W Unit) := by
      intro props
      induction props with
      | nil => exact reachFrame_pure r R cells A () trivial
      | cons item rest ih =>
        obtain ⟨key, target⟩ := item
        exact
          ((eval key).bind fun k _ =>
                (get v k hv).bind fun value h => step kind target value h).bind
            fun _ _ => ih
    simp only [bindPattern]
    split <;>
      first
      | exact fields props
      | exact reachFrame_errorValue (.error .type _) (by simp [SafeVal, Val.nodes])

theorem execStmt_reachFrame_step {r R cells A n} (away : Away r R A)
    (outside : ∀ a, Runs G r a.region → A (.cell a))
    (eval :
      ∀ e env,
        Env.Safe A env →
          ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val))
    (step :
      ∀ env st,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A) (execStmt n env st : M W Flow))
    (binding :
      ∀ env kind p v,
        Env.Safe A env →
          SafeVal A v →
          ReachFrame G r R cells A (fun _ => True) (bindPattern n env kind p v : M W Unit))
    (many :
      ∀ env ss,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A) (execStmts n env ss : M W Flow))
    (repeatLoop :
      ∀ env fresh test update body postTest,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A)
            (loop n env fresh test update body postTest : M W Flow))
    (enter :
      ∀ env ss,
        Env.Safe A env →
          ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
            (enterBlock env ss : M W Env))
    (forOfFrame :
      ∀ env kind pattern source body,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A)
            (execStmt (n + 1) env (.forOf kind pattern source body) : M W Flow))
    (opaqueFrame :
      ∀ env code decls funs free action,
        Env.Safe A env →
          ReachFrame G r R cells A (FlowSafe A)
            (execStmt (n + 1) env (.opaque code decls funs free action) : M W Flow))
    (env : Env) (h : Env.Safe A env) (st : Stmt) :
    ReachFrame G r R cells A (FlowSafe A) (execStmt (n + 1) env st : M W Flow) := by
  have normal : ReachFrame G r R cells A (FlowSafe A) (pure Flow.normal : M W Flow) :=
    reachFrame_pure r R cells A Flow.normal (FlowSafe.normal A)
  cases st with
  | «opaque» code decls funs free action => exact opaqueFrame env code decls funs free action h
  | expr e => exact (eval e env h).bind fun _ _ => normal
  | decl kind name initial =>
    simp only [execStmt]
    cases kind <;> apply (eval initial env h).bind <;> intro v hv
    · exact (reachFrame_writeVar away env name v h hv).bind fun _ _ => normal
    all_goals exact (reachFrame_initVar away env name v h hv).bind fun _ _ => normal
  | bind kind p initial =>
    exact (eval initial env h).bind fun v hv => (binding env kind p v h hv).bind fun _ _ => normal
  | varDecl _
  | funDecl _ => exact normal
  | ret e =>
    exact (eval e env h).bind fun v hv => reachFrame_pure r R cells A (Flow.ret v) (FlowSafe.ret hv)
  | ite c t f =>
    simp only [execStmt]
    apply (eval c env h).bind
    intro v _
    apply (reachFrame_truth v).bind
    intro test _
    cases test
    · exact step env f h
    · exact step env t h
  | block ss => exact (enter env ss h).bind fun next hn => many next ss hn
  | loop init test update body postTest =>
    simp only [execStmt]
    apply (enter env init h).bind
    intro next hn
    apply (many next init hn).bind
    intro _ _
    exact
      (reachFrame_copyBindings away outside next _ hn).bind fun iteration hi =>
        repeatLoop iteration _ test update body postTest hi
  | breakScope body =>
    simp only [execStmt]
    apply (step env body h).bind
    intro flow safe
    cases flow <;>
      exact
        reachFrame_pure r R cells A _
          (by
            first
            | exact safe
            | intro _ eq; cases eq)
  | forOf kind pattern source body => exact forOfFrame env kind pattern source body h
  | labelScope label body =>
    simp only [execStmt]
    apply (step env body h).bind
    intro flow safe
    cases flow <;> dsimp only
    case breakTo target =>
      split <;> exact reachFrame_pure r R cells A _ (fun _ eq => by cases eq)
    all_goals exact reachFrame_pure r R cells A _ safe
  | labelContinue label body =>
    simp only [execStmt]
    apply (step env body h).bind
    intro flow safe
    cases flow <;> dsimp only
    case continueTo target =>
      split <;> exact reachFrame_pure r R cells A _ (fun _ eq => by cases eq)
    all_goals exact reachFrame_pure r R cells A _ safe
  | brk
  | cont
  | breakTo _
  | continueTo _ => exact reachFrame_pure r R cells A _ (fun _ eq => by cases eq)
  | «throw» e => exact (eval e env h).bind fun v hv => reachFrame_errorValue v hv
  | tryCatch body param handler =>
    rw [execStmt_tryCatch]
    apply (step env body h).request
    intro result safe
    cases result with
    | ok flow => exact reachFrame_pure r R cells A flow safe
    | error v =>
      cases param with
      | none => exact step env handler h
      | some x =>
        have args :
          ∀ p ∈ [(x, { value := some v, mutable := true : Binding })],
            ∀ node ∈ p.2.nodes, A node := by
          intro p hp node hn
          rcases List.mem_singleton.mp hp with rfl
          exact safe node (by simpa [Binding.nodes] using hn)
        exact (reachFrame_declare away outside env _ h args).bind fun e he => step e handler he
  | tryFinally body finalizer =>
    rw [execStmt_tryFinally]
    apply (step env body h).request
    intro result safe
    simp only [finishFinally]
    apply (step env finalizer h).bind
    intro flow ended
    cases flow
    case normal =>
      cases result with
      | ok flow => exact reachFrame_pure r R cells A flow safe
      | error v => exact reachFrame_errorValue v safe
    all_goals exact reachFrame_pure r R cells A _ ended

theorem execOpaque_reachFrame_step {r R cells A n} (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a)) (objectRoot : A (.obj objectProto))
    (functionRoot : A (.obj functionProto))
    (conversation : ConversationFramed G r R A (converse (W := W) n))
    (env : Env) (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) (action : OpaqueRun) (safe : Env.Safe A env) :
    ReachFrame G r R cells A (FlowSafe A)
      (execStmt (n + 1) env (.opaque code decls funs free action) : M W Flow) := by
  have frame := opaque_reachFrame (cells := cells) away objects objectRoot functionRoot conversation
    env code decls funs free action safe (P := FlowSafe A) Flow.normal (FlowSafe.normal A)
  cases action <;> exact frame

structure EvaluatorFrames (W : World) (G : Nat → Prop) (n r : Nat) (R : Addr → Prop)
    (A : HeapNode → Prop) :
    Prop where
  expr :
    ∀ cells env e,
      Env.Safe A env →
        ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val)
  args :
    ∀ cells env es,
      Env.Safe A env →
        ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs n env es : M W _)
  target :
    ∀ cells env t,
      Env.Safe A env →
        ReachFrame G r R cells A (RefSafe A) (evalTarget n env t : M W Ref)
  props :
    ∀ cells env a ps,
      Env.Safe A env →
        A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalProps n env a ps : M W Unit)
  members :
    ∀ cells env p c ms,
      Env.Safe A env →
        A (.obj p) →
        A (.obj c) → ReachFrame G r R cells A (fun _ => True) (evalMembers n env p c ms : M W _)
  fields :
    ∀ cells env a fs,
      Env.Safe A env →
        A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit)
  call : ∀ cells, CallFramed G r R cells A (callFn n : Call W)
  construct :
    ∀ cells t f args,
      SafeVal A t →
        SafeVal A f →
        (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (constructTarget n t f args : M W Val)
  binding :
    ∀ cells env kind p v,
      Env.Safe A env →
        SafeVal A v → ReachFrame G r R cells A (fun _ => True) (bindPattern n env kind p v : M W Unit)
  stmt :
    ∀ cells env st,
      Env.Safe A env →
        ReachFrame G r R cells A (FlowSafe A) (execStmt n env st : M W Flow)
  stmts :
    ∀ cells env ss,
      Env.Safe A env →
        ReachFrame G r R cells A (FlowSafe A) (execStmts n env ss : M W Flow)
  loop :
    ∀ cells env fresh test update body postTest,
      Env.Safe A env →
        ReachFrame G r R cells A (FlowSafe A) (loop n env fresh test update body postTest : M W Flow)
  converse :
    ∀ code cells told, ReachFrame G r R cells A (SafeVal A) (converse n code cells told : M W Val)

/-- The frame for any envelope that excludes the protected region and read
bindings, admits the fresh records of every region `G` lets a unit run in, and
contains the intrinsic objects. Smaller envelopes leave out unreachable rows. -/
theorem evaluatorFramesIn (W : World) {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
    {A : HeapNode → Prop} (away : Away r R A)
    (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (n : Nat) : EvaluatorFrames W G n r R A := by
  have cell (a : Addr) (h : Runs G r a.region) : A (.cell a) := (fresh a h).2
  have object (a : Addr) (h : Runs G r a.region) : A (.obj a) := (fresh a h).1
  have objectRoot : A (.obj objectProto) := intrinsic _
  have functionRoot : A (.obj functionProto) := intrinsic _
  have prototypeRoot (kind : FuncKind) : A (.obj kind.instanceProto) := by
    cases kind <;> exact intrinsic _
  have intrinsicRoot (f : Func) : A (.obj f.intrinsicProto) := by
    unfold Func.intrinsicProto
    cases f.kind <;> exact intrinsic _
  have arrayRoot : A (.obj arrayProto) := intrinsic _
  have arrayIteratorRoot : A (.obj arrayIteratorProto) := intrinsic _
  have regexpRoot : A (.obj regexpProto) := intrinsic _
  have allocate (cells : List (Option Addr)) (o : Obj) (ho : ∀ node ∈ o.nodes, A node) :
    ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr) :=
    reachFrame_alloc o ho object
  have make (cells : List (Option Addr)) (env : Env) (safe : Env.Safe A env) (f : Func)
    (displayName : DisplayName := f.display) :
    ReachFrame G r R cells A (SafeVal A) (makeFunc env f displayName : M W Val) :=
    reachFrame_makeFunc away cell prototypeRoot intrinsicRoot (allocate cells) env safe f
      displayName
  have enter (cells : List (Option Addr)) (env : Env) (ss : List Stmt)
    (safe : Env.Safe A env) :
    ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
      (enterBlock env ss : M W Env) :=
    reachFrame_enterBlock away cell prototypeRoot intrinsicRoot (allocate cells) env safe ss
  have enterCall (cells : List (Option Addr)) (f : Func) (env : Env) (this : Val) (args : List Val)
    (target : Val) (safe : Env.Safe A env) (ht : SafeVal A this)
    (ha : ∀ arg ∈ args, SafeVal A arg) (hn : SafeVal A target) :
    ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
      (enterFunction f env this args target : M W Env) :=
    reachFrame_enterFunction away cell prototypeRoot intrinsicRoot arrayRoot (allocate cells) f env
      safe this ht args ha target hn
  induction n using Nat.strongRecOn with
  | ind n ih =>
    cases n with
    | zero =>
      constructor
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intro cells f this args hf ht ha; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
    | succ n =>
      have prev := ih n (Nat.lt_succ_self _)
      have convo code cells told (_ : ∀ a, some a ∈ cells → A (.cell a)) :=
        prev.converse code cells told
      have createObject (cells : List (Option Addr)) (env : Env) (safe : Env.Safe A env)
        (ps : List PropDef) :
        ReachFrame G r R cells A (SafeVal A) (evalExpr (n + 1) env (.obj ps) : M W Val) := by
        simp only [evalExpr]
        apply
          (allocate cells { proto := some objectProto, props := [] }
              (by simpa [Obj.nodes] using objectRoot)).bind
        intro addr ha
        exact
          (prev.props cells env addr ps safe ha).bind fun _ _ =>
            reachFrame_pure r R cells A (Val.obj addr) (safeVal_obj.2 ha)
      have runBody (cells : List (Option Addr)) (f : Func) (closed : Env) (this : Val)
        (args : List Val) (safe : Env.Safe A closed) (ht : SafeVal A this)
        (ha : ∀ a ∈ args, SafeVal A a) :
        ReachFrame G r R cells A (SafeVal A)
          (do
            let env ← enterFunction f closed this args
            Flow.functionResult (← execStmts n env f.body) : M W Val) := by
        apply (enterCall cells f closed this args .undef safe ht ha (fun _ h => by cases h)).bind
        intro env henv
        apply (prev.stmts cells env f.body henv).bind
        intro flow safe
        cases flow
        case ret v => exact reachFrame_pure r R cells A v (safe v rfl)
        all_goals exact reachFrame_pure r R cells A Val.undef (fun _ h => by cases h)
      constructor
      · intro cells env e safe
        apply
          evalExpr_reachFrame_step away (nativeErrorsFramed object intrinsic) env safe objectRoot arrayRoot intrinsic
            (reachFrame_prim away (callFn n) (prev.call cells) object objectRoot arrayRoot
              (intrinsic _) intrinsic)
            (fun e => prev.expr cells env e safe) (fun es => prev.args cells env es safe)
            (fun t => prev.target cells env t safe) (prev.call cells)
            (fun f es sf sa => prev.construct cells f f es sf sf sa)
            (fun f => make cells env safe f) regexpRoot (allocate cells)
            (createObject cells env safe)
        · exact
            evalArray_reachFrame_step env arrayRoot (fun es => prev.args cells env es safe)
              (allocate cells)
        · exact
            evalClass_reachFrame_step away object cell objectRoot functionRoot env safe
              (prev.members cells) (prev.expr cells)
        · exact
            evalDerived_reachFrame_step away object cell objectRoot arrayRoot intrinsic functionRoot env safe
              (prev.call cells) (prev.expr cells) (prev.members cells)
      · intro cells env es safe
        exact
          evalArgs_reachFrame_step (fun e => prev.expr cells env e safe)
            (fun es => prev.args cells env es safe)
            (iteratorValues_reachFrame away (callFn n) (prev.call cells) objectRoot arrayRoot intrinsic arrayIteratorRoot n)
            es
      · intro cells env t safe
        exact evalTarget_reachFrame_step away safe (fun e => prev.expr cells env e safe) t
      · intro cells env a ps safe ha
        have makeMethod (home : Addr) (h : A (.obj home)) (key : PropertyKey) (affix : String)
          (f : Func) :
          ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val) := by
          have available := safe.setHome (some home) (by simpa using h)
          cases key with
          | str name => exact make cells _ available f (.fixed (affix ++ name))
          | symbol id =>
            cases id with
            | wellKnown sym => exact make cells _ available f (.fixed (affix ++ s!"[{sym.description}]"))
            | registered | fresh => exact reachFrame_unknown r R cells A _ _
        exact
          evalProps_reachFrame_step away env ha (prev.call cells)
            (fun e => prev.expr cells env e safe) makeMethod
            (fun ps => prev.props cells env a ps safe ha) ps
      · intro cells env p c ms safe hp hc
        have makeMethod (home : Addr) (h : A (.obj home)) (key : PropertyKey) (affix : String)
          (f : Func) :
          ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val) := by
          have available := safe.setHome (some home) (by simpa using h)
          cases key with
          | str name => exact make cells _ available f (.fixed (affix ++ name))
          | symbol id =>
            cases id with
            | wellKnown sym => exact make cells _ available f (.fixed (affix ++ s!"[{sym.description}]"))
            | registered | fresh => exact reachFrame_unknown r R cells A _ _
        exact
          evalMembers_reachFrame_step away env hp hc (fun e => prev.expr cells env e safe)
            makeMethod (fun ms => prev.members cells env p c ms safe hp hc) ms
      · intro cells env a fs safe ha
        exact
          evalFields_reachFrame_step away env ha (fun e => prev.expr cells env e safe)
            (fun fs => prev.fields cells env a fs safe ha) fs
      · intro cells
        exact callFn_reachFrame_of_steps away (nativeErrorsFramed object intrinsic)
          (prev.call cells) (intrinsic _) objectRoot (intrinsic _)
          regexpRoot object convo
          (fun args safe => reachFrame_reflectedGetWith away (callFn n) (nativeErrorsFramed object intrinsic) (prev.call cells) args safe)
          (fun args safe =>
            reachFrame_reflectedSetWith away (callFn n) (nativeErrorsFramed object intrinsic) (prev.call cells) args safe)
          (fun op args safe =>
            reachFrame_prim away (callFn n) (prev.call cells) object objectRoot arrayRoot
              (intrinsic _) intrinsic op args safe)
          (runBody cells)
          (fun framed f closed this args promise safe ht ha hp =>
            (enterCall cells f closed this args .undef safe ht ha (fun _ h => by cases h)).bind fun env henv =>
              runAsyncBody_reachFrame away (nativeErrorsFramed object intrinsic) object (intrinsic _) (intrinsic _)
                (prev.call cells) framed (prev.stmts cells) hp henv f.body)
      · intro cells
        exact
          constructTarget_reachFrame_of_steps away (nativeErrorsFramed object intrinsic) (intrinsic _) objectRoot (fun _ => intrinsic _)
            (intrinsic _) intrinsic regexpRoot
            (allocate cells)
            (prev.call cells) convo (prev.fields cells) (enterCall cells) (prev.stmts cells)
            (prev.args cells) (prev.construct cells)
      · intro cells env kind p v safe hv
        exact
          bindPattern_reachFrame_step away env safe (fun e => prev.expr cells env e safe)
            (reachFrame_getProp away (callFn n) (prev.call cells) objectRoot arrayRoot intrinsic)
            (fun kind p v hv => prev.binding cells env kind p v safe hv)
            (fun kind items rest value hv =>
              bindArrayPattern_reachFrame away (callFn n) (prev.call cells) objectRoot
                arrayIteratorRoot arrayRoot intrinsic (allocate cells) n (bindPattern n env kind)
                (fun p v hv => prev.binding cells env kind p v safe hv) items rest value hv)
            kind p v hv
      · intro cells env st safe
        exact
          execStmt_reachFrame_step away cell (fun e env h => prev.expr cells env e h)
            (prev.stmt cells) (prev.binding cells) (prev.stmts cells) (prev.loop cells)
            (enter cells)
            (fun e kind pattern source body he =>
              forOf_reachFrame_step away (prev.call cells) objectRoot arrayRoot intrinsic arrayIteratorRoot
                (fun exp env h => prev.expr cells env exp h) (prev.binding cells) (prev.stmt cells)
                (enter cells) e he kind pattern source body)
            (execOpaque_reachFrame_step away object objectRoot functionRoot convo) env safe st
      · intro cells env ss safe
        exact execStmts_reachFrame_step (prev.stmt cells) (prev.stmts cells) env safe ss
      · intro cells env fresh test update body postTest safe
        exact
          loop_reachFrame_step away cell (fun e env h => prev.expr cells env e h) (prev.stmt cells)
            (prev.loop cells) env safe fresh test update body postTest
      · intro code cells told
        apply converse_reachFrame r R cells A code (n + 1) _ told
        intro k hk req _
        have lower := ih k hk
        exact
          perform_reachFrame away object intrinsic (callFn k) (construct k) code (lower.call cells)
            (fun f vs hf ha => lower.construct cells f f vs hf hf ha) req

/-- The maximal envelope: everything outside the protected region and the read bindings. -/
theorem evaluatorFrames (W : World) {r : Nat} (hr : r ≠ 0) {R : Addr → Prop}
    (notRead : ∀ a, a.region ≠ r → ¬R a) (n : Nat) :
    EvaluatorFrames W (fun _ => True) n r R (Unprotected r R) :=
  evaluatorFramesIn W (unprotected_away r R) (fun a h => ⟨h.1, h.1, notRead a h.1⟩)
    (fun _ => Ne.symm hr) n

private def rowNodes (rows : Array (Array α)) (nodes : α → List HeapNode) : List HeapNode :=
  rows.toList.flatMap fun row => row.toList.flatMap nodes

private theorem mem_rowNodes {rows : Array (Array α)} {nodes : α → List HeapNode} {a : Addr}
    (found : (rows[a.region]?).bind (·[a.index]?) = some x) (mem : node ∈ nodes x) :
    node ∈ rowNodes rows nodes := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  exact List.mem_flatMap.mpr ⟨row, Array.mem_toList_iff.mpr (Array.mem_of_getElem? hr),
    List.mem_flatMap.mpr ⟨x, Array.mem_toList_iff.mpr (Array.mem_of_getElem? hi), mem⟩⟩

/-- Even a malformed input contains only finitely many region references. Protecting a region
outside them all discharges the frame premises without requiring any inaccessible input cell. -/
private theorem existsUnusedRegion (s : State W) (env : Env) :
    ∃ r, r ≠ 0 ∧ s.region ≠ r ∧
      (∀ n ∈ env.nodes, n.addr.region ≠ r) ∧ Access [] (fun n => n.addr.region ≠ r) s := by
  let refs := env.nodes ++ s.world.handed.toList.map HeapNode.obj ++
    rowNodes s.heap Obj.nodes ++ rowNodes s.cells Binding.nodes
  let regions := s.region :: refs.map (fun n => n.addr.region)
  let r := regions.max?.getD 0 + 1
  have outside (i : Nat) (hi : i ∈ regions) : i ≠ r :=
    Nat.ne_of_lt (Nat.lt_succ_of_le (List.le_max?_getD_of_mem hi))
  have safe (n : HeapNode) (h : n ∈ refs) : n.addr.region ≠ r :=
    outside _ (List.mem_cons_of_mem _ (List.mem_map.mpr ⟨n, h, rfl⟩))
  refine ⟨r, Nat.succ_ne_zero _, outside _ List.mem_cons_self, ?_, ?_⟩
  · intro n hn; exact safe n (by simp [refs, hn])
  · refine ⟨?_, by simp, ?_⟩
    · intro a ha; exact safe (.obj a) (by simp [refs, ha])
    · intro _ dst _ edge
      cases edge with
      | obj found mem => exact safe dst (by simp [refs, mem_rowNodes found mem])
      | cell found mem => exact safe dst (by simp [refs, mem_rowNodes found mem])

private theorem execStmt_preservesOutside (n : Nat) (env : Env) (st : Stmt) (s : State W) :
    ∃ r, (execStmt n env st s).Preserves r (fun _ => False) s := by
  obtain ⟨r, nonzero, outside, safe, access⟩ := existsUnusedRegion s env
  let A := fun (node : HeapNode) => node.addr.region ≠ r
  have away : Away r (fun _ => False) A := ⟨fun _ h => h, fun _ _ h => h⟩
  have frame := evaluatorFramesIn W (G := fun _ => True) away (fun _ h => ⟨h.1, h.1⟩)
    (fun _ => Ne.symm nonzero) n
  exact ⟨r, (frame.stmt [] env st safe).preserves s access ⟨outside, trivial⟩⟩

/-- A bounded statement retains all allocated binding addresses and own
properties of sealed objects outside its allocation region. Throws retain
both facts when an opaque request or catch handler resumes evaluation. -/
theorem execStmt_preservesLiveAndSealed (n : Nat) (env : Env) (st : Stmt) (s : State W) :
    Res.StateOutcome
      (fun t =>
      (∀ a, (s.cellAt a).isSome → (t.cellAt a).isSome) ∧
        ∀ a, a.region ≠ s.region → W.sealedBy a ≠ none →
          (t.objAt a).map Obj.propertySnapshot = (s.objAt a).map Obj.propertySnapshot
      ) (execStmt n env st s) := by
  obtain ⟨_, post⟩ := execStmt_preservesOutside n env st s
  exact post.mapState fun _ framed => ⟨framed.live, framed.sealedProps⟩

private theorem runUnits_preservesStores {n : Nat} {s t : State W} {units : List LinkedUnit}
    (run : runUnits n units s = .ok () t) :
    (∀ a, Writable s a → Writable t a) ∧
      t.heap.size = s.heap.size ∧ t.cells.size = s.cells.size := by
  induction units generalizing s with
  | nil =>
    cases run
    exact ⟨fun _ h => h, rfl, rfl⟩
  | cons unit units ih =>
    obtain ⟨id, stmt, env⟩ := unit
    obtain ⟨_, next, step, rest⟩ := bind_ok run
    obtain ⟨middle, ran, rfl⟩ := runUnit_ok step
    obtain ⟨_, frame⟩ := execStmt_preservesOutside n env stmt { s with region := id + 1 }
    rw [ran] at frame
    obtain ⟨writable, heap, cells⟩ := ih rest
    exact ⟨fun a ha => writable a (frame.writable a ha),
      heap.trans frame.regions.1, cells.trans frame.regions.2⟩

/-- Completing any linked prefix keeps each already writable binding writable. -/
theorem runUnits_preservesWritable {n : Nat} {s t : State W} {units : List LinkedUnit} {a : Addr}
    (run : runUnits n units s = .ok () t) (writable : Writable s a) : Writable t a :=
  (runUnits_preservesStores run).1 a writable

/-- A linked prefix can allocate inside existing rows. The region counts come from linking. -/
theorem runUnits_preservesRegionCounts {n : Nat} {s t : State W} {units : List LinkedUnit}
    (run : runUnits n units s = .ok () t) : t.heap.size = s.heap.size ∧ t.cells.size = s.cells.size :=
  (runUnits_preservesStores run).2

/-- Once checked at the linked state, a promised root key stays absent in
every stateful statement outcome, including across opaque callback requests. -/
theorem execStmt_preservesRootOwnAbsent (n : Nat) (env : Env) (st : Stmt) (s : State W)
    {key : PropertyKey} {promise : String} (active : s.region ≠ 0)
    (offered : (key, promise) ∈ W.absentRootKeys) (absent : s.RootOwnAbsent key) :
    Res.StateOutcome (fun t => t.RootOwnAbsent key) (execStmt n env st s) := by
  obtain ⟨_, post⟩ := execStmt_preservesOutside n env st s
  exact post.mapState fun t framed => framed.rootOwnAbsent active key promise offered absent

end CoreJS

end

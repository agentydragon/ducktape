module

public import EsmSplit.CoreJS.ConstructDispatch
public import EsmSplit.CoreJS.InvocationFrame
import EsmSplit.CoreJS.Request.Property

@[expose] public section

namespace CoreJS

variable {W : World}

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

private theorem reachFrame_initDerivedFields {r R cells A}
    {runFields : Env → Addr → List (PropertyKey × Expr) → M W Unit}
    (run :
      ∀ env a fs,
        Env.Safe A env →
          A (.obj a) → ReachFrame G r R cells A (fun _ => True) (runFields env a fs : M W Unit))
    (closed : Env) (safe : Env.Safe A closed) (receiver : Val) (hr : SafeVal A receiver)
    (fields : List (PropertyKey × Expr)) :
    ReachFrame G r R cells A (fun _ => True)
      (initDerivedFields runFields closed receiver fields : M W Unit) := by
  unfold initDerivedFields
  split
  · exact reachFrame_pure r R cells A () trivial
  · cases receiver <;> try exact reachFrame_unknown r R cells A _ _
    exact run _ _ _ (safe.setThis hr) (safeVal_obj.1 hr)

/-- Constructor dispatch preserves reachability through allocation, argument evaluation and smaller calls. -/
theorem dispatchConstruct_reachFrame {r R cells A}
    (invoke : Call W) (construct : Val → Val → List Val → M W Val)
    (respond : Nat → List (Option Addr) → Told → M W Val)
    (statements : Env → List Stmt → M W Flow) (arguments : Env → List Expr → M W (List Val))
    (runFields : Env → Addr → List (PropertyKey × Expr) → M W Unit)
    (away : Away r R A)
    (errors : NativeErrorsFramed W G r R cells A)
    (iteratorRoot : A (.obj arrayIteratorProto)) (root : A (.obj objectProto))
    (collectionRoot : ∀ k, A (.obj (collectionProto k)))
    (arrayRoot : A (.obj arrayProto)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (regexpRoot : A (.obj regexpProto))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (getter :
      CallFramed G r R cells A (invoke : Call W))
    (conversation : ConversationFramed G r R A respond)
    (fields :
      ∀ env a fs,
        Env.Safe A env →
          A (.obj a) → ReachFrame G r R cells A (fun _ => True) (runFields env a fs : M W Unit))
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
            (statements env ss : M W Flow))
    (evalArgsFrame :
      ∀ env es,
        Env.Safe A env →
          ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
            (arguments env es : M W (List Val)))
    (smaller :
      ∀ target callee args,
        SafeVal A target →
          SafeVal A callee →
          (∀ a ∈ args, SafeVal A a) →
          ReachFrame G r R cells A (SafeVal A) (construct target callee args : M W Val))
    (target callee : Val) (args : List Val) (safeTarget : SafeVal A target)
    (safeCallee : SafeVal A callee) (safeArgs : ∀ a ∈ args, SafeVal A a) :
    ReachFrame G r R cells A (SafeVal A) (dispatchConstruct invoke construct respond statements arguments runFields target callee args) := by
  cases callee
  case host name =>
    exact
      reachFrame_constructHost away intrinsic errors collectionRoot iteratorRoot arrayRoot regexpRoot allocate
        (reachFrame_hostNew conversation name target args safeTarget safeArgs) name target args
        safeArgs
  case obj a =>
    simp only [dispatchConstruct]
    apply (reachFrame_getNonProxyObj away (safeVal_obj.1 safeCallee)).bind
    intro o safe
    cases hc : o.code with
    | none => exact reachFrame_typeError "not a constructor"
    | some code =>
      have caps := objectCode_safe safe hc
      have parentRun (original : Obj) (safeObj : ∀ node ∈ original.nodes, A node) (vs : List Val)
        (hvs : ∀ v ∈ vs, SafeVal A v) :
        ReachFrame G r R cells A (SafeVal A)
          (constructParent (construct target) original.proto vs : M W Val) := by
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
          · apply (reachFrame_getProp away invoke getter root arrayRoot intrinsic target (.str "prototype")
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
          have argvFrame (selected : SuperCall) :
            ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
              (evalSuperArguments (arguments env) env args selected : M W (List Val)) := by
            induction selected using SuperCall.branchInduction with
            | explicit es => simpa only [evalSuperArguments] using evalArgsFrame env es he
            | conditional choice yes no yesFrame noFrame =>
              simp only [evalSuperArguments]
              apply (reachFrame_readVar away errors env choice he).bind
              intro branch safeBranch
              clear safeBranch
              cases branch <;> try exact reachFrame_unknown r R cells A _ _
              case bool chosen =>
                cases chosen
                · exact noFrame
                · exact yesFrame
            | forward =>
              simp only [evalSuperArguments]
              unfold forwardFreshArguments
              apply (reachFrame_checkOwnDataMethod away iteratorRoot _ _ _).bind
              exact fun _ _ => reachFrame_pure r R cells A args safeArgs
          apply (argvFrame superArgs).bind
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
            (reachFrame_getProp away invoke getter root arrayRoot intrinsic target (.str "prototype")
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
            (reachFrame_getProp away invoke getter root arrayRoot intrinsic target (.str "prototype")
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

end CoreJS

end

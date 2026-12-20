module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Request.Dispatch
public import EsmSplit.CoreJS.StatementFrame

public section

namespace CoreJS.Machine

variable {W : World}

/-- A suspended activation retains the awaited value and the local roots in
the saved control stack. Only a flow or a pause can complete an async run. -/
def ActivationSafe (A : HeapNode → Prop) : Ret → Prop
  | .flow f => FlowSafe A f
  | .paused v stack => SafeVal A v ∧ ∀ node ∈ stack.flatMap CoreJS.Frame.nodes, A node
  | _ => False

/-- Both handlers keep the same promise and stack. The rejection bit only
changes the control used when the activation is resumed. -/
theorem awaitContinuation_nodes {A : HeapNode → Prop} (functionRoot : A (.obj functionProto))
    (promise : Addr) (hp : A (.obj promise)) (stack : List Frame)
    (roots : ∀ node ∈ stack.flatMap CoreJS.Frame.nodes, A node) (rejected : Bool) :
    ∀ node ∈
      ({ proto := some functionProto, props := [], code := some (.awaitContinuation stack promise rejected) } : Obj).nodes, A node := by
  intro node member
  simp only [Obj.nodes, Obj.internalNodes, Obj.setData, Obj.mapData, Obj.mapValueCursor, Obj.proxy,
    Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.mapValueCursor?, ObjKind.proxy?,
    ObjKind.generator?, ObjKind.promise?, Code.nodes, Option.toList_some, Option.toList_none,
    List.map_cons, List.map_nil, List.flatMap_cons, List.flatMap_nil, List.append_nil,
    List.mem_append, List.mem_cons, List.not_mem_nil, or_false] at member
  rcases member with protoNode | saved | promiseNode
  · subst protoNode; exact functionRoot
  · exact roots _ saved
  · subst promiseNode; exact hp

/-- Raw execution can also return a result of the wrong kind, e.g. a
value on an empty saved stack. The activation rejects it via mismatch. -/
@[expose] def ActivationInputSafe (A : HeapNode → Prop) : Ret → Prop
  | .flow f => FlowSafe A f
  | .paused v stack => SafeVal A v ∧ ∀ node ∈ stack.flatMap CoreJS.Frame.nodes, A node
  | _ => True

/-- A throwing async body can already have queued work. Admit those additions
at the reached state; rejection then gets its reaction payloads from the promise slot. -/
def checkRejectedActivation (allow : HeapNode → Bool) {G r R cells P} {s t : State W}
    {promise reason} (call : Call W) (execute : Config → M W Ret) (c : Config)
    (frame : ReachFrame G r R cells (fun n => allow n) P (execute c))
    (access : Access cells (fun n => allow n) s) (active : Runs G r s.region)
    (roots : CheckpointRoots (fun n => allow n) s) (hp : allow (.obj promise))
    (ran : execute c s = .throw reason t) :
    Except String (PLift ((asyncActivation call execute promise c s).StateOutcome
      (CheckpointRoots (fun n => allow n)))) := do
  have kept : Preserves r R s t := by simpa only [ran, Res.Preserves] using frame.preserves s access active
  have reached : SafeVal (fun n => allow n) reason ∧ Access cells (fun n => allow n) t := by
    simpa only [ran, Res.Accessible] using frame.accessible s access active
  let ⟨pending⟩ ← roots.checkExtension allow kept.jobs kept.errors
  return ⟨by
    simpa only [asyncActivation, attempt, M.bind_apply, ran, AsyncPrefix.complete] using
      AsyncPrefix.settle_roots pending reached.2 hp reached.1 true⟩

/-- Transfer an activation frame through settlement, suspension, or an
immediate rejection when resolving the awaited value throws. -/
theorem asyncActivationInput_frame {G r R cells A} (away : Away r R A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (functionRoot : A (.obj functionProto)) (promiseRoot : A (.obj promiseProto))
    {call : Call W} (calls : CallFramed G r R cells A call)
    (objects : AsyncPrefix.ObjectFramed G r R cells A call)
    (execute : Config → M W Ret) (promise : Addr) (hp : A (.obj promise)) (c : Config)
    (frame : ReachFrame G r R cells A (ActivationInputSafe A) (execute c)) :
    ReachFrame G r R cells A (SafeVal A) (asyncActivation call execute promise c) := by
  unfold asyncActivation
  apply frame.request
  intro result ok
  cases result with
  | error e => exact AsyncPrefix.complete_reachFrame away objects promise hp (.error e) ok
  | ok out =>
    cases out
    case flow f =>
      cases f
      case ret v =>
        exact AsyncPrefix.complete_reachFrame away objects promise hp (.ok v) (ok v rfl)
      all_goals
        exact AsyncPrefix.complete_reachFrame away objects promise hp (.ok .undef) (by simp [SafeVal, Val.nodes])
    case paused v stack =>
      have handler := awaitContinuation_nodes functionRoot promise hp stack ok.2
      apply (reachFrame_awaitedPromise away outside promiseRoot calls objects v ok.1).request
      intro resolved safe
      cases resolved with
      | error reason =>
        apply (reachFrame_alloc _ (handler true) outside).bind
        intro reject hr
        exact calls _ _ _ (safeVal_obj.2 hr) (by simp [SafeVal, Val.nodes])
          (by simpa using safe)
      | ok awaited =>
        apply (reachFrame_alloc _ (handler false) outside).bind
        intro fulfilled hf
        apply (reachFrame_alloc _ (handler true) outside).bind
        intro rejected hr
        refine (reachFrame_performPromiseThen away safe _ ?_).bind fun _ _ =>
          reachFrame_pure r R cells A _ (safeVal_obj.2 hp)
        intro node member
        simp only [PromiseReaction.nodes, Option.toList_some, Option.toList_none, List.flatMap_cons,
          List.flatMap_nil, List.append_nil, List.nil_append, List.mem_append, Val.nodes,
          List.mem_cons, List.not_mem_nil, or_false] at member
        rcases member with hit | hit
        · subst hit; exact hf
        · subst hit; exact hr
    all_goals exact reachFrame_unknown r R cells A _ _

/-- Transfer an activation frame through settlement, suspension, or an
immediate rejection when resolving the awaited value throws. -/
theorem asyncActivation_frame {G r R cells A} (away : Away r R A)
    (outside : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (functionRoot : A (.obj functionProto)) (promiseRoot : A (.obj promiseProto))
    {call : Call W} (calls : CallFramed G r R cells A call)
    (objects : AsyncPrefix.ObjectFramed G r R cells A call)
    (execute : Config → M W Ret) (promise : Addr) (hp : A (.obj promise)) (c : Config)
    (frame : ReachFrame G r R cells A (ActivationSafe A) (execute c)) :
    ReachFrame G r R cells A (SafeVal A) (asyncActivation call execute promise c) := by
  apply asyncActivationInput_frame away outside functionRoot promiseRoot calls objects execute promise hp c
  refine ⟨frame.replace, frame.preserves, ?_, frame.checkpoint⟩
  intro s access runs
  have result := frame.accessible s access runs
  cases eq : execute c s <;> rw [eq] at result <;> simp only [Res.Accessible] at result ⊢
  case ok out _ =>
    refine ⟨?_, result.2⟩
    cases out <;> first | exact result.1 | trivial
  all_goals exact result

end CoreJS.Machine

end

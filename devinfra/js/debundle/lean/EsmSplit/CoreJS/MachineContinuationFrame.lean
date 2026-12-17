module

public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.MachineActivationFrame
public import EsmSplit.CoreJS.MachineStopFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

def ContinuationSafe (A : HeapNode → Prop) : Option (List Frame × Addr × Bool) → Prop
  | none => True
  | some (stack, promise, _) => SavedRoots A stack ∧ A (.obj promise)

/-- Dispatch reads the raw code slot before proxy handling. Missing objects
and non-handler slots select ordinary dispatch without exposing any roots. -/
theorem continuation_frame (away : Away r R A) (callee : Val) (hc : SafeVal A callee) :
    ReachFrame G r R cells A (ContinuationSafe A) (continuation? callee : M W _) := by
  cases callee
  case obj a =>
    have ha := safeVal_obj.1 hc
    constructor
    · intro s H C _ _
      have outside : a.region ≠ r := away.region _ ha
      have same : (s.put r H C).objAt a = s.objAt a := by
        rw [State.objAt_put, ite_eq_right outside]
      simp only [continuation?, M.bind_apply, getState, same]
      cases (s.objAt a).bind (·.code) with
      | none => rfl
      | some code => cases code <;> rfl
    · intro s _ _
      simp only [continuation?, M.bind_apply, getState]
      cases (s.objAt a).bind (·.code) with
      | none => exact Preserves.refl r R s
      | some code => cases code <;> exact Preserves.refl r R s
    · intro s access _
      simp only [continuation?, M.bind_apply, getState]
      cases found : s.objAt a with
      | none => exact ⟨trivial, access⟩
      | some obj =>
        have nodes : ∀ node ∈ obj.nodes, A node :=
          fun node hn => access.closed _ _ ha (.obj found hn)
        simp only [Option.bind_some]
        cases slot : obj.code with
        | none => exact ⟨trivial, access⟩
        | some code =>
          have safe := objectCode_safe nodes slot
          cases code
          case awaitContinuation stack promise rejected =>
            exact ⟨⟨fun node hn => safe node (List.mem_append_left _ hn),
              safe _ (List.mem_append_right _ List.mem_cons_self)⟩, access⟩
          all_goals exact ⟨trivial, access⟩
  all_goals exact reachFrame_pure r R cells A none trivial

/-- Inputs at the smaller fuel bound. A fresh body starts with no frames;
a resumed body starts with the exact stack recovered from the handler. -/
structure DispatchInputs (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (cells : List (Option Addr))
    (A : HeapNode → Prop) (invoke : Call W) (execute : Config → M W Ret) : Prop where
  away : Away r R A
  outside : ∀ a : Addr, Runs G r a.region → A (.obj a)
  cell : ∀ a : Addr, Runs G r a.region → A (.cell a)
  instanceRoot : ∀ k : FuncKind, A (.obj k.instanceProto)
  intrinsicRoot : ∀ f : Func, A (.obj f.intrinsicProto)
  arrayRoot : A (.obj arrayProto)
  functionRoot : A (.obj functionProto)
  promiseRoot : A (.obj promiseProto)
  calls : CallFramed G r R cells A invoke
  objects : AsyncPrefix.ObjectFramed G r R cells A invoke
  body : ∀ env ss, Env.Safe A env →
    ReachFrame G r R cells A (ActivationInputSafe A) (execute (.stmts env ss, []))
  fulfill : ∀ stack v, SavedRoots A stack → SafeVal A v →
    ReachFrame G r R cells A (ActivationInputSafe A) (execute (.ret (.val v), stack))
  reject : ∀ stack v, SavedRoots A stack → SafeVal A v →
    ReachFrame G r R cells A (ActivationInputSafe A) (execute (.raise v, stack))

variable {invoke : Call W} {execute : Config → M W Ret}

/-- Ordinary calls project only flow results. An async entry throw instead
settles the fresh promise; a successful entry can pause with local roots. -/
theorem suspendingLocalCall_frame (h : DispatchInputs G r R cells A invoke execute)
    (f : Func) (closed : Env) (this : Val) (args : List Val)
    (hc : Env.Safe A closed) (ht : SafeVal A this) (ha : ∀ arg ∈ args, SafeVal A arg) :
    ReachFrame G r R cells A (SafeVal A) (suspendingLocalCall invoke execute f closed this args) := by
  have entry := reachFrame_enterFunction (W := W) (R := R) (cells := cells) h.away h.cell
    h.instanceRoot h.intrinsicRoot h.arrayRoot (fun o safe => reachFrame_alloc o safe h.outside)
    f closed hc this ht args ha .undef (by simp [SafeVal, Val.nodes])
  unfold suspendingLocalCall
  split
  · apply (AsyncPrefix.allocate_reachFrame _ h.promiseRoot h.outside).bind
    intro promise hp
    apply entry.request
    intro result ok
    cases result with
    | error e => exact AsyncPrefix.complete_reachFrame h.away h.objects promise hp (.error e) ok
    | ok env =>
      exact asyncActivationInput_frame h.away h.outside h.functionRoot h.promiseRoot h.calls h.objects
        execute promise hp _ (h.body env f.body ok)
  · unfold ordinaryCallBody
    apply entry.bind
    intro env safe
    have project : ReachFrame G r R cells A (FlowSafe A)
        (execute (.stmts env f.body, []) >>= Ret.flow?) := by
      apply (h.body env f.body safe).bind
      intro out ok
      cases out
      case flow flow => exact reachFrame_pure r R cells A flow ok
      all_goals exact reachFrame_unknown r R cells A _ _
    apply project.bind
    intro flow ok
    cases flow
    case ret v => exact reachFrame_pure r R cells A v (ok v rfl)
    all_goals exact reachFrame_pure r R cells A Val.undef (by simp [SafeVal, Val.nodes])

/-- The handler bit chooses which control to resume. Both outcomes have
the original promise and use the first argument (or undefined). -/
theorem dispatch_frame (h : DispatchInputs G r R cells A invoke execute)
    (errors : NativeErrorsFramed W G r R cells A)
    (objectRoot : A (.obj objectProto)) (regexpRoot : A (.obj regexpProto))
    {respond : Nat → List (Option Addr) → Told → M W Val}
    (conversation : ConversationFramed G r R A respond) :
    CallFramed G r R cells A (dispatch invoke execute respond) := by
  intro callee this args hc ht ha
  unfold dispatch
  apply (continuation_frame h.away callee hc).bind
  intro result ok
  cases result with
  | none =>
    exact dispatchCall_reachFrame h.away errors objectRoot h.arrayRoot regexpRoot h.outside
      conversation _ (suspendingLocalCall_frame h) callee this args hc ht ha
  | some saved =>
    obtain ⟨stack, promise, rejected⟩ := saved
    have head : SafeVal A (args.headD .undef) := by
      cases args with
      | nil => simp [SafeVal, Val.nodes]
      | cons v vs => exact ha v List.mem_cons_self
    apply asyncActivationInput_frame h.away h.outside h.functionRoot h.promiseRoot h.calls h.objects
      execute promise ok.2
    cases rejected
    · exact h.fulfill stack _ ok.1 head
    · exact h.reject stack _ ok.1 head

/-- All call paths at successor fuel: reflection primitives, other hosts,
ordinary functions and suspended await handlers. -/
theorem call_frame (n : Nat)
    (h : DispatchInputs G r R cells A (call (W := W) n) (run n))
    (errors : NativeErrorsFramed W G r R cells A)
    (objectRoot : A (.obj objectProto)) (regexpRoot : A (.obj regexpProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (conversation : ConversationFramed G r R A (converse (W := W) n)) :
    CallFramed G r R cells A (call (W := W) (n + 1)) := by
  intro callee this args hc ht ha
  have primitive := reachFrame_prim h.away (call n) h.calls h.outside objectRoot h.arrayRoot h.promiseRoot intrinsic
  by_cases reflectedGet : callee = .host IntrinsicName.reflectGet
  · subst callee
    exact reachFrame_reflectedGetWith h.away (call n) errors h.calls args ha
  by_cases reflectedSet : callee = .host IntrinsicName.reflectSet
  · subst callee
    exact reachFrame_reflectedSetWith h.away (call n) errors h.calls args ha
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
  have regular : call (W := W) (n + 1) callee this args =
      withArgumentsTag (call n) callee this
        (withKeyReflection (call n) callee (args.headD .undef)
          (dispatch (call n) (run n) (converse n) callee this args)) := by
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
      simp [call]
    | _ => rfl
  rw [regular]
  apply reachFrame_withArgumentsTag h.away (call n) h.calls callee this ht
  apply reachFrame_withKeyReflection h.away errors h.arrayRoot h.outside (call n) h.calls
  · cases args with
    | nil => simp [SafeVal, Val.nodes]
    | cons target rest => exact ha target (by simp)
  exact dispatch_frame h errors objectRoot regexpRoot conversation _ _ _ hc ht ha

end CoreJS.Machine

end

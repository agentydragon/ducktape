module

public import EsmSplit.CoreJS.IteratorFrame
public import EsmSplit.CoreJS.IteratorConsumer
import EsmSplit.CoreJS.BindingFrame

@[expose] public section

/-! Reachability of statement results and iterator consumers. The caller supplies the
binding and loop body frames, including safe values for thrown completions. -/

namespace CoreJS

variable {W : World}

def FlowSafe (A : HeapNode → Prop) (flow : Flow) : Prop :=
  ∀ v, flow = .ret v → SafeVal A v

theorem FlowSafe.normal (A : HeapNode → Prop) : FlowSafe A .normal := fun _ h => by cases h

theorem FlowSafe.ret {A : HeapNode → Prop} {v : Val} (hv : SafeVal A v) : FlowSafe A (.ret v) :=
  fun _ h => by
  cases h; exact hv

private def IteratorRemainderSafe (A : HeapNode → Prop) : Option IteratorCursor → Prop
  | none => True
  | some cursor => cursor.Safe A

private theorem bindArrayElements_reachFrame {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (arrayIteratorRoot : A (.obj arrayIteratorProto))
    (bindField : BindingPattern → Val → M W Unit)
    (frame : ∀ p v, SafeVal A v → ReachFrame G r R cells A (fun _ => True) (bindField p v))
    (elements : List (Option BindingPattern)) (cursor : Option IteratorCursor)
    (safe : IteratorRemainderSafe A cursor) :
    ReachFrame G r R cells A (IteratorRemainderSafe A)
      (bindArrayElements call bindField elements cursor) := by
  induction elements generalizing cursor with
  | nil => exact reachFrame_pure r R cells A cursor safe
  | cons pattern rest ih =>
    simp only [bindArrayElements]
    have step :
      ReachFrame G r R cells A (IteratorStepSafe A)
        (cursor.elim (pure none) (fun c => iteratorStep call c pattern.isSome)) := by
      cases cursor
      · exact reachFrame_pure r R cells A none trivial
      · exact iteratorStep_reachFrame away call framed objectRoot arrayRoot intrinsic _ _ safe
    refine step.bind fun result hStep => ?_
    have hv : SafeVal A ((result.map Prod.fst).getD .undef) := by
      cases result
      · simp [SafeVal, Val.nodes]
      · exact hStep.1
    have hn : IteratorRemainderSafe A (result.map Prod.snd) := by
      cases result
      · trivial
      · exact hStep.2
    have binding :
      ReachFrame G r R cells A (fun _ => True)
        (pattern.elim (pure ()) (fun p => bindField p ((result.map Prod.fst).getD .undef))) := by
      cases pattern with
      | none => exact reachFrame_pure r R cells A () trivial
      | some target => exact frame target _ hv
    refine binding.request fun bound hBound => ?_
    cases bound with
    | ok => exact ih _ hn
    | error e =>
      generalize checked : result.map Prod.snd = next at hn ⊢
      cases next with
      | none => exact reachFrame_errorValue e hBound
      | some current =>
        exact
          iteratorClose_reachFrame away call framed objectRoot arrayRoot intrinsic arrayIteratorRoot current hn
            (.error e) hBound

theorem bindArrayPattern_reachFrame {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (objectRoot : A (.obj objectProto))
    (arrayIteratorRoot : A (.obj arrayIteratorProto)) (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (allocate :
      ∀ o : Obj,
        (∀ node ∈ o.nodes, A node) →
          ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr))
    (fuel : Nat) (bindField : BindingPattern → Val → M W Unit)
    (frame : ∀ p v, SafeVal A v → ReachFrame G r R cells A (fun _ => True) (bindField p v))
    (elements : List (Option BindingPattern)) (rest : Option BindingPattern) (v : Val)
    (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True)
      (bindArrayPattern call fuel bindField elements rest v) := by
  unfold bindArrayPattern
  refine
    (getIterator_reachFrame away call framed objectRoot arrayRoot intrinsic arrayIteratorRoot v hv).bind
      fun cursor hc => ?_
  refine
    (bindArrayElements_reachFrame away call framed objectRoot arrayRoot intrinsic arrayIteratorRoot bindField frame
          elements (some cursor) hc).bind
      fun next hn => ?_
  cases rest with
  | none =>
    cases next with
    | none => exact reachFrame_pure r R cells A () trivial
    | some current =>
      exact
        iteratorClose_reachFrame away call framed objectRoot arrayRoot intrinsic arrayIteratorRoot current hn (.ok ())
          trivial
  | some
    target =>
    have collected :
      ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v)
        (next.elim (pure []) (collectIterator call fuel)) := by
      cases next with
      | none => exact reachFrame_pure r R cells A [] (by simp)
      | some current => exact collectIterator_reachFrame away call framed objectRoot arrayRoot intrinsic fuel current hn
    exact
      collected.bind fun values hv =>
        (allocate _ (literalArray_nodes arrayRoot values hv)).bind fun a ha =>
          frame target (.obj a) (safeVal_obj.2 ha)

theorem loopIterator_reachFrame {r R cells A} (away : Away r R A) (call : Call W)
    (framed : CallFramed G r R cells A call) (objectRoot : A (.obj objectProto))
    (arrayRoot : A (.obj arrayProto))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (arrayIteratorRoot : A (.obj arrayIteratorProto))
    (iteration : Val → M W Flow)
    (frame : ∀ v, SafeVal A v → ReachFrame G r R cells A (FlowSafe A) (iteration v)) (fuel : Nat)
    (cursor : IteratorCursor) (safe : cursor.Safe A) :
    ReachFrame G r R cells A (FlowSafe A) (loopIterator call iteration fuel cursor) := by
  induction fuel generalizing cursor with
  | zero => exact reachFrame_fuel
  | succ fuel ih =>
    simp only [loopIterator]
    refine
      (iteratorStep_reachFrame away call framed objectRoot arrayRoot intrinsic cursor true safe).bind
        fun result hStep => ?_
    cases result with
    | none => exact reachFrame_pure r R cells A Flow.normal (FlowSafe.normal A)
    | some pair =>
      obtain ⟨value, next⟩ := pair
      refine (frame value hStep.1).request fun result h => ?_
      have close :=
        iteratorClose_reachFrame (P := FlowSafe A) away call framed objectRoot arrayRoot intrinsic arrayIteratorRoot
          next hStep.2
      cases result with
      | error e => exact close (.error e) h
      | ok flow =>
        cases flow with
        | normal
        | cont => exact ih next hStep.2
        | brk => exact close (.ok .normal) (FlowSafe.normal A)
        | ret v => exact close (.ok (.ret v)) h
        | breakTo label => exact close (.ok (.breakTo label)) h
        | continueTo label => exact close (.ok (.continueTo label)) h

end CoreJS

end

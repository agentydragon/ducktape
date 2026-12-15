module

public import EsmSplit.CoreJS.OpenCall

@[expose] public section

namespace CoreJS.HoistedFunctionLink

variable {w : World} {c : OpenCall w} {s : State w} {name : String} {a : Addr}

/-- For a direct initializer with one object argument, rule out the special
cases in `callFn` and `hostInvoke` before handing the object to the world. -/
def hostFallback (s : State w) (name : String) (a : Addr) : Bool :=
  name != IntrinsicName.reflectSet && name != IntrinsicName.reflectGet &&
  name != Object.definePropertyHandle && name != IntrinsicName.objectGetOwnPropertyDescriptor &&
  name != Object.definePropertiesHandle && name != Object.getOwnPropertyDescriptorsHandle &&
  name != Object.hasOwnHandle && (CollectionCall.local? name .undef [.obj a]).isNone &&
  !hostAnswers s name .undef [.obj a]

/-- The production call spends one tick on dispatch. The initializer resumes
only on a normal reply, with all effects of the conversation intact. -/
theorem OpenCall.invoke_host (callee : c.callee = .host name) (args : c.args = [.obj a])
    (route : hostFallback s name a) (n : Nat) :
    c.invoke (callFn (n + 1)) s =
      ((toW (.obj a) >>= fun arg =>
        converse n hostCode [] (.host name (.prim .undef) [arg] false)) >>= c.resume) s := by
  simp only [hostFallback, Bool.and_eq_true, bne_iff_ne, Option.isNone_iff_eq_none,
    Bool.not_eq_true'] at route
  obtain ⟨⟨⟨⟨⟨⟨⟨⟨set, get⟩, one⟩, read⟩, define⟩, descriptors⟩, own⟩, collection⟩, answers⟩ := route
  have notKeys : OwnKeyKind.ofIntrinsic? name = none := by
    cases h : OwnKeyKind.ofIntrinsic? name with
    | none => rfl
    | some => simp [hostAnswers, h] at answers
  have regular : callFn (W := w) (n + 1) (.host name) .undef [.obj a] =
      dispatchCall (fun run => run) (runLocalCall (callFn n) (execStmts n)) (converse n) (.host name) .undef [.obj a] := by
    simp [callFn, set, get, one, read, define, withKeyReflection, notKeys, withArgumentsTag]
    intro _
    rfl
  rw [OpenCall.invoke, callee, args, regular]
  change (hostInvoke (fun run => run) (converse n) name .undef [.obj a] >>= c.resume) s = _
  simp only [hostInvoke, beq_eq_false_iff_ne.mpr descriptors, beq_eq_false_iff_ne.mpr own,
    Bool.false_eq_true, ↓reduceIte, collection, show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
    List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
  simp only [M.bind_apply, getState, answers, State.programGenerator, Bool.false_and, Bool.false_eq_true,
    ↓reduceIte]
  cases toW (.obj a) s <;> rfl

private theorem handoff (s : State w) (a : Addr) :
    ∃ k t, toW (.obj a) s = .ok (.handle k) t ∧ fromW (.handle k) t = .ok (.obj a) t := by
  simp only [toW]
  split
  · next k found =>
      obtain ⟨lt, eq, _⟩ := Array.findIdx?_eq_some_iff_getElem.mp found
      refine ⟨k, s, rfl, ?_⟩
      simp only [fromW, Array.getElem?_eq_getElem lt, eq_of_beq eq]
  · refine ⟨_, _, rfl, ?_⟩
    simp [fromW]

/-- Once a source initializer reaches this dispatch, both ordered schedules
start the same conversation with a handle resolving to the argument. This
requires neither a finished run nor a prediction of the world's requests. -/
theorem OrderedLinks.hostDispatch {source candidate : Program} {display : Display} {n id : Nat}
    (proof : OrderedLinks source candidate) (hit : Reaches source display callFn (n + 1) id c s)
    (callee : c.callee = .host name) (args : c.args = [.obj a]) (route : hostFallback s name a) :
    ∃ k t, toW (.obj a) s = .ok (.handle k) t ∧ fromW (.handle k) t = .ok (.obj a) t ∧
      let result := (converse n hostCode [] (.host name (.prim .undef) [.handle k] false) >>= c.resume) t
      runProgram w display (n + 3) source = result ∧ runProgram w display (n + 3) candidate = result := by
  obtain ⟨k, t, sent, resolves⟩ := handoff s a
  refine ⟨k, t, sent, resolves, ?_⟩
  rw [hit.runProgram, (proof.openCall hit).runProgram, c.invoke_host callee args route]
  simp only [M.bind_apply, sent, and_self]

end CoreJS.HoistedFunctionLink

end

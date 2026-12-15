module

public import EsmSplit.CoreJS.Runtime.Object.Access

public section

namespace CoreJS

/-- An ambient "call" observation on the original Object.prototype.toString
suffices exactly while the live Function prototype still supplies that
method as a data property. Even a getter returning the same method fails
this test. A successful read preserves the entire evaluator state. -/
theorem getProp_toString_call_iff {W : World} {s t : State W} {v : Val} (call : Call W)
    (observed : W.hostRef (.property Object.prototypeToStringHandle "call") s.world.state =
      some (.identity IntrinsicName.functionCall, s.world.state)) :
    getProp call (.host Object.prototypeToStringHandle) (.str "call") s = .ok v t ↔
      v = .host IntrinsicName.functionCall ∧ t = s ∧
      ∃ fn w e c, s.objAt functionProto = some fn ∧ fn.proxy = none ∧
        fn.props.lookup (.str "call") = some (.data (.host IntrinsicName.functionCall) w e c) := by
  have read : readObservedRef (.property Object.prototypeToStringHandle "call") s =
      .ok (.host IntrinsicName.functionCall) s := by
    simp only [readObservedRef, M.bind_apply, readHostRef, worldAnswer, World.observeRef, observed]
    cases W.errorRealm.isSome <;> rfl
  have route : observedHostProperty Object.prototypeToStringHandle "call" = false := by
    have other : Object.prototypeToStringHandle.startsWith "window." = false :=
      String.startsWith_string_eq_false_iff.mpr (by decide)
    unfold observedHostProperty
    rw [other]
    decide
  change hostMember Object.prototypeToStringHandle "call" s = .ok v t ↔ _
  simp only [hostMember, route, Bool.false_eq_true, ↓reduceIte]
  change readInheritedHostMethod Object.prototypeToStringHandle "call" s = .ok v t ↔ _
  unfold readInheritedHostMethod
  rw [M.bind_apply, read]
  change ((inheritedFunctionMethodIntact "call" IntrinsicName.functionCall >>= fun intact =>
    if intact then pure (.host IntrinsicName.functionCall)
    else unknown "cannot verify Object.prototype.toString.call after Function.prototype.call changed") s =
    .ok v t) ↔ _
  have pure_ok {α : Type} (a : α) (u : State W) : (pure a : M W α) u = .ok a u := rfl
  cases obj : s.objAt functionProto with
  | none =>
    simp only [inheritedFunctionMethodIntact, M.bind_apply, getNonProxyObj, obj]
    simp
  | some fn =>
    cases proxy : fn.proxy with
    | some _ =>
      simp only [inheritedFunctionMethodIntact, M.bind_apply, getNonProxyObj, obj, proxy,
        Option.isSome_some, ↓reduceIte, unknown]
      simp [proxy]
    | none =>
      simp only [inheritedFunctionMethodIntact, M.bind_apply, getNonProxyObj, obj, proxy, pure_ok,
        Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
      split
      · rename_i current w e c found
        by_cases same : current = IntrinsicName.functionCall
        · subst current
          have live : ∃ method a b d, some fn = some method ∧ method.proxy = none ∧
              method.props.lookup (.str "call") = some (.data (.host IntrinsicName.functionCall) a b d) :=
            ⟨fn, w, e, c, rfl, proxy, found⟩
          simp only [live, and_true, beq_self_eq_true, ↓reduceIte, pure_ok, Res.ok.injEq]
          exact and_congr eq_comm eq_comm
        · simp [found, same, unknown]
      · rename_i missing
        simp [unknown]
        grind

end CoreJS

end

module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.NativeSource

public section

namespace CoreJS.NativeSource

/-- The callable stored on Function.prototype is a heap object. With its
original code and a host receiver, the machine hands the exact receiver
to the world without looking at its name property or allocating a handle. -/
theorem call_toString {W : World} {s : State W} {method : Obj}
    (found : s.objAt functionToString = some method) (ordinary : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (receiver : String) (n : Nat) :
    Machine.call (n + 1) (.obj functionToString) (.host receiver) [] s =
      Machine.converse n hostCode [] (.host IntrinsicName.functionPrototypeToString (.host receiver) [] false) s := by
  have target : proxyCallTarget (.obj functionToString) s = .ok (.obj functionToString) s := by
    simp [proxyCallTarget, inspectProxy, State.proxyOf, M.bind_apply, found, ordinary, pure]
  have read : getNonProxyObj functionToString s = .ok method s := by
    simp [getNonProxyObj, found, ordinary]
  have untyped : IntrinsicName.functionPrototypeToString.startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  have unavailable : staticFunctionIdentities.contains IntrinsicName.functionPrototypeToString = false := by
    -- Either branch of member's prototype test gives distinct handles for
    -- every static namespace. No suffix computation is needed in the kernel.
    simp only [staticFunctionIdentities, hostNamespaces, List.flatMap_cons, IntrinsicIdentity.member]
    cases "Math".endsWith ".prototype" <;> cases "Number".endsWith ".prototype" <;>
      cases "String".endsWith ".prototype" <;> decide
  have separate : worldArgs IntrinsicName.functionPrototypeToString (.host receiver) [] = none := by
    unfold worldArgs worldFunction
    rw [unavailable]
    split <;> rfl
  have external : hostAnswers s IntrinsicName.functionPrototypeToString (.host receiver) [] = false := by
    unfold hostAnswers
    rw [untyped, separate]
    rfl
  have original : Machine.continuation? (.obj functionToString) s = .ok none s := by
    simp only [Machine.continuation?, M.bind_apply, getState, found, Option.bind_some, code]
    rfl
  simp only [Machine.call, Machine.dispatch, original, dispatchCall, dispatchCallWithDeferred,
    M.bind_apply, target, read, code]
  change hostInvoke (fun run => run) (Machine.converse n) IntrinsicName.functionPrototypeToString (.host receiver) [] s = _
  simp only [hostInvoke, M.bind_apply, getState, external,
    show CollectionCall.local? IntrinsicName.functionPrototypeToString (.host receiver) [] = none from rfl,
    show (IntrinsicName.functionPrototypeToString == Object.getOwnPropertyDescriptorsHandle) = false from rfl,
    show (IntrinsicName.functionPrototypeToString == Object.hasOwnHandle) = false from rfl,
    Bool.false_eq_true, ↓reduceIte]
  rfl

/-- The selected observation determines the machine result, including
the complete final state. No successful reference execution is assumed. -/
theorem call_measured {observed : List Receiver} {r : Receiver} {base : World} {facts : HostPremises}
    {s : State (facts.specialize (world base observed))} {method : Obj}
    (measured : r ∈ observed) (found : s.objAt functionToString = some method)
    (ordinary : method.proxy = none) (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (n : Nat) :
    Machine.call (n + 2) (.obj functionToString) (.host r.identity) [] s =
      .ok (.str r.source) s := by
  rw [call_toString found ordinary code, Machine.converse]
  simp only [conversationStep, M.bind_apply, talk_frame measured]
  rfl

end CoreJS.NativeSource

end

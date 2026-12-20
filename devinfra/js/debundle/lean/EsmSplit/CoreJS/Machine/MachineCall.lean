module

public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS.Machine

/-- [Call](https://tc39.es/ecma262/#sec-call) on a local closure consumes
one tick before entering the stored function with the supplied receiver
and arguments. Check the live object. A proxy may redirect the call, a
class constructor throws and an opaque function has its own dispatch. -/
theorem call_local {w : World} {s : State w} {a : Addr} {o : Obj} {f : Func} {closed : Env} {fields}
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure f closed fields))
    (callable : (f.kind == .classCtor) = false) (source : f.opaqueBody = none)
    (n : Nat) (this : Val) (args : List Val) :
    call (n + 1) (.obj a) this args s =
      suspendingLocalCall (call n) (run n) f closed this args s := by
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, found, plain]
  simp only [call, dispatch, continuation?, getState, found, Option.bind_some, code,
    dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, plain,
    M.bind_apply, pure, get, callable, Bool.false_eq_true, ↓reduceIte, source]

end CoreJS.Machine

end

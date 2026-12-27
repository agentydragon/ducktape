module

public import CoreJS.Runtime.Property.Access

@[expose] public section

/-! The instanceof operator and ordinary function instance checks. -/

namespace CoreJS

variable {W : World}

/-- OrdinaryHasInstance, after the callable check. A primitive left operand
returns false before looking up the constructor's prototype. -/
def ordinaryInstance (call : Call W) (value ctor : Val) : M W Val := do
  match value with
  | .obj a =>
    let proto ← getProp call ctor (.str "prototype")
    let target ← requireObj "constructor prototype" proto
    let o ← getNonProxyObj a
    return .bool (← chainContains target o.proto)
  | .error .. | .host _ =>
    unknown "instanceof on an unmodeled object"
  | _ =>
    pure (.bool false)

/-- InstanceofOperator reads @@hasInstance before testing callability. A
custom method receives the RHS as its receiver and the LHS as its argument. -/
def instanceOf (call : Call W) (value ctor : Val) : M W Val := do
  let _ ← requireObj "right-hand side of instanceof" ctor
  let method ← getProp call ctor (.symbol (.wellKnown .hasInstance))
  if method == .host (.intrinsic ⟨"%Function.prototype[%Symbol.hasInstance%]%"⟩) then
    if
        ←
          (do
              pure (isCallable (← getState) ctor) : M W Bool) then
      ordinaryInstance call value ctor
    else
      pure (.bool false)
  else if method == .null || method == .undef then
    if
        ←
          (do
              pure (isCallable (← getState) ctor) : M W Bool) then
      ordinaryInstance call value ctor
    else
      throwErr .type "right-hand side of instanceof is not callable"
  else
    let result ← call method ctor [value]
    return .bool (← lift (toBoolean result W.hostObject))

end CoreJS

end

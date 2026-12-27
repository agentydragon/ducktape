module

public import CoreJS.Runtime.ECMAScript.Error.Basic

@[expose] public section

/-! Chromium-specific Error constructor properties. -/

namespace CoreJS

/-- The Error constructor properties observed in the pinned Chromium realm. -/
def chromiumErrorConstructorObjectFor (functionPrototype chromiumErrorPrototype : Addr) : Obj :=
  let ctor := errorConstructorFor functionPrototype chromiumErrorPrototype
  { ctor with props := ctor.props ++
    [intrinsicLink "captureStackTrace" (.embedder "Error.captureStackTrace"), intrinsicLink "isError" Error.isErrorHandle,
      (PropertyKey.str "stackTraceLimit", Property.data (.num 10) true true true)] }

end CoreJS

end

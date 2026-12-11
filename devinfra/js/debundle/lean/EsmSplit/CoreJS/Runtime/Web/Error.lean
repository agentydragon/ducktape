module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Error

@[expose] public section

/-! Chromium-specific Error constructor properties. -/

namespace CoreJS

/-- The Error constructor properties observed in the pinned Chromium realm. -/
def chromiumErrorConstructorObjectFor (functionPrototype chromiumErrorPrototype : Addr) : Obj :=
  let ctor := errorConstructorFor functionPrototype chromiumErrorPrototype
  { ctor with props := ctor.props ++ hostMembers "Error" ["captureStackTrace"] ++
    [intrinsicLink "isError" (.member "Error" "isError"),
      (PropertyKey.str "stackTraceLimit", Property.data (.num 10) true true true)] }

end CoreJS

end

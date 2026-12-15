module

import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype

public section

open CoreJS

private def scenario : M World.probe (List Bool) := do
  let call := callFn 30
  let eval := evalExpr 30 ⟨[], .undef, none⟩
  let iterator ← eval (.callMethod (.arr [.num 37]) (.str "values") [])
  let saved ← getProp call iterator (.str "next")
  let replacement ← eval (.func (.mk (.fixed "replacement") .normal false [] [.ret (.num 99)]))
  setProp call (.obj arrayIteratorProto) (.str "next") replacement
  let savedResult ← call saved iterator []
  let savedValue ← getProp call savedResult (.str "value")
  let savedDone ← getProp call savedResult (.str "done")
  let current ← getProp call iterator (.str "next")
  let replacedResult ← call current iterator []
  setProp call (.obj arrayIteratorProto) (.str "next") saved
  let restored ← getProp call iterator (.str "next")
  pure [saved == arrayIteratorNextValue, savedValue == .num 37, savedDone == .bool false,
    current == replacement, replacedResult == .num 99, restored == saved]

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok checks _ =>
    unless checks.all id do
      throw (IO.userError s!"Array Iterator identity regression failed: {checks}")
  | .throw err _ => throw (IO.userError s!"Array Iterator identity regression threw: {err}")
  | .unknown why _ => throw (IO.userError s!"Array Iterator identity regression was unknown: {why.message}")
  | .fuel => throw (IO.userError "Array Iterator identity regression ran out of fuel")
  | .violated promise => throw (IO.userError s!"Array Iterator identity regression violated {promise}")

end

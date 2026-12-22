module

import EsmSplit.CoreJS.StableIntrinsicRecognition

open CoreJS

public def main : IO Unit := do
  let pi := StableIntrinsic.standardMathPI
  let symbol := StableIntrinsic.unreplacedSymbol
  let method := StableIntrinsic.mathMin
  let some ⟨selected, _⟩ := StableIntrinsic.selectDirect? [pi, method] method.readExpr
    | throw (IO.userError "failed to skip a different property on Math")
  unless selected == method && (selected.recognize? selected.readExpr).isSome do
    throw (IO.userError "wrong selected method")
  unless (symbol.recognize? (symbol.registryExpr "token")).isSome &&
      (pi.recognize? (.binary .div pi.readExpr (.num 2))).isSome do
    throw (IO.userError "missing literal registry key or numeric division")
  if (symbol.recognize? (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "k"])).isSome ||
      (method.recognize? (.binary .div method.readExpr (.num 2))).isSome ||
      (pi.recognize? (.binary .div pi.readExpr (.var "x"))).isSome then
    throw (IO.userError "accepted an unproved conversion or dynamic operand")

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
  unless (symbol.recognize? (symbol.registryExpr "token")).isSome do
    throw (IO.userError "missing literal registry key")
  if (symbol.recognize? (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "k"])).isSome then
    throw (IO.userError "accepted an unproved conversion")

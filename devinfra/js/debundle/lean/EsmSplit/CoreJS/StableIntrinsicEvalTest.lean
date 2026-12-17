module

import EsmSplit.CoreJS.StableIntrinsic

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

/-- These checks exercise the evaluator proof returned by StableIntrinsic.evalValue?. -/
public def main : IO Unit := do
  let d := StableIntrinsic.standardMathPI
  let method := StableIntrinsic.mathMin
  require (d.evalValue? method.readExpr).isNone "an unreplaced Math binding establishes no writable method"
  require (method.evalValue? method.readExpr).isSome "the selected property observation establishes Math.min"
  -- `Symbol.for` of a string literal through the unreplaced `Symbol` is the registered symbol, without effects.
  let symbol := StableIntrinsic.unreplacedSymbol
  require (symbol.evalValue? (symbol.registryExpr "react.element")).isSome
    "Symbol.for of a string literal is pure under unreplaced-Symbol"
  require (d.evalValue? (symbol.registryExpr "react.element")).isNone "unreplaced-Math premises no Symbol.for"
  -- A key that is not a string literal may need user code to convert.
  require (symbol.evalValue? (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "key"])).isNone
    "Symbol.for of a variable key is not pure"
  require (d.evalValue? (.binary .div d.readExpr (.num 2))).isSome "missing numeric division"
  require (method.evalValue? (.binary .div method.readExpr (.num 2))).isNone "method coerced to number"
  require (d.evalValue? (.binary .div d.readExpr (.var "x"))).isNone "dynamic denominator admitted"

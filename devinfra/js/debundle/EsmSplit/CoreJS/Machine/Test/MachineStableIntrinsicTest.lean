module

import EsmSplit.CoreJS.Machine.MachineStableIntrinsic

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def result? (d : StableIntrinsic) (e : Expr) :=
  (d.recognize? e).map StableIntrinsic.ValueShape.result

public def main : IO Unit := do
  let d := StableIntrinsic.standardMathPI
  let method := StableIntrinsic.mathMin
  require (result? d method.readExpr).isNone "an unreplaced Math binding establishes no writable method"
  require (result? method method.readExpr).isSome "the selected property observation establishes Math.min"
  -- `Symbol.for` of a string literal through the unreplaced `Symbol` is the registered symbol, without effects.
  let symbol := StableIntrinsic.unreplacedSymbol
  require (result? symbol (symbol.registryExpr "react.element")).isSome
    "Symbol.for of a string literal is pure under unreplaced-Symbol"
  require (result? d (symbol.registryExpr "react.element")).isNone "unreplaced-Math premises no Symbol.for"
  -- A key that is not a string literal may need user code to convert.
  require (result? symbol (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "key"])).isNone
    "Symbol.for of a variable key is not pure"
  require (result? d (.binary .div d.readExpr (.num 2))).isSome "missing numeric division"
  require (result? method (.binary .div method.readExpr (.num 2))).isNone "method coerced to number"
  require (result? d (.binary .div d.readExpr (.var "x"))).isNone "dynamic denominator admitted"
  for (descriptor, expr, value, ticks) in [
      (d, d.readExpr, d.property.value.val, 7),
      (symbol, symbol.registryExpr "app.element", .symbol (.registered "app.element"), 13),
      (d, .binary .div d.readExpr (.num 2), .num 1.5707963267948966, 11)] do
    let some result := result? descriptor expr | throw (IO.userError "missing machine result")
    require (result.cost == ticks && result.value == value) "incorrect value or transition count"

module

import EsmSplit.CoreJS.Runtime.ECMAScript.PrimitiveCalls

public section

open CoreJS CoreJS.NativePrimitiveCalls

private def result (fn : String) (args : List Primitive) : IO Unit := do
  let some (.ret (.num number)) := numericCall fn args | throw (IO.userError s!"{fn} did not return a number")
  if number.isNaN then IO.println "NaN" else IO.println number.toBits.toNat

def main : IO Unit := do
  let negativeZero := Float.ofBits 0x8000000000000000
  for fn in ["%Math.min%", "%Math.max%"] do
    result fn []
    result fn [.num 0, .num negativeZero]
    result fn [.num negativeZero, .num 0]
    result fn [.num 12, .num (-3), .num 7]
    for value in [Primitive.num Num.nan, .str "1"] do
      unless numericCall fn [value] matches some (.unknown _) do
        throw (IO.userError s!"unexpected numeric assumption in {fn}")
  for args in [[], [.null], [.bool true], [.str "-0", .num 4]] do
    result "Number" args
  for args in [[], [.num 0], [.num 1], [.num (-1)], [.num 2147483648],
      [.num 4294967297], [.str "4"], [.num 0.75], [.num Num.nan]] do
    result "%Math.clz32%" args
  for fn in ["%Math.abs%", "%Math.floor%"] do
    for args in [[], [.num negativeZero], [.num (-1.75)], [.str "1.75"], [.num Num.inf]] do
      result fn args
  let leadingBOM := JSString.ofUnits (0xfeff :: ("+.5e2px" : JSString).units)
  for args in [[], [.str "3.125.9"], [.str leadingBOM], [.str "1e+"], [.str "-0tail"],
      [.str "-Infinitytail"], [.str "x"], [.str "0x10"], [.str "4e500"], [.str "-4e-500"], [.num 12],
      [.str (JSString.ofUnits [0x0031, 0xd800, 0x0032])]] do
    result "parseFloat" args

end

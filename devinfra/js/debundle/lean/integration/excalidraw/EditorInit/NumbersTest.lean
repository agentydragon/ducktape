module

import EditorInit.Numbers

public section

open CoreJS EditorInit

private def result (fn : String) (args : List Primitive) : IO Unit := do
  let some (.ret (.num number)) := numericCall fn args | throw (IO.userError s!"{fn} did not return a number")
  IO.println number.toBits.toNat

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

end

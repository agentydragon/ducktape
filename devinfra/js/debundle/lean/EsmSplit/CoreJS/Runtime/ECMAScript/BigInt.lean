module

public import EsmSplit.CoreJS.JSString
import EsmSplit.CoreJS.Number

public section

namespace CoreJS.BigInt

/-- StringToBigInt. Only decimal forms permit a sign. Parse directly into
an arbitrary-precision integer, including for non-decimal inputs. -/
def ofString? (text : JSString) : Option Int := do
  let cs := (← text.toString?).toList
  match ((cs.dropWhile Num.isSpace).reverse.dropWhile Num.isSpace).reverse with
  | [] => return 0
  | '+' :: ds => return Int.ofNat (← Num.natOf 10 ds)
  | '-' :: ds => return -Int.ofNat (← Num.natOf 10 ds)
  | '0' :: 'x' :: ds | '0' :: 'X' :: ds => return Int.ofNat (← Num.natOf 16 ds)
  | '0' :: 'o' :: ds | '0' :: 'O' :: ds => return Int.ofNat (← Num.natOf 8 ds)
  | '0' :: 'b' :: ds | '0' :: 'B' :: ds => return Int.ofNat (← Num.natOf 2 ds)
  | ds => return Int.ofNat (← Num.natOf 10 ds)

/-- NumberToBigInt uses the actual integral IEEE value, not its shortest
decimal spelling or a bounded machine-integer conversion. -/
def ofNumber? (n : Float) : Option Int :=
  if n.isNaN || n.isInf || n.floor != n then none else some (Num.truncInt n)

end CoreJS.BigInt

end

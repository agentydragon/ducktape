module

public import EsmSplit.CoreJS.Value

public section

open CoreJS

namespace EditorInit

/-- Min/max over numeric arguments. ECMAScript breaks ties at zero by sign.
A NaN result or a coercion requires behavior beyond the pinned numeric calls. -/
private def mathExtremum (maximum : Bool) (args : List Primitive) : HostResult :=
  let bound := Float.ofBits (if maximum then 0xfff0000000000000 else 0x7ff0000000000000)
  let result := args.foldlM (m := Option) (fun current arg => do
    let .num x := arg | none
    guard (!x.isNaN)
    let preferZero := x == 0 && current == 0 && ((x.toBits == 0) == maximum)
    return if preferZero || (if maximum then current < x else x < current) then x else current) bound
  match result with
  | some n => .ret (.num n)
  | none => .unknown "Math.min/max requires numeric arguments without NaN"

/-- Numeric calls observed in editor startup, on primitive inputs. -/
def numericCall (fn : String) (args : List Primitive) : Option HostResult := do
  match fn with
  | "%Math.max%" => return mathExtremum true args
  | "%Math.min%" => return mathExtremum false args
  | "parseFloat" =>
    match toStr (args.headD .undef).val with
    | .ok text => return .ret (.num (Num.parseFloat (text.units.map (Char.ofNat ∘ UInt16.toNat))))
    | .error (.error kind message) => return .error kind message
    | .error (.unknown reason) => return .unknown reason
  | "Number" | "%Math.clz32%" =>
    let first := args.headD (.num 0)
    match toNumber first.val with
    | .ok n =>
      if fn == "Number" then return .ret (.num n)
      let word := Num.toUint32 n
      return .ret (.num (Float.ofNat (if word == 0 then 32 else 31 - word.log2)))
    | .error (.error kind message) => return .error kind message
    | .error (.unknown reason) => return .unknown reason
  | _ => none

end EditorInit

end

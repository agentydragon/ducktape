module

import CoreJS.Runtime.ECMAScript.PrimitiveCalls

public section

open CoreJS

private def printUnits (result : Except Abort JSString) : IO Unit := do
  let .ok text := result | throw (IO.userError "primitive arguments failed")
  IO.println (Lean.toJson (text.units.map UInt16.toNat)).compress

private def printCodePoint (result : Except Abort (Option Nat)) : IO Unit := do
  let .ok codePoint := result | throw (IO.userError "codePointAt argument conversion failed")
  IO.println (Lean.toJson codePoint).compress

def main : IO Unit := do
  let text : JSString := "a😀z"
  for args in [[], [.num 1], [.num 2], [.num 3], [.num 4], [.num (-1)], [.num (-0.5)],
      [.num 1.9], [.num Num.nan], [.num Num.inf], [.num (-Num.inf)], [.str "0x2"],
      [.str "bad"], [.null], [.bool true]] do
    printCodePoint (stringCodePointAt text args)
  let isolated := JSString.ofUnits [0xd83d, 65, 0xdc00]
  for args in [[], [.num 1], [.num 2], [.num 3]] do
    printCodePoint (stringCodePointAt isolated args)
  for args in [[], [.num 1, .num 2], [.num 2, .num 3], [.num (-1.5)],
      [.num (-Num.inf), .num Num.inf], [.num Num.inf], [.num 3, .num 1],
      [.num Num.nan, .undef], [.str "0x1", .bool true], [.null, .str "2.9", .num 0]] do
    printUnits (stringSlice text args)
  for args in [[], [.num 1, .num 2], [.num 2, .num 3], [.num 3, .num 1], [.num (-2), .num 2.9],
      [.num Num.inf, .num (-Num.inf)], [.num 2, .undef], [.num 2, .num Num.nan],
      [.str "0x2", .bool true], [.num 1, .null, .num 3]] do
    printUnits (stringSubstring text args)
  for args in [[], [.num 0xd83d, .num 0xde00], [.num 0xdfff], [.num (-1), .num 65537.9],
      [.num Num.nan, .num Num.inf, .num (-Num.inf)], [.str "0x41", .bool true, .null, .undef]] do
    printUnits (stringFromCharCode args)

  let positions : List (List Primitive) := [[], [.undef], [.num (-Num.inf)], [.num (-1.5)],
    [.num Num.nan], [.num 0], [.num 1.9], [.num 2], [.num 3], [.num 4], [.num 9],
    [.num Num.inf], [.str "2.7"], [.bool true], [.null]]
  for source in [text, isolated] do
    for position in positions do
      match NativePrimitiveCalls.primitiveCall (HostIdentity.intrinsic ⟨"%String.prototype.charAt%"⟩) (.str source) position with
      | some (.ret (.str value)) => printUnits (.ok value)
      | _ => throw (IO.userError "unexpected charAt result")
  for method in ["startsWith", "endsWith", "includes", "indexOf"] do
    let fn := HostIdentity.intrinsic (.member "String.prototype" method)
    for query in (["", "a", "😀", "z", "a😀z", "a😀zz", JSString.ofUnits [0xd83d],
        JSString.ofUnits [0xde00]] : List JSString) do
      for position in positions do
        match NativePrimitiveCalls.primitiveCall fn (.str text) (.str query :: position) with
        | some (.ret (.bool b)) => IO.println (Lean.toJson b).compress
        | some (.ret (.num n)) => IO.println (Lean.toJson n).compress
        | _ => throw (IO.userError s!"unexpected result for {method}")

end

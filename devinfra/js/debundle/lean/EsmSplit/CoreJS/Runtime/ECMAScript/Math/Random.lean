module

public import EsmSplit.CoreJS.World
public import Lean.Data.Json

public section

/-! Ordered Math.random observations and the same engine's radix-36 spelling
for each observed Number. Only Math.random calls advance the sequence. -/

namespace CoreJS

structure RandomDraw where
  bits : UInt64
  radix36 : String

namespace RandomDraw

private def digit36 (c : Char) : Bool :=
  ('0' ≤ c && c ≤ '9') || ('a' ≤ c && c ≤ 'z')

private def parseBits (s : String) : Except String UInt64 := do
  unless s.length == 16 do throw "a Math.random sample needs 16 hexadecimal digits"
  s.toList.foldlM (fun bits c => do
    let digit ←
      if '0' ≤ c && c ≤ '9' then pure (c.toNat - '0'.toNat)
      else if 'a' ≤ c && c ≤ 'f' then pure (c.toNat - 'a'.toNat + 10)
      else throw "invalid hexadecimal digit in a Math.random sample"
    return (bits <<< 4) + UInt64.ofNat digit) 0

private def parse (json : Lean.Json) : Except String RandomDraw := do
  let bits ← parseBits (← (← json.getObjVal? "bits").getStr?)
  -- With the sign bit clear, binary64 encodings are ordered by value.
  unless bits < 0x3ff0000000000000 do throw "a Math.random sample must be in [0, 1)"
  let radix36 ← (← json.getObjVal? "radix36").getStr?
  let valid := if bits == 0 then radix36 == "0" else
    match radix36.toList with
    | '0' :: '.' :: digits => !digits.isEmpty && digits.all digit36
    | _ => false
  unless valid do throw "invalid radix-36 spelling of a Math.random sample"
  return { bits, radix36 }

def parseArray (json : Lean.Json) : Except String (Array RandomDraw) := do
  let draws ← (← json.getArr?).mapM parse
  let mut seen : Std.HashMap UInt64 String := {}
  for draw in draws do
    if let some previous := seen[draw.bits]? then
      unless previous == draw.radix36 do throw "different radix-36 spellings for identical Math.random bits"
    seen := seen.insert draw.bits draw.radix36
  return draws

def step (draws : Array RandomDraw) (consumed : Nat) (fn : String) (receiver : Primitive)
    (args : List Primitive) : Option (HostResult × Nat) :=
  match fn, receiver, args with
  | "%Math.random%", _, [] =>
    match draws[consumed]? with
    | some draw => some (.ret (.num (Float.ofBits draw.bits)), consumed + 1)
    | none => some (.unknown "Math.random exhausted the deployment input", consumed)
  | "Number.prototype.toString", .num n, [.num radix] =>
    if radix == 36 then
      match draws.find? (fun draw => draw.bits == n.toBits) with
      | some draw => some (.ret (.str draw.radix36), consumed)
      | none => some (.unknown "no radix-36 observation for these Number bits", consumed)
    else none
  | _, _, _ => none

end RandomDraw

end CoreJS

end

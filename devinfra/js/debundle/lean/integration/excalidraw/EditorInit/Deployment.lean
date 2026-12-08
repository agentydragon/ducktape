module

public import Lean.Data.Json

public section

open Lean (Json)

namespace EditorInit

structure RandomDraw where
  bits : UInt64
  radix36 : String

structure NavigatorData where
  platform : String
  userAgent : String

/-- Feature checks made by the editor before selecting its clipboard implementation. -/
structure ClipboardFeatures where
  available : Bool
  readText : Bool
  writeText : Bool
  write : Bool
  item : Bool
  toBlob : Bool
  deriving Lean.FromJson

def ClipboardFeatures.has (f : ClipboardFeatures) : String → String → Option Bool
  | "navigator", "clipboard" => some f.available
  | "clipboard", "readText" => some f.readText
  | "clipboard", "writeText" => some f.writeText
  | "clipboard", "write" => some f.write
  | "window", "ClipboardItem" => some f.item
  | "HTMLCanvasElement.prototype", "toBlob" => some f.toBlob
  | _, _ => none

structure ArraySortObservation where
  property : String
  keys : List (List Nat)
  order : List Nat
  deriving Lean.FromJson

/-- Observations of one browser deployment. The two model runs start with the same inputs. -/
structure Deployment where
  random : Array RandomDraw := #[]
  now : Array Nat := #[]
  clipboard : Option ClipboardFeatures := none
  workerType : Option String := none
  navigator : Option NavigatorData := none
  arraySorts : Array ArraySortObservation := #[]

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

private def parseDraw (json : Json) : Except String RandomDraw := do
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

def Deployment.ofJson (json : Json) : Except String Deployment := do
  let random ← (← (← json.getObjVal? "random").getArr?).mapM parseDraw
  let mut seen : Std.HashMap UInt64 String := {}
  for draw in random do
    if let some previous := seen[draw.bits]? then
      unless previous == draw.radix36 do throw "different radix-36 spellings for identical Math.random bits"
    seen := seen.insert draw.bits draw.radix36
  let platform ← (← json.getObjVal? "platform").getStr?
  let userAgent ← (← json.getObjVal? "userAgent").getStr?
  let now ← match json.getObjVal? "now" with
    | .ok value => do
      let times ← (← value.getArr?).mapM Json.getNat?
      unless times.all (· ≤ 8640000000000000) do throw "Date.now outside the supported ECMAScript date range"
      pure times
    | .error _ => pure #[]
  let clipboard ← match json.getObjVal? "clipboard" with
    | .ok value => some <$> Lean.fromJson? value
    | .error _ => pure none
  let workerType ← match json.getObjVal? "workerType" with
    | .ok value => do
      let name ← value.getStr?
      unless ["undefined", "object", "boolean", "number", "bigint", "string", "symbol", "function"].contains name do
        throw "invalid typeof Worker observation"
      pure (some name)
    | .error _ => pure none
  let arraySorts ← match json.getObjVal? "arraySorts" with
    | .ok value => Lean.fromJson? value
    | .error _ => pure #[]
  return { random, now, clipboard, workerType, arraySorts, navigator := some { platform, userAgent } }

def Deployment.parse (input : String) : Except String Deployment :=
  Json.parse input >>= Deployment.ofJson

end EditorInit

end

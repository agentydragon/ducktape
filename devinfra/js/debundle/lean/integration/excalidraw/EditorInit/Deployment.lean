module

public import EsmSplit.CoreJS.Runtime.Web.Window.Environment
public import Lean.Data.Json

public section

open Lean (Json)
open CoreJS

namespace EditorInit

structure RandomDraw where
  bits : UInt64
  radix36 : String

structure ArraySortObservation where
  property : String
  keys : List (List Nat)
  order : List Nat
  deriving Lean.FromJson

/-- The Chromium fixture checks these observations before importing the entry. -/
def editorWindow : WindowEnvironment :=
  { topWindow := some "window", devicePixelRatioBits := some 0x3ff0000000000000, outsideEvent := true }

/-- Observations of one browser deployment. The two model runs start with the same inputs. -/
structure Deployment where
  random : Array RandomDraw := #[]
  now : Array Nat := #[]
  /-- Each storage area has its own observed starting contents. -/
  localStorage : Option (List (String × String)) := none
  sessionStorage : Option (List (String × String)) := none
  window : WindowEnvironment := editorWindow
  arraySorts : Array ArraySortObservation := #[]

def Deployment.hasStorageReplay (deployment : Deployment) : Bool :=
  deployment.localStorage.isSome || deployment.sessionStorage.isSome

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

def Deployment.parse (input : String) : Except String Deployment := do
  let json ← Json.parse input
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
    | .ok value =>
      pure (some {
        available := ← value.getObjValAs? Bool "available"
        readText := some (← value.getObjValAs? Bool "readText")
        writeText := some (← value.getObjValAs? Bool "writeText")
        write := some (← value.getObjValAs? Bool "write")
        item := some (← value.getObjValAs? Bool "item")
        toBlob := some (← value.getObjValAs? Bool "toBlob") })
    | .error _ => pure none
  let workerType ← match json.getObjVal? "workerType" with
    | .ok value => do
      let name ← value.getStr?
      let some tag := TypeofTag.ofText? name | throw "invalid typeof Worker observation"
      pure (some tag)
    | .error _ => pure none
  let arraySorts ← match json.getObjVal? "arraySorts" with
    | .ok value => Lean.fromJson? value
    | .error _ => pure #[]
  let storage (name : String) : Except String (Option (List (String × String))) := do
    match json.getObjVal? name with
    | .error _ => return none
    | .ok value =>
      let entries : List (String × String) ← (Lean.fromJson? value).mapError (s!"{name}: " ++ ·)
      let keys := entries.map Prod.fst
      unless keys.eraseDups.length == keys.length do throw s!"{name}: duplicate storage key"
      return some entries
  let localStorage ← storage "localStorage"
  let sessionStorage ← storage "sessionStorage"
  return { random, now, arraySorts, localStorage, sessionStorage, window := { editorWindow with clipboard, workerType, navigator := { platform := some platform, userAgent := some userAgent } } }

end EditorInit

end

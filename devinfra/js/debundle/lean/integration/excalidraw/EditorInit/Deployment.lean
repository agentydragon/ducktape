module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Math.Random
public import EsmSplit.CoreJS.Runtime.Web.Window.Environment
public import Lean.Data.Json

public section

open Lean (Json)
open CoreJS

namespace EditorInit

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
  window : WindowEnvironment := editorWindow
  arraySorts : Array ArraySortObservation := #[]

def Deployment.parse (input : String) : Except String Deployment := do
  let json ← Json.parse input
  let random ← RandomDraw.parseArray (← json.getObjVal? "random")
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
  return { random, now, arraySorts, window := { editorWindow with clipboard, workerType, navigator := { platform := some platform, userAgent := some userAgent } } }

end EditorInit

end

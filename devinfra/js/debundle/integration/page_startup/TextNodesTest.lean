module

import PageStartup.Page
import CoreJS.Machine.Basic

public section

open CoreJS

private def world := PageStartup.page "https://example.test" {}
private def document : Val := .host (.embedder "document")

private def roundTrip : M world (List Val) := do
  let call := Machine.call 100
  let method ← getProp call document (.str "createTextNode")
  let first ← call method document [.str ""]
  let second ← call method document [.str ""]
  let original ← getProp call first (.str "data")
  setProp call first (.str "data") (.num 123)
  let updated ← getProp call first (.str "data")
  let other ← getProp call second (.str "data")
  let same ← lift (strictEq first second world.hostObject)
  return [.bool same, original, updated, other]

private def wrongReceiver : M world Val := do
  let call := Machine.call 100
  let method ← getProp call document (.str "createTextNode")
  call method (.host (.embedder "window")) [.str "ignored"]

def main : IO Unit := do
  let initial := initialState world 1 []
  match roundTrip initial with
  | .ok actual _ =>
    unless actual == [.bool false, .str "", .str "123", .str ""] do
      throw (IO.userError "text node identity, data conversion, or data isolation differs")
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "text node round trip did not complete")
  match wrongReceiver initial with
  | .unknown _ _ => pure ()
  | _ => throw (IO.userError "createTextNode accepted an unsupported receiver")

end

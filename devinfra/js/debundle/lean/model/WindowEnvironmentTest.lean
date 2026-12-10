module

import EsmSplit.CoreJS.Runtime.Operators
import EsmSplit.CoreJS.Runtime.Web.Window.Environment

public section
open CoreJS

private def read (world : World) (ref : HostRef) : Option HostValue :=
  (world.hostRef ref world.init).map Prod.fst

def main : IO Unit := do
  let empty := ({} : WindowEnvironment).specialize World.probe
  unless (read empty (.binding "top")).isNone && (empty.globalTypeof "Worker" empty.init).isNone &&
      (empty.hostIn "navigator" "clipboard" empty.init).isNone &&
      (empty.hostGetValue "navigator" "platform" empty.init).isNone do
    throw (IO.userError "the empty window environment supplied a deployment observation")
  let base := { World.probe with
    hostIn := fun owner key s =>
      if owner == "window" && key == "testFeature" then some (true, s) else none
    hostInObject := (· == "window") }
  let features : ClipboardFeatures := { available := false, readText := some false, toBlob := some true }
  let env : WindowEnvironment := {
    topWindow := some "parentWindow"
    devicePixelRatioBits := some 0x4000000000000000
    navigator := { platform := some "test platform", userAgent := some "test agent" }
    workerType := some .undefined
    clipboard := some features }
  let frame := env.specialize base
  unless read frame (.binding "top") == some (.identity "parentWindow") &&
      read frame (.property "window" "top") == some (.identity "parentWindow") &&
      read frame (.binding "devicePixelRatio") == some (.number 0x4000000000000000) &&
      (read frame (.property "anotherObject" "top")).isNone &&
      (frame.hostIn "navigator" "clipboard" frame.init).map Prod.fst == some false &&
      (read frame (.property "navigator" "clipboard")).isNone &&
      !frame.hostInObject "clipboard" && (frame.hostIn "clipboard" "readText" frame.init).isNone &&
      (frame.hostIn "window" "testFeature" frame.init).map Prod.fst == some true do
    throw (IO.userError "window observations lost receiver, value, or fallback")
  unless ((strictEq (.host "window") (.host "parentWindow") frame.hostObject).toOption == some false) &&
      (empty.hostObject "window").isNone do
    throw (IO.userError "top-level and child window identity evidence was conflated")
  let some (.prim (.str platform), _) := frame.hostGetValue "navigator" "platform" frame.init |
    throw (IO.userError "missing navigator platform")
  let some (.ret (.str ty), _) := frame.globalTypeof "Worker" frame.init |
    throw (IO.userError "missing typeof Worker")
  unless platform == "test platform" && ty == "undefined" do throw (IO.userError "incorrect browser observations")

end

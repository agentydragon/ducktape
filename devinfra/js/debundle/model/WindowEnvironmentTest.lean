module

import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Runtime.Operators
import EsmSplit.CoreJS.Runtime.Web.Startup
import EsmSplit.CoreJS.Runtime.Web.Window.Bindings
import EsmSplit.CoreJS.Runtime.Web.Window.Environment

public section
open CoreJS

private def read (world : World) (ref : HostRef) : Option HostValue :=
  (world.hostRef ref world.init).map Prod.fst

def main : IO Unit := do
  let world := Startup.world {
    undefinedGlobals := ["missing"]
    readOnlyRefs := [(.binding "present", .undef)] }
  let s := { initialState world 1 [] with region := 1 }
  let call : Call world := Machine.call 10
  let direct := fun (bindings : Startup.Bindings) name =>
    bindings.read call ⟨[], .undef, none⟩ name
  let .unknown (.unansweredHostRef (.binding "missing")) _ := direct (.ambient []) "missing" s |
    throw (IO.userError "a typeof observation cannot establish absence")
  let .ok .undef _ := direct (.ambient []) "present" s |
    throw (IO.userError "lost explicit undefined from startup")
  let .throw (.error .reference _) _ := direct (.complete ⟨[], globalObject, .obj globalObject⟩) "missing" s |
    throw (IO.userError "complete record miss did not throw")
  let .ok cell t := newCell ⟨none, true⟩ s | throw (IO.userError "cell allocation failed")
  let .throw (.error .reference _) _ := direct (.ambient [("present", cell)]) "present" t |
    throw (IO.userError "host answer shadowed an uninitialized declaration")
  let .ok outer u := newCell ⟨some .undef, true⟩ t | throw (IO.userError "global cell allocation failed")
  let shadow : Env := ⟨[("Array", cell)], .undef, none⟩
  let globals := [("Array", outer)]
  let .throw (.error .reference _) _ := (Startup.Bindings.ambient globals).read call shadow "Array" u |
    throw (IO.userError "ambient lookup skipped an uninitialized local")
  let global : GlobalEnv := ⟨globals, globalObject, .obj globalObject⟩
  let typeOfName := fun name => (resolveGlobal shadow global name >>= typeofGlobal call name) u
  let .throw (.error .reference _) _ := typeOfName "Array" |
    throw (IO.userError "typeof skipped an uninitialized local")
  let .ok (.str "undefined") _ := typeOfName "trulyMissing" |
    throw (IO.userError "typeof did not recognize a missing name")
  let empty := ({} : WindowEnvironment).specialize World.probe
  unless (read empty (.binding "top")).isNone && (empty.globalTypeof "Worker" empty.init).isNone &&
      (empty.hostIn "navigator" "clipboard" empty.init).isNone &&
      (empty.hostGetValue "navigator" "platform" empty.init).isNone do
    throw (IO.userError "the empty window environment supplied a deployment observation")
  let base := { World.probe with
    hostIn := fun owner key s =>
      if owner == "window" && key == "testFeature" then some (true, s) else none
    hostInObject := (· == "window") }
  let probes : List WindowProbe := [⟨"window", "optional", false, "first"⟩, ⟨"window", "optional", false, "second"⟩,
    ⟨"window", "other", true, "third"⟩]
  for rows in [probes, probes.reverse] do
    let contract : WindowContract := { stable := {}, probes := rows }
    let .ok () := contract.validate | throw (IO.userError "matching probes conflicted")
    let w := contract.specialize base
    unless (w.hostIn "window" "optional" w.init).map Prod.fst == some false &&
        (w.hostIn "window" "other" w.init).map Prod.fst == some true &&
        (w.hostIn "document" "optional" w.init).isNone &&
        (read w (.property "window" "other")).isNone &&
        (w.hostIn "window" "testFeature" w.init).map Prod.fst == some true do
      throw (IO.userError "Window probe changed an unrelated operation")
    let conflict := { contract with probes := ⟨"window", "optional", true, "fourth"⟩ :: rows }
    let .error _ := conflict.validate | throw (IO.userError "contradictory Window probes accepted")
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

module

import CoreJS.Machine.Basic
import CoreJS.Runtime.Operators
import CoreJS.Runtime.Web.Startup
import CoreJS.Runtime.Web.Window.Bindings
import CoreJS.Runtime.Web.Window.Environment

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
  let empty := ({} : WindowEnvironment).startupWorld World.probe
  unless (read empty (.binding "top")).isNone &&
      (empty.hostIn (.embedder "navigator") "clipboard" empty.init).isNone &&
      (empty.hostGetValue (.embedder "navigator") "platform" empty.init).isNone do
    throw (IO.userError "the empty window environment supplied a deployment observation")
  let base := { World.probe with
    hostIn := fun owner key s =>
      if owner == (.embedder "window") && key == "testFeature" then some (true, s) else none
    hostInObject := (· == (.embedder "window")) }
  let features : ClipboardFeatures := { available := false, readText := some false, toBlob := some true }
  let env : WindowEnvironment := {
    topWindow := some "parentWindow"
    devicePixelRatioBits := some 0x4000000000000000
    navigator := { platform := some "test platform", userAgent := some "test agent" }
    clipboard := some features }
  let frame := env.startupWorld base
  unless read frame (.binding "top") == some (.identity (.embedder "parentWindow")) &&
      read frame (.property (.embedder "window") "top") == some (.identity (.embedder "parentWindow")) &&
      read frame (.binding "devicePixelRatio") == some (.number 0x4000000000000000) &&
      (read frame (.property (.embedder "anotherObject") "top")).isNone &&
      (frame.hostIn (.embedder "navigator") "clipboard" frame.init).map Prod.fst == some false &&
      (read frame (.property (.embedder "navigator") "clipboard")).isNone &&
      !frame.hostInObject (.embedder "clipboard") && (frame.hostIn (.embedder "clipboard") "readText" frame.init).isNone &&
      (frame.hostIn (.embedder "window") "testFeature" frame.init).map Prod.fst == some true do
    throw (IO.userError "window observations lost receiver, value, or fallback")
  unless ((strictEq (.host (.embedder "window")) (.host (.embedder "parentWindow")) frame.hostObject).toOption == some false) &&
      (empty.hostObject (.embedder "window")).isNone do
    throw (IO.userError "top-level and child window identity evidence was conflated")
  let some (.prim (.str platform), _) := frame.hostGetValue (.embedder "navigator") "platform" frame.init |
    throw (IO.userError "missing navigator platform")
  unless platform == "test platform" do throw (IO.userError "incorrect browser observations")
  let rootConfig : Startup.Config := { root := some ⟨"element-id", .embedder "element-host"⟩ }
  let lookup := fun id => Startup.start rootConfig
    (.host (.embedder WebName.documentGetElementById) (.host (.embedder "document"))
      [.prim (.str id)] false) {}
  let some found := lookup "element-id" |
    throw (IO.userError "root DOM id was not recognized")
  let .done (.host (.embedder "element-host")) := found.request |
    throw (IO.userError "root lookup did not return its host identity")
  let some unmatched := lookup "element-host" |
    throw (IO.userError "root host identity was mistaken for its DOM id")
  unless unmatched.request matches .unknown _ do
    throw (IO.userError "root host identity was mistaken for its DOM id")

end

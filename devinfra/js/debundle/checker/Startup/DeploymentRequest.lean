module

public import Checker.Startup.Deployment
public import Checker.Startup.NodeVm
import CoreJS.HostContract.Profile
import CoreJS.Runtime.ECMAScript.Function.NativeSource

public section

namespace Debundle.Checker

open Lean (Json)

/-- A deployment chooses both the reference world and how to lower ambient
names. The default and Window retain open-world binding observations. -/
inductive Deployment where
  | reference (errorRealm : Option CoreJS.ErrorRealmSnapshot) (allowCompilation : Bool) (freshGlobals absentGlobals : List String)
  | standalone
  | nodeNativeSource (observations : NodeObservations)
  | nodeVm (observations : NodeObservations)
  | window (configured : WindowDeployment)

private def header (name : String) : List (String × Json) :=
  [("version", Lean.toJson Deployment.version), ("profile", .str name)]

def standaloneJson : Json :=
  Json.mkObj (header CoreJS.HostProfile.standaloneECMAScript.label)

private def nodeSourceFields : List (String × Json) :=
  [("node", .str "22.23.5"),
   ("callee", .str (toString CoreJS.IntrinsicName.functionPrototypeToString)),
   ("receiver", .str (toString CoreJS.NativeSource.Receiver.hasOwnProperty.identity)),
   ("source", .str CoreJS.NativeSource.Receiver.hasOwnProperty.source)]

/-- Only the isolated VM accepts additional callable observations. WeakMap
keeps its existing tagLookup and weakMapToString records. -/
private def vmCallables : List (String × CoreJS.NativeSource.Receiver) :=
  [("create", .create), ("map", .map), ("set", .set)]

private def optionalNodeSources (isolated : Bool) : List (String × CoreJS.NativeSource.Receiver) :=
  [("weakMapSource", .weakMap)] ++
    (if isolated then (("object", .object) :: ("defineProperty", .defineProperty) :: vmCallables).map
      fun (key, r) => (key ++ "Source", r) else [])

private def optionalNodeTags (isolated : Bool) : List (String × CoreJS.NativeSource.Receiver) :=
  ("defineProperty", .defineProperty) :: (if isolated then vmCallables else [])

/-- Optional observations apply only within the selected Node realm. -/
def nodeJson (observations : NodeObservations) (isolated : Bool) : Json :=
  let fields := if isolated then
      header "node_isolated_vm" ++
        ("codeGeneration", Json.mkObj [("strings", .bool true)]) :: nodeSourceFields
    else header "node_native_source" ++ nodeSourceFields
  let fields := (optionalNodeSources isolated).foldl (fun fields (key, receiver) =>
    if observations.extraSources.contains receiver then
      let observation := Json.mkObj [("callee", .str (toString CoreJS.IntrinsicName.functionPrototypeToString)),
        ("receiver", .str (toString receiver.identity)), ("arguments", .arr #[]), ("source", .str receiver.source)]
      (key, observation) :: fields
    else fields) fields
  let lookup := fun (receiver : CoreJS.HostIdentity) (key : String) (own : Bool) =>
    [("receiver", Json.str (toString receiver)), ("key", .str key),
     ("prototype", .str (toString CoreJS.Function.prototypeHandle)), ("own", .bool own)]
  let fields := if observations.weakMapTag then
      let tag := lookup CoreJS.CollectionKind.weakMap.identity CoreJS.WellKnownSymbol.toStringTag.description false
      ("tagLookup", Json.mkObj tag) :: fields
    else fields
  let fields := (optionalNodeTags isolated).foldl (fun fields (key, receiver) =>
    if let some method := observations.tags.lookup receiver then
      let tag := lookup receiver.identity CoreJS.WellKnownSymbol.toStringTag.description method.own
      let tag := if method.ordinaryCallable then ("ordinaryCallable", Json.bool true) :: tag else tag
      (key ++ "Tag", Json.mkObj tag) :: fields
    else fields) fields
  let fields := if observations.inheritedCall then
      let method := lookup CoreJS.Object.prototypeToStringHandle "call" false
      ("inheritedCall", Json.mkObj (("value", .str (toString CoreJS.IntrinsicName.functionCall)) :: method)) :: fields
    else fields
  let fields := if observations.weakMapToString then
      let call := Json.mkObj [("callee", .str (toString CoreJS.Object.prototypeToStringHandle)),
        ("receiver", .str (toString CoreJS.CollectionKind.weakMap.identity)), ("arguments", .arr #[]),
        ("result", .str "[object Function]")]
      ("weakMapToString", call) :: fields
    else fields
  Json.mkObj fields

/-- Window has optional typed observations. The other profiles must equal
their canonical records, including all nested observations. -/
def Deployment.parse (json : Json) : Except String Deployment := do
  let name ← Deployment.profileName json
  if name == "window" then return .window (← WindowDeployment.parse json)
  if name == "node_native_source" || name == "node_isolated_vm" then
    let methodTag (key : String) : Option MethodTag := do
      let tag ← (json.getObjVal? key).toOption
      let own ← (tag.getObjValAs? Bool "own").toOption
      return { own, ordinaryCallable := (tag.getObjValAs? Bool "ordinaryCallable").toOption.getD false : MethodTag }
    let isolated := name == "node_isolated_vm"
    let observations : NodeObservations := {
      weakMapTag := (json.getObjVal? "tagLookup").isOk
      tags := (optionalNodeTags isolated).filterMap fun (key, receiver) =>
        (methodTag (key ++ "Tag")).map (receiver, ·)
      inheritedCall := (json.getObjVal? "inheritedCall").isOk
      weakMapToString := (json.getObjVal? "weakMapToString").isOk
      extraSources := (optionalNodeSources isolated).filterMap fun (key, receiver) =>
        if (json.getObjVal? key).isOk then some receiver else none }
    if observations.weakMapToString && !observations.weakMapTag then
      throw "weakMapToString requires the constructor's tagLookup observation"
    if isolated then
      unless json == nodeJson observations true do
        throw "node_isolated_vm requires exact Node observations and codeGeneration.strings set to true"
      return .nodeVm observations
    unless json == nodeJson observations false do
      throw "node_native_source requires the exact pinned Node source and prototype observations"
    return .nodeNativeSource observations
  unless name == CoreJS.HostProfile.standaloneECMAScript.label do
    throw s!"unsupported deployment.profile {repr name} (expected window, node_native_source, node_isolated_vm or standalone_ecmascript)"
  unless json == standaloneJson do
    throw "standalone_ecmascript requires exactly version 1 and profile"
  return .standalone

end Debundle.Checker

end

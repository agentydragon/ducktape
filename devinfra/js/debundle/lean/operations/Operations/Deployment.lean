module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Date.Now
public import EsmSplit.CoreJS.Runtime.ECMAScript.Math.Random
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.Runtime.Web.DOM
public import EsmSplit.CoreJS.Runtime.Web.Window.Environment
public import EsmSplit.CoreJS.Runtime.Web.Window.Premises
public import Lean.Data.Json

public section

namespace EsmSplit.Approaches.Operations

open CoreJS Lean

/-- Stable inputs for one modeled Window. The JSON also identifies the inputs in
the CLI verdict. The equivalence checker takes its own explicit host promises. -/
structure WindowDeployment where
  window : WindowEnvironment
  dom : DOM.Features
  random : Array RandomDraw := #[]
  now : Array Nat := #[]
  json : Json

private def checkFields (path : String) (fields : List String) (json : Json) : Except String Unit := do
  let obj ← json.getObj?.mapError fun error => s!"{path}: {error}"
  for (key, _) in obj.toList do
    unless fields.contains key do throw s!"unknown deployment field {path}.{key}"

private def optionalField (path : String) (json : Json) (key : String)
    (decode : Json → Except String α) : Except String (Option α) :=
  match json.getObjVal? key with
  | .ok value => (some <$> decode value).mapError fun error => s!"{path}.{key}: {error}"
  | .error _ => pure none

private def parseNavigator (json : Json) : Except String NavigatorData := do
  checkFields "navigator" ["platform", "userAgent"] json
  return {
    platform := ← optionalField "navigator" json "platform" Json.getStr?
    userAgent := ← optionalField "navigator" json "userAgent" Json.getStr? }

private def parsePresence (json : Json) : Except String (List (String × Bool)) := do
  let members ← json.getObj?
  members.toList.mapM fun (name, value) => do
    let present ← value.getBool?.mapError fun error => s!"{name}: {error}"
    return (name, present)

private def parseWindowPresence (json : Json) : Except String (List (String × Bool)) := do
  let members ← parsePresence json
  for (name, present) in members do
    let known := (HostPremises.windowStartup.refs.lookup (.property "window" name)).isSome
    if known && !present then throw s!"{name}: present in the Window profile"
  return members

private def parseClipboard (json : Json) : Except String ClipboardFeatures := do
  if let .ok available := json.getBool? then
    return { available }
  let path := "features.clipboard"
  checkFields path ["available", "readText", "writeText", "write", "item", "toBlob"] json
  let available ← json.getObjValAs? Bool "available"
  let readText ← optionalField path json "readText" Json.getBool?
  let writeText ← optionalField path json "writeText" Json.getBool?
  let write ← optionalField path json "write" Json.getBool?
  if !available && [readText, writeText, write].contains (some true) then
    throw "clipboard methods cannot be present when navigator.clipboard is absent"
  return {
    available, readText, writeText, write
    item := ← optionalField path json "item" Json.getBool?
    toBlob := ← optionalField path json "toBlob" Json.getBool? }

private def parseFeatures (json : Json) : Except String WindowEnvironment := do
  checkFields "features" ["workerType", "clipboard", "topLevel", "windowPresence", "openFilePicker", "outsideEvent"] json
  let workerType ← optionalField "features" json "workerType" fun value => do
    let text ← value.getStr?
    let some tag := TypeofTag.ofText? text | throw s!"invalid ECMAScript typeof result {repr text}"
    pure tag
  let clipboard ← optionalField "features" json "clipboard" parseClipboard
  let topLevel ← optionalField "features" json "topLevel" Json.getBool?
  let openFilePicker ← optionalField "features" json "openFilePicker" Json.getBool?
  let outsideEvent ← optionalField "features" json "outsideEvent" Json.getBool?
  let presence ← optionalField "features" json "windowPresence" parseWindowPresence
  if topLevel.isSome && (presence.getD []).lookup "top" == some false then
    throw "features.windowPresence.top: present when features.topLevel is specified"
  if let (some picker, some present) := (openFilePicker, (presence.getD []).lookup "showOpenFilePicker") then
    unless picker == present do
      throw "features.windowPresence.showOpenFilePicker: conflicts with features.openFilePicker"
  return {
    workerType := workerType
    clipboard
    topWindow := topLevel.map fun isTopLevel => if isTopLevel then "window" else "top window"
    windowPresence := presence.getD []
    openFilePicker := openFilePicker
    outsideEvent := outsideEvent.getD false }

private def parseExpandos (features : DOM.Features) (json : Json) : Except String (List (String × List String)) := do
  checkFields "dom.expandos" ["document", "elements"] json
  let parseKeys (owner : String) (value : Json) : Except String (List String) := do
    let keys ← (← value.getArr?).toList.mapM Json.getStr?
    for key in keys do
      let ref := HostRef.property owner key
      let modeled := DOM.read { features with document := [] } {} ref
      if (HostPremises.windowStartup.refs.lookup ref).isSome || modeled.isSome ||
          (objectPrototype.props.lookup (.str key)).isSome ||
          (owner == "document" && features.document.lookup key == some true) ||
          (features.isDocumentElement owner && features.nativeReplaceChildren && key == "replaceChildren") then
        throw s!"{owner}.{key} conflicts with a known present property"
    return keys.eraseDups
  let document ← optionalField "dom.expandos" json "document" (parseKeys "document")
  let elements ← optionalField "dom.expandos" json "elements" fun value => do
    let entries ← value.getObj?
    entries.toList.mapM fun (id, keys) => do
      unless features.documentElementIds.contains id do
        throw s!"element {repr id} must be declared in documentElementIds"
      let owner := DOM.documentElementIdentity id
      return (owner, ← parseKeys owner keys)
  return document.toList.map ("document", ·) ++ elements.getD []

private def parseDom (window : WindowEnvironment) (documentElementIds : List String) (json : Json) :
    Except String DOM.Features := do
  checkFields "dom" ["windowInterfaces", "documentPresence", "inlineStylePresence", "nativeReplaceChildren", "expandos"] json
  let interfaces ← optionalField "dom" json "windowInterfaces" fun value => do
    (← value.getArr?).toList.mapM Json.getStr?
  let interfaces := interfaces.getD []
  for name in interfaces do
    if window.windowPresence.lookup name == some false then
      throw s!"dom.windowInterfaces: {name} conflicts with features.windowPresence"
    if HostPremises.windowStartup.typeofIdentities.lookup name == some .object then
      throw s!"dom.windowInterfaces: {name} is an object in the Window profile"
  let document ← optionalField "dom" json "documentPresence" parsePresence
  let inlineStyle ← optionalField "dom" json "inlineStylePresence" parsePresence
  let nativeReplaceChildren ← optionalField "dom" json "nativeReplaceChildren" Json.getBool?
  let features : DOM.Features := {
    window := interfaces.eraseDups.map fun name => (name, .interfaceObject)
    document := document.getD []
    inlineStyle := inlineStyle.getD []
    nativeReplaceChildren := nativeReplaceChildren.getD false
    documentElementIds }
  let expandos ← optionalField "dom" json "expandos" (parseExpandos features)
  return { features with expandoKeys := expandos.getD [] }

def WindowDeployment.parse (json : Json) : Except String WindowDeployment := do
  checkFields "deployment" ["version", "profile", "origin", "devicePixelRatio", "navigator", "features", "dom", "documentElementIds", "random", "now"] json
  let version ← (json.getObjValAs? Nat "version").mapError fun error => s!"deployment.version: {error}"
  unless version == 1 do throw s!"unsupported deployment.version {version}; expected 1"
  let profile ← (json.getObjValAs? String "profile").mapError fun error => s!"deployment.profile: {error}"
  unless profile == "window" do throw s!"unsupported deployment.profile {repr profile}; expected window"
  let origin ← optionalField "deployment" json "origin" Json.getStr?
  let devicePixelRatioBits ← optionalField "deployment" json "devicePixelRatio" fun value => do
    let ratio := (← value.getNum?).toFloat
    unless ratio > 0 && !ratio.isInf do throw "expected a positive finite number"
    return ratio.toBits
  let navigator ← optionalField "deployment" json "navigator" parseNavigator
  let features ← optionalField "deployment" json "features" parseFeatures
  let window := { features.getD {} with origin, devicePixelRatioBits, navigator := navigator.getD {} }
  let documentElementIds ← optionalField "deployment" json "documentElementIds" fun value => do
    let ids ← (← value.getArr?).toList.mapM Json.getStr?
    if ids.any String.isEmpty then throw "expected nonempty element IDs"
    return ids.eraseDups
  let documentElementIds := documentElementIds.getD []
  let dom ← optionalField "deployment" json "dom" (parseDom window documentElementIds)
  let random ← optionalField "deployment" json "random" RandomDraw.parseArray
  let now ← optionalField "deployment" json "now" DateNow.parse
  return {
    json
    random := random.getD #[]
    now := now.getD #[]
    dom := dom.getD { documentElementIds }
    window }

/-- The Window profile supplies the standard modeled startup identities. Values
for optional observations come from the deployment. -/
def WindowDeployment.world (deployment : WindowDeployment) (base : World) : World :=
  let window := { base with
    hostObject := fun name => (base.hostObject name).orElse fun _ =>
      if name == "window" || name == "document" then some { identity := name } else none }
  deployment.window.specialize (HostPremises.windowStartup.specialize window)

end EsmSplit.Approaches.Operations

end

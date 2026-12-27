module

import CoreJS.Modules.ProgramLink
public import CoreJS.Runtime.Web.Startup
public import CoreJS.Runtime.Web.Window.Bindings
public import CoreJS.Runtime.Web.Window.Environment
public import CoreJS.Runtime.Web.Window.Premises
import Checker.Spec.Fields
public import Lean.Data.Json

public section

open Debundle.Request

namespace Debundle.Checker

open CoreJS Lean
open RequestFields (optionalField)

private def checkFields := RequestFields.checkFields "deployment"

structure NumberFormatting where
  bits : UInt64
  radix : Nat
  text : String

abbrev ArraySortObservation := CoreJS.ArraySortObservation

/-- Captures and consumption belong to the deployment, not to the ECMAScript realm. -/
structure StartupReplay where
  random : Array UInt64 := #[]
  numberFormatting : Array NumberFormatting := #[]
  now : Array Nat := #[]
  /-- `none` selects the deterministic profile; `some #[]` records an empty
  replay tape and refuses if execution requests an observation. -/
  arraySorts : Option (Array ArraySortObservation) := none
  numericTupleSort : Bool := false

structure StartupReplay.State where
  randomConsumed : Nat := 0
  nowConsumed : Nat := 0
  arraySortsConsumed : Nat := 0

def StartupReplay.format? (tape : StartupReplay) (bits : UInt64) (radix : Nat) : Option String :=
  (tape.numberFormatting.find? fun row => row.bits == bits && row.radix == radix).map (·.text)

def StartupReplay.services (tape : StartupReplay) : ECMAScriptStartup.Services StartupReplay.State where
  initial := {}
  entropy := fun s =>
    tape.random[s.randomConsumed]?.map fun bits => (Float.ofBits bits, {s with randomConsumed := s.randomConsumed + 1})
  clock := fun s =>
    tape.now[s.nowConsumed]?.map fun ms => (Float.ofNat ms, {s with nowConsumed := s.nowConsumed + 1})
  formatNumber := fun n radix => (tape.format? n.toBits radix).map JSString.text
  sortPlan := fun s =>
    match tape.arraySorts with
    | none => ((if tape.numericTupleSort then .numericTuples else .distinctStringRecords), s)
    | some samples =>
      match samples[s.arraySortsConsumed]? with
      | some sample =>
        (.permutation sample, {s with arraySortsConsumed := s.arraySortsConsumed + 1})
      | none => (.replayExhausted, s)

def StartupReplay.checkConsumed (tape : StartupReplay) (s : StartupReplay.State) : Except String Unit := do
  unless s.nowConsumed == tape.now.size do throw "unused Date.now deployment inputs"
  unless s.arraySortsConsumed == (tape.arraySorts.map Array.size).getD 0 do
    throw "unused Array.sort deployment inputs"
  unless s.randomConsumed == tape.random.size do throw "unused Math.random deployment inputs"

abbrev ReplayWindowState := Startup.RealmState StartupReplay.State

/-- Stable inputs for one modeled Window. The JSON also identifies the inputs in
the CLI verdict. The equivalence checker takes its own explicit host promises. -/
structure WindowDeployment where
  window : WindowEnvironment
  startup : Startup.Config
  replay : StartupReplay := {}
  checkStartup : Bool
  json : Json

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

private def parseProfilePresence (owner : String) (json : Json) : Except String (List (String × Bool)) := do
  let members ← parsePresence json
  for (name, present) in members do
    let known := (HostPremises.windowStartup.refs.lookup (.property (.embedder owner) name)).any (· != .undef)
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

private def parseStringCompilation (json : Json) : Except String Startup.StringCompilation := do
  match ← json.getStr? with
  | "allowed" => pure .allowed
  | "blocked" => pure .blocked
  | other => throw s!"expected \"allowed\" or \"blocked\", got {repr other}"

private def parseFeatures (json : Json) : Except String WindowEnvironment := do
  checkFields "features" ["clipboard", "topLevel", "windowPresence", "openFilePicker", "outsideEvent",
    "stringCompilation"] json
  let clipboard ← optionalField "features" json "clipboard" parseClipboard
  let topLevel ← optionalField "features" json "topLevel" Json.getBool?
  let openFilePicker ← optionalField "features" json "openFilePicker" Json.getBool?
  let outsideEvent ← optionalField "features" json "outsideEvent" Json.getBool?
  let presence ← optionalField "features" json "windowPresence" (parseProfilePresence "window")
  if topLevel.isSome && (presence.getD []).lookup "top" == some false then
    throw "features.windowPresence.top: present when features.topLevel is specified"
  if let (some picker, some present) := (openFilePicker, (presence.getD []).lookup "showOpenFilePicker") then
    unless picker == present do
      throw "features.windowPresence.showOpenFilePicker: conflicts with features.openFilePicker"
  if let (some item, some present) := (clipboard.bind (·.item), (presence.getD []).lookup "ClipboardItem") then
    unless item == present do
      throw "features.windowPresence.ClipboardItem: conflicts with features.clipboard.item"
  return {
    clipboard
    topWindow := topLevel.map fun isTopLevel => if isTopLevel then "window" else "top window"
    windowPresence := presence.getD []
    openFilePicker := openFilePicker
    outsideEvent := outsideEvent.getD false }

private def parseDom (window : WindowEnvironment) (json : Json) : Except String DOM.Features := do
  checkFields "dom" ["windowInterfaces", "documentPresence", "inlineStylePresence", "nativeReplaceChildren"] json
  let interfaces ← optionalField "dom" json "windowInterfaces" fun value => do
    (← value.getArr?).toList.mapM Json.getStr?
  let interfaces := interfaces.getD []
  let features := window.startupWorld World.probe
  for name in interfaces do
    if let some (false, _) := features.hostIn (.embedder "window") name features.init then
      throw s!"dom.windowInterfaces: {name} conflicts with features.windowPresence or a feature probe"
    if let some tag := window.premises.typeofBindings.lookup name then
      unless tag == .function do
        throw s!"dom.windowInterfaces: {name} conflicts with the declared global type"
    if HostPremises.windowStartup.typeofIdentities.lookup (.embedder name) == some .object then
      throw s!"dom.windowInterfaces: {name} is an object in the Window profile"
  let document ← optionalField "dom" json "documentPresence" (parseProfilePresence "document")
  let inlineStyle ← optionalField "dom" json "inlineStylePresence" parsePresence
  let nativeReplaceChildren ← optionalField "dom" json "nativeReplaceChildren" Json.getBool?
  return {
    window := interfaces.eraseDups.map fun name => (name, .interfaceObject)
    document := document.getD []
    inlineStyle := inlineStyle.getD []
    nativeReplaceChildren := nativeReplaceChildren.getD false }

private def parseBits (s : String) : Except String UInt64 := do
  unless s.length == 16 do throw "expected 16 hexadecimal digits for a binary64 value"
  s.toList.foldlM (fun bits c => do
    let digit ←
      if '0' ≤ c && c ≤ '9' then pure (c.toNat - '0'.toNat)
      else if 'a' ≤ c && c ≤ 'f' then pure (c.toNat - 'a'.toNat + 10)
      else throw "invalid hexadecimal digit in a binary64 value"
    return (bits <<< 4) + UInt64.ofNat digit) 0

def parseRandomDraws (json : Json) : Except String (Array UInt64) := do
  (← json.getArr?).mapM fun value => do
    let bits ← parseBits (← value.getStr?)
    -- Binary64 encodings with the sign bit clear are ordered by value.
    unless bits < 0x3ff0000000000000 do throw "a Math.random sample must be in [0, 1)"
    return bits

private def parseNumberFormatting (json : Json) : Except String (Array NumberFormatting) := do
  let mut rows := #[]
  for row in ← json.getArr? do
    checkFields "startup.numberFormatting[]" ["bits", "radix", "text"] row
    let bits ← parseBits (← row.getObjValAs? String "bits")
    let radix ← row.getObjValAs? Nat "radix"
    unless 2 ≤ radix && radix ≤ 36 do throw "Number.toString radix must be between 2 and 36"
    let text ← row.getObjValAs? String "text"
    unless !text.isEmpty do throw "Number.toString spelling must not be empty"
    if let some previous := rows.find? (fun (r : NumberFormatting) => r.bits == bits && r.radix == radix) then
      unless previous.text == text do throw "different Number.toString spellings for identical bits and radix"
    else rows := rows.push ⟨bits, radix, text⟩
  return rows

def parseStartupTimes (json : Json) : Except String (Array Nat) := do
  let times ← (← json.getArr?).mapM Json.getNat?
  unless times.all (· ≤ 8640000000000000) do throw "Date.now outside the supported ECMAScript date range"
  return times

private def parseArraySorts (json : Json) : Except String (Array ArraySortObservation) := do
  let mut rows : Array ArraySortObservation := #[]
  for row in ← json.getArr? do
    checkFields s!"startup.arraySorts[{rows.size}]" ["property", "keys", "order"] row
    let property ← row.getObjValAs? String "property"
    let keys ← row.getObjValAs? (List (List Nat)) "keys"
    let order ← row.getObjValAs? (List Nat) "order"
    rows := rows.push ⟨property, keys, order⟩
  return rows

private def replayFields := ["random", "now", "numberFormatting", "arraySorts", "numericTupleSort"]

private def parseReplayFields (json : Json) : Except String StartupReplay := do
  let path := "startup"
  let random ← optionalField path json "random" parseRandomDraws
  let now ← optionalField path json "now" parseStartupTimes
  let numberFormatting ← optionalField path json "numberFormatting" parseNumberFormatting
  let arraySorts ← optionalField path json "arraySorts" parseArraySorts
  let numericTupleSort ← optionalField path json "numericTupleSort" Json.getBool?
  return {
    random := random.getD #[]
    now := now.getD #[]
    numberFormatting := numberFormatting.getD #[]
    arraySorts := arraySorts
    numericTupleSort := numericTupleSort.getD false }

def StartupReplay.parse (json : Json) : Except String StartupReplay := do
  checkFields "startup" replayFields json
  parseReplayFields json

private def stringList (json : Json) : Except String (List String) := do
  (← json.getArr?).toList.mapM Json.getStr?

private def parseExpandos (root : Option String) (json : Json) : Except String (List Startup.Expando) := do
  let mut expandos : List Startup.Expando := []
  for item in ← json.getArr? do
    checkFields "startup.expandos[]" ["owner", "key", "kind"] item
    let owner ← item.getObjValAs? String "owner"
    unless owner == "window" || owner == "document" || (owner == "root" && root.isSome) do
      throw "an expando owner must be the Window, the document or the declared root"
    let key ← item.getObjValAs? String "key"
    unless key.startsWith "_" && key != "__proto__" do
      throw "expected an application expando key beginning with _"
    if expandos.any (fun e => e.owner == owner && e.key == key) then
      throw s!"duplicate expando {owner}.{key}"
    let kind ← item.getObjValAs? String "kind"
    let kind : Startup.ExpandoKind ← match kind with
      | "primitive" => pure .primitive
      | "handle" => pure .handle
      | _ => throw "unknown expando kind; expected primitive or handle"
    expandos := ⟨owner, key, kind⟩ :: expandos
  return expandos.reverse

private def parseStartup (window : WindowEnvironment) (dom : DOM.Features) (json : Json) :
    Except String (Startup.Config × StartupReplay) := do
  let path := "startup"
  checkFields path (replayFields ++ ["rootId", "windowStrings", "windowUndefined", "undefinedGlobals",
    "expandos", "errorRealm", "recordListenerArguments"]) json
  let root ← optionalField path json "rootId" Json.getStr?
  let errorRealm ← optionalField path json "errorRealm" fun value => do
    let name ← value.getStr?
    unless name == "chromium" do throw "expected chromium"
    pure ErrorRealmSnapshot.chromium
  let windowStrings ← optionalField path json "windowStrings" fun value => do
    (← value.getObj?).toList.mapM fun (key, value) => do
      return (("window", key), Primitive.str (← value.getStr?))
  -- A negative 'in' rules out inherited values too. An undefined read
  -- alone is consistent with either presence or absence.
  let features := window.startupWorld World.probe
  for ((owner, key), _) in windowStrings.getD [] do
    if let some (false, _) := features.hostIn (.embedder owner) key features.init then
      throw s!"startup.windowStrings: {key} is absent from Window"
  let windowUndefined ← optionalField path json "windowUndefined" stringList
  -- The direct host reference would otherwise mask the string value.
  for key in windowUndefined.getD [] do
    if ((windowStrings.getD []).lookup ("window", key)).isSome then
      throw s!"startup.windowUndefined: {key} also has a value in startup.windowStrings"
  let undefinedGlobals ← optionalField path json "undefinedGlobals" stringList
  let expandos ← optionalField path json "expandos" (parseExpandos root)
  let recordListenerArguments ← optionalField path json "recordListenerArguments" Json.getBool?
  let replay ← parseReplayFields json
  return ({
    dom, errorRealm, root := root.map fun domId =>
      ({ domId, hostIdentity := .embedder "root" } : Startup.RootElement)
    readOnlyRefs := (windowUndefined.getD []).map fun key => (.property (.embedder "window") key, .undef)
    readOnlyValues := windowStrings.getD [], undefinedGlobals := undefinedGlobals.getD []
    expandos := expandos.getD []
    recordListenerArguments := recordListenerArguments.getD false }, replay)

/-- The Window profile supplies the standard modeled startup identities. Values
for optional observations come from the deployment. -/
@[expose] def WindowDeployment.world (deployment : WindowDeployment) : World :=
  deployment.window.startupWorld (HostPremises.windowStartup.startupWorld (Startup.worldWith deployment.startup deployment.replay.services))

/-- Compare the promised observations with the Window before applying them.
An incompatible initial answer refutes a promise. Agreement or missing evidence
leaves the entry observation as an explicit assumption. -/
def WindowDeployment.checkPromises (deployment : WindowDeployment) (facts : HostPremises) :
    Except String Unit := do
  let w := deployment.world
  -- An expando already has its own storage. Do not overlay it with a
  -- second data slot initialized by the same observation.
  let expando := fun owner key => deployment.startup.expandos.any fun e => e.owner == owner && e.key == key
  for (ref, _) in facts.refs do
    match ref with
    | .property (.embedder owner) key =>
      if expando owner key then throw s!"host promise contradicts deployment: {owner}.{key} is an expando"
    | .binding name =>
      if expando "window" name then throw s!"host promise contradicts deployment: {name} is a Window expando"
    | .property .. | .importMeta _ => pure ()
  for (name, _) in facts.typeofBindings do
    if expando "window" name then throw s!"host promise contradicts deployment: typeof {name} reads a Window expando"
  for (name, tag) in facts.typeofBindings do
    let conflict := s!"host promise contradicts deployment: typeof {name}"
    if let some (.ret (.str actual), _) := w.globalTypeof name w.init then
      unless actual == JSString.text tag.text do throw conflict
    if let some (value, _) := w.hostRef (.binding name) w.init then
      if (value.typeof? w.hostTypeof).any (· != tag.text) then throw conflict
  for (identity, tag) in facts.typeofIdentities do
    if (w.hostTypeof identity).any (· != tag.text) then
      throw s!"host promise contradicts deployment: typeof host value {identity}"
  for (ref, expected) in facts.refs do
    if let some (answer, _) := w.observeRef ref w.init then
      let agrees := match answer with
        | .inl actual => actual == expected
        | .inr (.prim actual) => actual.val == expected.val
        | _ => false
      unless agrees do
        let key := match ref with
          | .binding name => name
          | .property owner key => toString owner ++ "." ++ key
          | .importMeta key => "import.meta." ++ key
        throw s!"host promise contradicts deployment: {key}"
    if let .binding name := ref then
      if let some (.ret (.str actual), _) := w.globalTypeof name w.init then
        if (expected.typeof? w.hostTypeof).any (fun tag => JSString.text tag != actual) then
          throw s!"host promise contradicts deployment: typeof {name}"
    if let .property owner key := ref then
      if expected != .undef && (w.hostIn owner key w.init).map Prod.fst == some false then
        throw s!"host promise contradicts deployment: {owner}.{key} is absent"

def Deployment.version : Nat := 1

def Deployment.profileName (json : Json) : Except String String :=
  (json.getObjValAs? String "profile").mapError fun error => s!"deployment.profile: {error}"

def WindowDeployment.parse (json : Json) : Except String WindowDeployment := do
  checkFields "deployment" ["version", "profile", "origin", "devicePixelRatio", "navigator", "features", "dom", "startup"] json
  let version ← (json.getObjValAs? Nat "version").mapError fun error => s!"deployment.version: {error}"
  unless version == Deployment.version do throw s!"unsupported deployment.version {version}; expected {Deployment.version}"
  let profile ← Deployment.profileName json
  unless profile == "window" do throw s!"unsupported deployment.profile {repr profile}; expected window"
  let origin ← optionalField "deployment" json "origin" Json.getStr?
  let devicePixelRatioBits ← optionalField "deployment" json "devicePixelRatio" fun value => do
    let ratio := (← value.getNum?).toFloat
    unless ratio > 0 && !ratio.isInf do throw "expected a positive finite number"
    return ratio.toBits
  let navigator ← optionalField "deployment" json "navigator" parseNavigator
  let features ← optionalField "deployment" json "features" parseFeatures
  let stringCompilation ← match json.getObjVal? "features" with
    | .ok features => optionalField "features" features "stringCompilation" parseStringCompilation
    | .error _ => pure none
  let window := { features.getD {} with origin, devicePixelRatioBits, navigator := navigator.getD {} }
  let dom ← optionalField "deployment" json "dom" (parseDom window)
  let dom := dom.getD {}
  let startup ← optionalField "deployment" json "startup" (parseStartup window dom)
  let (config, replay) := startup.getD ({dom}, {})
  let config := {config with stringCompilation}
  let deployment : WindowDeployment := {json, startup := config, replay, checkStartup := startup.isSome, window}
  -- Check the composed world: profile, feature and DOM answers can mask
  -- startup data even when the two startup maps are disjoint.
  -- A Window expando is also a global property: a fixed observation of the
  -- same name would not see a write.
  for e in config.expandos do
    if e.owner == "window" && ((window.windowPresence.lookup e.key).isSome ||
        config.undefinedGlobals.contains e.key || (config.readOnlyRefs.lookup (.property (.embedder "window") e.key)).isSome ||
        (config.readOnlyValues.lookup ("window", e.key)).isSome) then
      throw s!"startup.expandos: window.{e.key} is also a fixed Window observation"
  let w := deployment.world
  for (owner, path, probes) in [("window", "features.windowPresence", window.windowPresence),
      ("document", "dom.documentPresence", dom.document)] do
    for (name, present) in probes do
      unless w.allowsPropertyPresence owner name present do
        throw s!"{path}.{name}: conflicts with the deployed {owner} value"
  for (ref, expected) in config.readOnlyRefs do
    let .property _ key := ref | throw "expected a Window property"
    unless (w.hostRef ref w.init).map Prod.fst == some expected do
      throw s!"startup.windowUndefined: {key} conflicts with the deployed Window value"
  for ((owner, key), expected) in config.readOnlyValues do
    let observed := w.observeRef (.property (.embedder owner) key) w.init
    unless observed.any (fun
        | (.inr (.prim actual), _) => actual == expected
        | _ => false) do
      throw s!"startup.windowStrings: {key} conflicts with the deployed Window value"
  -- A typeof-only observation need not supply a direct read. But it cannot
  -- contradict a value already available in the initial Window world.
  let initial := initialState deployment.world 1 []
  -- An ambient binding probe has no budget to run JavaScript.
  let noCalls : Call deployment.world := fun _ _ _ => outOfFuel
  for name in config.undefinedGlobals do
    if let some tag := window.premises.typeofBindings.lookup name then
      unless tag == .undefined do
        throw s!"startup.undefinedGlobals: {name} conflicts with the declared global type"
    match (Startup.Bindings.ambient []).read noCalls ⟨[], .undef, none⟩ name initial with
    | .ok .undef _ | .unknown (.unansweredHostRef _) _ => pure ()
    | .ok _ _ => throw s!"startup.undefinedGlobals: {name} has a non-undefined startup binding"
    | _ => throw s!"startup.undefinedGlobals: could not check {name}"
  return deployment

end Debundle.Checker

end

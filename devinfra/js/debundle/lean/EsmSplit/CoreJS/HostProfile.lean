module

public import EsmSplit.CoreJS.Runtime.Web.Window.Globals
public import EsmSplit.CoreJS.Runtime.Host.Interaction
public import Lean.Data.Json

@[expose] public section

namespace CoreJS

inductive HostProfile where
  | empty
  | browserPage
  | ecmascript
  /-- A fresh realm with selected writable ECMAScript bindings. No Window
  aliases or promises of stable ambient reads are implied. -/
  | standaloneECMAScript
  /-- Lower known ambient names as reads from the current world, without assuming their identity. -/
  | worldReferences
  /-- Lower any mutable ambient binding as a read from the world. -/
  | openWorldReferences
  /-- Test-only: the host the Node comparison harness records. It is not a deployment profile. -/
  | nodeRecording
  deriving DecidableEq, Repr

namespace HostProfile

def label : HostProfile → String
  | .empty => "empty"
  | .browserPage => "browser-page"
  | .ecmascript => "ecmascript"
  | .standaloneECMAScript => "standalone-ecmascript"
  | .worldReferences => "world-references"
  | .openWorldReferences => "open-world-references"
  | .nodeRecording => "node-recording"

/-- Fresh `Symbol(…)` calls are host observations. -/
def ambientSymbols (p : HostProfile) : Bool :=
  p == .browserPage || p == .nodeRecording

/-- `Symbol.<well-known member>` is one host observation of that member (`Prim.wellKnownSymbol`).
Other profiles that read the `Symbol` binding take the member from the intrinsic (`symbolMember`). -/
def observesSymbolMembers (p : HostProfile) : Bool :=
  p == .browserPage

/-- Under the recorded host, the host catalog's globals and `eval` are opaque host values. The world
answers calls of `hostFunctions` and of the members of `hostNamespaces`. -/
def recordedHostValue (p : HostProfile) (name : String) : Bool :=
  p == .nodeRecording &&
    (name == "eval" || hostFunctions.contains name || (hostNamespaces.lookup name).isSome ||
      BrowserGlobals.functions.contains name ||
      BrowserGlobals.objects.contains name)

/-- Under the recorded host, a name outside the host catalog is undeclared: reading it throws. -/
def undeclaredGlobal (p : HostProfile) (name : String) : Bool :=
  p == .nodeRecording && !p.recordedHostValue name

/-- The recorded host's primitive calls: `console.log` and the `Object` functions the model defines. -/
def recordedPrim (p : HostProfile) (owner key : String) : Option Prim := do
  guard (p == .nodeRecording)
  match owner, key with
  | "console", "log" =>
    some .log
  | "Object", "defineProperties" =>
    some .defineProperties
  | "Object", "defineProperty" =>
    some .defineProperty
  | "Object", "getOwnPropertyDescriptor" =>
    some .getOwnPropertyDescriptor
  | "Object", "create" =>
    some .create
  | "Object", "getPrototypeOf" =>
    some .getPrototypeOf
  | "Object", "setPrototypeOf" =>
    some .setPrototypeOf
  | _, _ =>
    none

/-- Read a supported deployment profile. -/
def read (j : Lean.Json) : Except String HostProfile := do
  if j == Lean.Json.mkObj [("profile", .str "browser-page")] then
    return .browserPage
  throw "unsupported host contract (expected browser-page)"

def opaqueBinding (profile : HostProfile) (name : String) : Bool :=
  profile == .browserPage &&
    (BrowserGlobals.opaqueBindings.contains name || BrowserGlobals.shims.contains name)

def recognizesBinding (profile : HostProfile) (name : String) : Bool :=
  match profile with
  | .ecmascript => name == "Symbol" || name == "Object"
  | .browserPage => BrowserGlobals.aliases.contains name || BrowserGlobals.functions.contains name ||
      BrowserGlobals.objects.contains name
  | _ => false

/-- These names have installed, writable data properties in the spec heap.
Keep Object on the existing ambient path: descriptor operations on the
heap-backed constructor do not yet support reentrant conversion. -/
def ordinaryBuiltins : List String := ["Array", "String", "Math"]

def writableGlobal (profile : HostProfile) (name : String) : Bool :=
  profile == .standaloneECMAScript &&
    (ordinaryBuiltins.contains name || (IntegerViewKind.ofName? name).isSome)

/-- The browser-page profile takes spellings from the browser catalog. The three immutable ECMAScript bindings keep
their literal lowering in both browser-page and open-world profiles. -/
def observesAmbient (profile : HostProfile) (name : String) : Bool :=
  match profile with
  | .worldReferences => HostProfile.browserPage.recognizesBinding name
  | .standaloneECMAScript | .openWorldReferences =>
    !profile.writableGlobal name && !["undefined", "Infinity", "NaN"].contains name
  | .nodeRecording => name == "Symbol"
  | _ => false

/-- Lower the ambient identifier's `typeof` to a world observation.
The browser catalog selects this form and the world supplies the result. -/
def observesGlobalTypeof (profile : HostProfile) (name : String) : Bool :=
  profile.observesAmbient name ||
    (profile == .browserPage && (profile.recognizesBinding name || BrowserGlobals.shims.contains name))

/-- A reference to the ambient binding `name` lowers as a read from the world. -/
def readsBinding (profile : HostProfile) (name : String) : Bool :=
  profile.observesAmbient name || profile.recognizesBinding name

/-- An allowed opaque constructor can be retained in deferred code. A reached lookup ends
the modeled execution before argument evaluation, even inside a catch clause. -/
def opaqueConstructor : HostProfile → String → Bool
  | .browserPage, name => ["Date", "Error", "RegExp", "Set", "URL"].contains name
  | _, _ => false

end HostProfile

end CoreJS

end

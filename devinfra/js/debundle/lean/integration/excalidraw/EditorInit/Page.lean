import EditorInit.Listeners
import EditorInit.Text
import EsmSplit.CoreJS.TypedArrays
import EsmSplit.CoreJS.HostPromise

open CoreJS

namespace EditorInit

def promises : List HostPromise := [.standardGlobals, .importMetaAbsent "env"]

def memberReads : List (String × List String) :=
  [("intrinsic.Object", ["assign", "create", "defineProperty", "getOwnPropertyDescriptor",
      "getOwnPropertyNames", "getPrototypeOf", "prototype"]),
   ("intrinsic.Array", ["isArray"])]

def pageBinding : String → Option String
  | "window" | "self" | "globalThis" => some "window"
  | "document" => some "document"
  | "location" => some "location"
  | "top" => some "window"
  | "Math" => some "Math"
  | "Symbol" => some "intrinsic.Symbol"
  | "Object" => some "intrinsic.Object"
  | "Array" => some "intrinsic.Array"
  | name => if ["String", "Number", "Proxy", "reportError", "parseInt"].contains name || (TypedArrays.Kind.ofName? name).isSome then some name
    else (CollectionKind.all.find? (fun k => k.global == name)).map CollectionKind.identity

def pageRead (origin : String) (r : HostRef) : Option HostValue := do
    match r with
    | .importMeta "env" => return .undef
    | .property "intrinsic.Symbol" "for" => return .identity "intrinsic.Symbol.for"
    | .property "Math" "PI" => return .number 0x400921fb54442d18
    | .property "document" "getElementById" => return .identity "Document.prototype.getElementById"
    | .property "root" "nodeType" => return .number 0x3ff0000000000000
    | .property "document" "nodeType" => return .number 0x4022000000000000
    | .property "String.fromCharCode" "apply" => return .identity "Function.prototype.apply"
    | .property "window" "EXCALIDRAW_EXPORT_SOURCE" => return .undef
    | .property "window" "EXCALIDRAW_ASSET_PATH" => return .string "/"
    | .property "location" "origin" => return .string origin
    | .property "window" "top" => return .identity "window"
    | .property "root" "ownerDocument" => return .identity "document"
    | .binding n => return .identity (← pageBinding n)
    | .property owner key =>
      if owner == "window" && ["window","self","globalThis","document","location","Object"].contains key then
        return .identity (← pageBinding key)
      if ["window","root","document"].contains owner && ["addEventListener","removeEventListener"].contains key then
        return .identity s!"EventTarget.prototype.{key}"
      if owner == "Object.prototype.hasOwnProperty" && key == "call" then
        return .identity "Function.prototype.call"
      guard (((memberReads.lookup owner).getD []).contains key)
      return .identity s!"{owner}.{key}"
    | .importMeta _ => none

structure Copy where
  target : WVal
  remaining : List WVal

structure CopyProperties extends Copy where
  source : WVal
  keys : List String

structure RegexRead where
  receiver : WVal
  input : String
  source : String := ""
  flags : String := ""

structure ApplyRead where
  fn : WVal
  thisArg : WVal
  arrayLike : WVal

structure ApplyItems extends ApplyRead where
  index : Nat
  length : Nat
  reversed : List WVal

inductive Continuation where
  | regexExec (read : RegexRead)
  | regexIndex (read : RegexRead)
  | regexSource (read : RegexRead)
  | regexFlag (read : RegexRead) (flag : Char) (rest : List Char)
  | applyLength (read : ApplyRead)
  | applyItem (items : ApplyItems)
  | forward
  | proxyType (target handler : WVal)
  | eventOptions (read : OptionsRead)
  | ownNames
  | hasOwn (key : String)
  | copyKeys (source : WVal) (copy : Copy)
  | descriptor (key : String) (copy : CopyProperties)
  | enumerable (key : String) (copy : CopyProperties)
  | read (key : String) (copy : CopyProperties)
  | written (copy : CopyProperties)

structure PageState where
  events : Events := {}
  memory : TypedArrays.Memory := { littleEndian := true }
  /-- Each allocated proxy is distinct and keeps its target and handler alive. -/
  proxies : Array (WVal × WVal) := #[]
  /-- Outstanding primitive requests, including reentry through getters. -/
  pending : List Continuation := []

private def propertyName (key : String) : WVal := .prim (.str key)

/-- Object.assign snapshots each source's own keys, then rereads its descriptor,
gets the value and sets the target in order. Accessors may reenter the host or
delete a later key. CoreJS declines symbol keys crossing the host boundary. -/
private def copySources (target : WVal) (s : PageState) : List WVal → Request × PageState
  | [] => (.done target, s)
  | .prim .undef :: rest | .prim .null :: rest => copySources target s rest
  | source@(.handle _) :: rest =>
    (.keys source, {s with pending := .copyKeys source ⟨target, rest⟩ :: s.pending})
  | _ => (.unknown "Object.assign needs a modeled source object", s)

private def copyProperties (copy : CopyProperties) (s : PageState) : Request × PageState :=
  match copy.keys with
  | [] => copySources copy.target s copy.remaining
  | k :: rest =>
    (.prim .getOwnPropertyDescriptor [copy.source, propertyName k],
      {s with pending := .descriptor k {copy with keys := rest} :: s.pending})

private def eventRequest (s : PageState) (result : EventStep × Events) : Request × PageState :=
  let s := {s with events := result.2}
  match result.1 with
  | .finish request => (request, s)
  | .read r => (.get r.options (propertyName r.member), {s with pending := .eventOptions r :: s.pending})

/-- CreateListFromArrayLike reads length once and gets each indexed property in order. -/
private def applyItems (items : ApplyItems) (s : PageState) : Request × PageState :=
  if items.index == items.length then
    (.call items.fn items.thisArg items.reversed.reverse, {s with pending := .forward :: s.pending})
  else
    (.get items.arrayLike (propertyName (toString items.index)), {s with pending := .applyItem items :: s.pending})

private def regexFlags (read : RegexRead) (s : PageState) : List Char → Request × PageState
  | flag :: rest =>
    (.prim (.regExpGet (.flag flag)) [read.receiver], {s with pending := .regexFlag read flag rest :: s.pending})
  | [] =>
    match regexpSearch read.source read.flags read.input with
    | some result => (.done (.prim (.bool result)), s)
    | none => (.unknown "unsupported regular expression or input to RegExp.test", s)

private def primitiveCall (fn : String) (args : List Primitive) : HostResult :=
  if fn != "String.fromCharCode" then .unknown s!"unimplemented host function {fn}" else
    match args.mapM (fun p => toNumber p.val) with
    | .ok ns => .ret (.str (JSString.ofUnits (ns.map (fun n => (Num.toUint32 n).toUInt16))))
    | .error (.error kind msg) => .error kind msg
    | .error (.unknown why) => .unknown why

def page (origin : String) : World where
  σ := PageState
  init := {}
  hostRef := fun r s =>
    ((pageRead origin r).orElse fun _ => do
      let .property owner key := r | none
      TypedArrays.read s.memory owner key).map (·, s)
  hostSet := fun owner key value s =>
    (TypedArrays.write owner key value s.memory).map fun (result, memory) => (result, {s with memory})
  globalTypeof := fun n s =>
    if ["window","self","globalThis","document"].contains n then some (.ret (.str "object"), s)
    else if ["require", "DO_NOT_EXPORT_CRC", "Buffer", "define", "exports", "module", "global"].contains n then some (.ret (.str "undefined"), s)
    else if ["Proxy", "reportError"].contains n || (TypedArrays.Kind.ofName? n).isSome then some (.ret (.str "function"), s)
    else none
  hostObject := fun name =>
    if ["window", "document", "root", "location", "intrinsic.Object"].contains name then some { identity := name } else none
  hostTypeof := fun n =>
    if n.startsWith "callable proxy " || ["Proxy", "reportError"].contains n || (TypedArrays.Kind.ofName? n).isSome then some "function"
    else if ["window","document","root"].contains n || n.startsWith "object proxy " then some "object" else none
  hostInObjects := ["window"]
  hostIn := fun owner key s =>
    if owner == "window" && ["top", "showOpenFilePicker", "ResizeObserver"].contains key then some (true, s) else none
  step := fun fn recv args s => ((stringSearch fn recv args).getD (primitiveCall fn args), s)
  talk := fun msg s =>
    if let some (request, memory) := TypedArrays.talk msg s.memory then (request, {s with memory}) else
    match msg with
    | .numbers _ => (.unknown "unexpected typed-array snapshot", s)
    -- The pinned HTML installs this unique root before importing the module graph.
    -- DOM operations that could remove or rename it require a world transition.
    | .host "RegExp.prototype.test" self@(.handle _) [.prim (.str text)] false =>
      match text.toString? with
      | some input =>
        (.get self (propertyName "exec"), {s with pending := .regexExec ⟨self, input, "", ""⟩ :: s.pending})
      | none => (.unknown "unpaired surrogate in RegExp.test input", s)
    | .host "Document.prototype.getElementById" (.host "document") [.prim (.str key)] false =>
      if key == "root" then (.done (.host "root"), s)
      else (.unknown "document.getElementById queries another element", s)
    | .host "EventTarget.prototype.addEventListener" self args false => eventRequest s (listenerCall false self args s.events)
    | .host "EventTarget.prototype.removeEventListener" self args false => eventRequest s (listenerCall true self args s.events)
    | .host "Proxy" _ [target@(.handle _), handler@(.handle _)] true =>
      (.prim .valueTypeof [target], {s with pending := .proxyType target handler :: s.pending})
    | .host "intrinsic.Object.assign" _ (dst@(.handle _) :: sources) false => copySources dst s sources
    | .host "Function.prototype.apply" fn [recv, list] false =>
      match list with
      | .prim .null | .prim .undef => (.call fn recv [], {s with pending := .forward :: s.pending})
      | .host _ | .handle _ =>
        (.get list (propertyName "length"), {s with pending := .applyLength ⟨fn, recv, list⟩ :: s.pending})
      | _ => (.unknown "unsupported apply argument list", s)
    | .host "Function.prototype.call" fn (thisArg :: args) false =>
      (.call fn thisArg args, {s with pending := .forward :: s.pending})
    | .host "Object.prototype.hasOwnProperty" self [(.prim (.str k))] false =>
      match k.toString? with
      | some key => (.keys self, {s with pending := .hasOwn key :: s.pending})
      | none => (.unknown "a property key contains an isolated UTF-16 surrogate", s)
    | .host "intrinsic.Object.getOwnPropertyNames" _ [v@(.handle _)] false =>
      (.keys v, {s with pending := .ownNames :: s.pending})
    | .host fn _ args false =>
      match ([("intrinsic.Object.create", Prim.create),
              ("intrinsic.Object.defineProperty", Prim.defineProperty),
              ("intrinsic.Object.getOwnPropertyDescriptor", Prim.getOwnPropertyDescriptor),
              ("intrinsic.Object.getPrototypeOf", Prim.getPrototypeOf)] : List _).lookup fn with
      | some op => (.prim op args, {s with pending := .forward :: s.pending})
      | none => (.unknown s!"unimplemented host function {fn}", s)
    | .value v =>
      match s.pending with
      | .regexExec r :: rest =>
        if v matches .host "RegExp.prototype.exec" then
          (.get r.receiver (propertyName "lastIndex"), {s with pending := .regexIndex r :: rest})
        else (.unknown "RegExp.test with a replaced exec", s)
      | .regexIndex r :: rest =>
        if v matches .prim (.num 0) then
          (.prim (.regExpGet .source) [r.receiver], {s with pending := .regexSource r :: rest})
        else (.unknown "RegExp.test with a nonzero or nonnumeric lastIndex", s)
      | .regexSource r :: rest =>
        match v with
        | .prim (.str source) =>
          match source.toString? with
          | some source => regexFlags {r with source} {s with pending := rest} "dgimsuvy".toList
          | none => (.unknown "unpaired surrogate in RegExp source", s)
        | _ => (.unknown "missing RegExp source", s)
      | .regexFlag r flag flags :: rest =>
        match v with
        | .prim (.bool enabled) =>
          regexFlags {r with flags := if enabled then r.flags.push flag else r.flags} {s with pending := rest} flags
        | _ => (.unknown "invalid RegExp flag slot", s)
      | .applyLength r :: rest =>
        match v with
        | .prim (.num n) =>
          let length := n.toUInt64.toNat
          if n == Float.ofNat length && length ≤ 32768 then
            applyItems {toApplyRead := r, index := 0, length, reversed := []} {s with pending := rest}
          else (.unknown "unsupported apply argument count", s)
        | _ => (.unknown "unsupported apply length conversion", s)
      | .applyItem items :: rest =>
        applyItems {items with index := items.index + 1, reversed := v :: items.reversed} {s with pending := rest}
      | .eventOptions r :: rest => eventRequest {s with pending := rest} (r.resume v s.events)
      | .descriptor k copy :: rest =>
        match v with
        | .prim .undef => copyProperties copy {s with pending := rest}
        | .handle _ => (.get v (propertyName "enumerable"), {s with pending := .enumerable k copy :: rest})
        | _ => (.unknown "invalid own property descriptor", s)
      | .enumerable k copy :: rest =>
        match v with
        | .prim (.bool false) => copyProperties copy {s with pending := rest}
        | .prim (.bool true) => (.get copy.source (propertyName k), {s with pending := .read k copy :: rest})
        | _ => (.unknown "invalid descriptor enumerability", s)
      | .read k copy :: rest =>
        (.set copy.target (propertyName k) v, {s with pending := .written copy :: rest})
      | .written copy :: rest => copyProperties copy {s with pending := rest}
      | .forward :: rest => (.done v, {s with pending := rest})
      | .proxyType target handler :: rest =>
        match v with
        | .prim (.str ty) =>
          let tag := if ty == "function" then "callable proxy" else "object proxy"
          (.done (.host s!"{tag} {s.proxies.size}"), {s with pending := rest, proxies := s.proxies.push (target, handler)})
        | _ => (.unknown "typeof returned a non-string", s)
      | _ => (.unknown "unexpected host response", s)
    | .keys keys =>
      match s.pending with
      | .hasOwn k :: rest => (.done (.prim (.bool (keys.contains k))), {s with pending := rest})
      | .copyKeys source copy :: rest =>
        copyProperties {toCopy := copy, source, keys} {s with pending := rest}
      | .ownNames :: rest =>
        (.prim (.sparseArray []) (keys.map propertyName), {s with pending := .forward :: rest})
      | _ => (.unknown "unexpected host keys", s)
    | .threw v =>
      match s.pending with
      | _ :: rest => (.throw v, {s with pending := rest})
      | [] => (.unknown "unexpected host throw", s)
    | .run code part .. => (.unknown s!"opaque unit {code}, part {part}", s)
    | .host fn .. => (.unknown s!"unimplemented host constructor {fn}", s)

private theorem stable {origin ref value} (read : pageRead origin ref = some value) : (page origin).StableRead ref value := by
  intro s
  change ((pageRead origin ref).orElse _).map (·, s) = _
  rw [read]
  rfl

/-- The evaluated page is among the worlds admitted by the two CLI promises.
In particular these host reads stay stable across every host continuation. -/
theorem page_satisfies (origin : String) : HostPromise.Worlds promises (page origin) := by
  intro p hp
  simp only [promises, List.mem_cons, List.not_mem_nil, or_false] at hp
  rcases hp with rfl | rfl
  · refine ⟨⟨stable (by rfl), fun _ => stable (by rfl)⟩, ⟨stable (by rfl), fun _ => stable (by rfl)⟩, ?_⟩
    intro k _
    cases k <;> exact stable (by rfl)
  · exact stable (by rfl)

end EditorInit

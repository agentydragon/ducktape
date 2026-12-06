import EsmSplit.CoreJS.HostPromise

open CoreJS

namespace EditorInit

def promises : List HostPromise := [.standardGlobals, .importMetaAbsent "env"]

def memberReads : List (String × List String) :=
  [("intrinsic.Object", ["assign", "create", "defineProperty", "getOwnPropertyDescriptor",
      "getOwnPropertyNames", "getPrototypeOf", "prototype"]),
   ("intrinsic.Object.prototype", ["hasOwnProperty"]), ("intrinsic.Array", ["isArray"])]

def pageBinding : String → Option String
  | "Object" => some "intrinsic.Object"
  | "Array" => some "intrinsic.Array"
  | name => if ["String", "Number", "Proxy", "reportError"].contains name then some name else none

def pageRead (r : HostRef) : Option HostValue :=
  ((HostPromise.closure promises).flatMap HostPromise.reads).lookup r <|> (do
    match r with
    | .binding n => return .identity (← pageBinding n)
    | .property owner key =>
      if owner == "intrinsic.Object.prototype" && key == "hasOwnProperty" then
        return .identity "Object.prototype.hasOwnProperty"
      if owner == "Object.prototype.hasOwnProperty" && key == "call" then
        return .identity "Function.prototype.call"
      guard (((memberReads.lookup owner).getD []).contains key)
      return .identity s!"{owner}.{key}"
    | .importMeta _ => none)

structure Copy where
  target : WVal
  remaining : List WVal

structure CopyProperties extends Copy where
  source : WVal
  keys : List String

inductive Continuation where
  | forward
  | proxyType (target handler : WVal)
  | ownNames
  | hasOwn (key : String)
  | copyKeys (source : WVal) (copy : Copy)
  | descriptor (key : String) (copy : CopyProperties)
  | enumerable (key : String) (copy : CopyProperties)
  | read (key : String) (copy : CopyProperties)
  | written (copy : CopyProperties)

structure PageState where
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

def page : World where
  σ := PageState
  init := {}
  hostRef := fun r s => (pageRead r).map (·, s)
  globalTypeof := fun n s =>
    if n == "require" then some (.ret (.str "undefined"), s)
    else if ["Proxy", "reportError"].contains n then some (.ret (.str "function"), s)
    else none
  hostTypeof := fun n =>
    if n.startsWith "callable proxy " || ["Proxy", "reportError"].contains n then some "function"
    else if n.startsWith "object proxy " then some "object" else none
  step := fun fn _ _ s => (.unknown s!"unimplemented host function {fn}", s)
  talk := fun msg s =>
    match msg with
    | .host "Proxy" _ [target@(.handle _), handler@(.handle _)] true =>
      (.prim .valueTypeof [target], {s with pending := .proxyType target handler :: s.pending})
    | .host "intrinsic.Object.assign" _ (dst@(.handle _) :: sources) false => copySources dst s sources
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
          let prefix := if ty == "function" then "callable proxy" else "object proxy"
          (.done (.host s!"{prefix} {s.proxies.size}"), {s with pending := rest, proxies := s.proxies.push (target, handler)})
        | _ => (.unknown "typeof returned a non-string", s)
      | _ => (.unknown "unexpected host response", s)
    | .keys keys =>
      match s.pending with
      | .hasOwn k :: rest => (.done (.prim (.bool (keys.contains k))), {s with pending := rest})
      | .copyKeys source copy :: rest =>
        copyProperties {toCopy := copy, source, keys} {s with pending := rest}
      | .ownNames :: rest =>
        (.prim (.sparseArray []) (keys.map fun k => .prim (.str k)), {s with pending := .forward :: rest})
      | _ => (.unknown "unexpected host keys", s)
    | .threw v =>
      match s.pending with
      | _ :: rest => (.throw v, {s with pending := rest})
      | [] => (.unknown "unexpected host throw", s)
    | .run code part .. => (.unknown s!"opaque unit {code}, part {part}", s)
    | .host fn .. => (.unknown s!"unimplemented host constructor {fn}", s)

/-- The evaluated page is among the worlds admitted by the two CLI promises.
In particular these host reads stay stable across every host continuation. -/
theorem page_satisfies : HostPromise.Worlds promises page := by
  intro p hp
  simp only [promises, List.mem_cons, List.not_mem_nil, or_false] at hp
  rcases hp with rfl | rfl
  · refine ⟨⟨fun _ => rfl, ?_⟩, ⟨fun _ => rfl, fun _ _ => rfl⟩, ?_⟩
    · intro h
      contradiction
    · intro k _ s
      cases k <;> rfl
  · intro s
    rfl

end EditorInit

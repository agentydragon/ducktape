module

public import CoreJS.Runtime.Web.Names
public import CoreJS.Runtime.ECMAScript.Startup.Basic
public import CoreJS.Runtime.Web.DOM
public import CoreJS.Runtime.Web.EventTarget
public import CoreJS.Runtime.Web.MessageChannels
public import CoreJS.Runtime.Web.MutationObserver
public import CoreJS.Runtime.Web.Window.Premises

public section

namespace CoreJS.Startup

inductive ExpandoKind where
  | primitive
  | handle
  deriving BEq

structure Expando where
  owner : String
  key : String
  kind : ExpandoKind

structure RootElement where
  domId : String
  hostIdentity : HostIdentity

/-- Whether [HostEnsureCanCompileStrings](https://tc39.es/ecma262/#sec-hostensurecancompilestrings)
permits the Function constructor, for example under a Content Security Policy
without `'unsafe-eval'`. -/
inductive StringCompilation where
  | allowed
  | blocked
  deriving BEq

/-- A Window realm adds DOM observations and app bindings to the standard
ECMAScript runtime. The parent configuration contains the ECMAScript inputs. -/
structure Config extends ECMAScriptStartup.Config where
  dom : DOM.Features := {}
  root : Option RootElement := none
  readOnlyRefs : List (HostRef × HostValue) := []
  readOnlyValues : List ((String × String) × Primitive) := []
  undefinedGlobals : List String := []
  expandos : List Expando := []
  recordListenerArguments : Bool := false
  /-- `none` leaves every Function constructor call unanswered. -/
  stringCompilation : Option StringCompilation := none

/-- Argument shape recorded by the browser wrapper without reading option properties. -/
structure ListenerArguments where
  listenerKind : String
  option : Lean.Json
  deriving Lean.ToJson

structure Events extends EventTarget.State where
  arguments : Array ListenerArguments := #[]

def eventTargetKind (config : Config) : String → Option EventTarget.TargetKind
  | "window" => some .window
  | "document" => some .document
  | name => if config.root.any (·.hostIdentity == .embedder name) then some .other else none

inductive Frame where
  | enqueueMicrotask (callback : WVal)
  | finishMicrotask
  | listenerKind (receiver : WVal) (args : List WVal)
  | optionKind (receiver : WVal) (args : List WVal) (kind : String)
  | eventOptions (read : EventTarget.OptionsRead)
  | mutationObserver (pending : MutationObserver.Pending)

structure State extends ECMAScriptStartup.State where
  events : Events := {}
  expandoValues : List ((String × String) × HostWrite) := []
  channels : MessageChannels.State := {}
  mutationObservers : MutationObserver.State := {}
  dom : DOM.State := {}
  functions : Array DynamicFunction.Body := #[]
  pending : List (Sum ECMAScriptStartup.Frame Frame) := []

structure RealmState (Input : Type) extends toWindow : State where
  input : Input

abbrev Next := HostDispatch.Next State Frame

def State.expando? (s : State) (owner key : String) : Option HostWrite :=
  s.expandoValues.lookup (owner, key)

def Config.allowsExpando (config : Config) (owner key : String) (kind : ExpandoKind) : Bool :=
  config.expandos.any fun e => e.owner == owner && e.key == key && e.kind == kind

def setExpando (s : State) (owner key : String) (value : HostWrite) : HostResult × State :=
  let slot := (owner, key)
  (.ret .undef, {s with
    expandoValues := (slot, value) :: s.expandoValues.filter (fun entry => entry.1 != slot)})

def tracePortAssignment (s : State) (assignment : HostResult × MessageChannels.State) :
    HostResult × State :=
  let (result, channels) := assignment
  let calls := match result with
    | .ret _ => s.calls.push "onmessage"
    | _ => s.calls
  (result, { s with channels, calls })


def mutationObserverStep (s : State) (next : MutationObserver.Next) : Next :=
  let (request, pending, mutationObservers) := next
  HostDispatch.continueWith .mutationObserver {s with mutationObservers} (request, pending)

def eventRequest (s : State) (result : EventTarget.EventStep × EventTarget.State) : Next :=
  let s := {s with events := {s.events with toState := result.2}}
  match result.1 with
  | .finish next => ⟨next, s, none⟩
  | .read r => ⟨.get r.options (.prim (.str r.member)), s, some (.eventOptions r)⟩

def addListener (config : Config) (s : State) (receiver : WVal) (args : List WVal) (kind : String)
    (option : Lean.Json) : Next :=
  let (step, listeners) := EventTarget.listenerCall (eventTargetKind config) (ECMAScriptStartup.boundIdentities s.toState)
    false receiver args s.events.toState
  let s := if !config.recordListenerArguments || listeners.calls.size == s.events.calls.size then s
    else {s with events := {s.events with arguments := s.events.arguments.push ⟨kind, option⟩}}
  eventRequest s (step, listeners)

inductive WindowCall where
  | queueMicrotask | getElementById | addEventListener | removeEventListener

def windowCall? : String → Option WindowCall
  | WebName.queueMicrotask => some .queueMicrotask
  | WebName.documentGetElementById => some .getElementById
  | WebName.eventTargetAdd => some .addEventListener
  | WebName.eventTargetRemove => some .removeEventListener
  | _ => none

def callable (name : String) : Bool := (windowCall? name).isSome

/-- The Function constructor and the functions it made. Runs before the
ECMAScript dispatcher so that no other handler answers `%Function%`. A blocked
realm throws EvalError only once every argument is a primitive string: then no
coercion can run first, whichever order the engine coerces and checks in. -/
def startFunction (config : Config) (msg : Told) (s : State) : Option Next := do
  let .host name _ args _ := msg | none
  match config.stringCompilation with
  | some .allowed =>
    let (request, functions) ← DynamicFunction.start (.embedder "window") msg s.functions
    return ⟨request, {s with functions}, none⟩
  | some .blocked =>
    guard (name == IntrinsicName.function)
    unless args.all (· matches .prim (.str _)) do
      return ⟨.unknown "a blocked Function constructor call coerces a non-string argument", s, none⟩
    return ⟨.throw (.error .eval "Function: string compilation is blocked"), s, none⟩
  | none => none

def start (config : Config) (msg : Told) (s : State) : Option Next := do
  if let some (next, dom) := DOM.talk msg s.dom then
    let calls := if dom.canvasImage.contexts.size != s.dom.canvasImage.contexts.size then
      s.calls.push "getContext" else s.calls
    return ⟨next, {s with dom, calls}, none⟩
  if let some (next, channels) := MessageChannels.talk msg s.channels then
    return ⟨next, {s with channels, calls := s.calls.push "MessageChannel"}, none⟩
  if let some next := MutationObserver.start
      (fun name => config.root.any (fun root => root.hostIdentity == .embedder name) || DOM.isNode s.dom name)
      msg s.mutationObservers then
    return mutationObserverStep s next
  let .host (.embedder name) self args false := msg | none
  match ← windowCall? name, self, args with
  | .queueMicrotask, .prim .undef, _ | .queueMicrotask, .host (.embedder "window"), _ =>
    let callback := args.headD (.prim .undef)
    return ⟨.prim .valueTypeof [callback], s, some (.enqueueMicrotask callback)⟩
  | .getElementById, .host (.embedder "document"), [.prim (.str key)] =>
    match config.root with
    | some root =>
      if key == root.domId then return ⟨.done (.host root.hostIdentity), s, none⟩
      else return ⟨.unknown "document.getElementById queries an unmodeled element", s, none⟩
    | none => return ⟨.unknown "no modeled element for document.getElementById", s, none⟩
  | .addEventListener, _, _ =>
    let s := {s with calls := s.calls.push "addEventListener"}
    if config.recordListenerArguments then
      return ⟨.prim .valueTypeof [args.getD 1 (.prim .undef)], s, some (.listenerKind self args)⟩
    else return addListener config s self args "" .null
  | .removeEventListener, _, _ =>
    return eventRequest {s with calls := s.calls.push "removeEventListener"}
      (EventTarget.listenerCall (eventTargetKind config) (ECMAScriptStartup.boundIdentities s.toState)
        true self args s.events.toState)
  | _, _, _ => none

def resume (config : Config) (frame : Frame) (reply : Told) (s : State) : Next :=
  match frame, reply with
  | .enqueueMicrotask callback, .value (.prim (.str "function")) =>
    ⟨.enqueueMicrotask callback, {s with calls := s.calls.push "queueMicrotask"}, some .finishMicrotask⟩
  | .finishMicrotask, .value (.prim .undef) => ⟨.done (.prim .undef), s, none⟩
  | .enqueueMicrotask _, .value (.prim (.str _)) => ⟨.throw (.error .type "queueMicrotask callback is not a function"), s, none⟩
  | .listenerKind self args, .value (.prim (.str name)) =>
    let kind := toString name
    match (args[2]? : Option WVal) with
    | none => addListener config s self args kind (.str "omitted")
    | Option.some (WVal.prim Primitive.undef) => addListener config s self args kind (.str "undefined")
    | Option.some (WVal.prim Primitive.null) => addListener config s self args kind (.str "null")
    | Option.some (WVal.prim (Primitive.bool b)) => addListener config s self args kind (.bool b)
    | Option.some option => ⟨.prim .valueTypeof [option], s, some (.optionKind self args kind)⟩
  | .optionKind self args kind, .value (.prim (.str name)) => addListener config s self args kind (.str (toString name))
  | .mutationObserver p, .value v => mutationObserverStep s (MutationObserver.resume p v s.mutationObservers)
  | .eventOptions r, .value v => eventRequest s (r.resume v s.events.toState)
  | _, .threw v => ⟨.throw v, s, none⟩
  | _, _ => ⟨.unknown "unexpected Window host response", s, none⟩

def windowRef (config : Config) (r : HostRef) (s : State) : Option (HostValue × State) := do
  if let .property (.embedder owner) key := r then
    -- A stored expando supersedes initial DOM absence. Defer to
    -- windowGetValue so handed objects keep their original handles.
    guard (s.expando? owner key).isNone
    if let some value := s.mutationObservers.ref owner key then return (value, s)
    if let some value := MessageChannels.portRef s.channels owner key then
      return (value, {s with calls := s.calls.push key})
    if config.root.any (·.hostIdentity == .embedder owner) then
      match key with
      | "nodeType" => return (.number 0x3ff0000000000000, s)
      | "ownerDocument" => return (.identity (.embedder "document"), s)
      | _ =>
        if let some fn := WebName.eventTargetMember key then return (.identity (.embedder fn), s)
  if let some value := DOM.read config.dom s.dom r then return (value, s)
  if let .property (.embedder "window") name := r then
    if let some value := ECMAScriptStartup.errorConstructor config.toConfig name then return (value, s)
  (config.readOnlyRefs.lookup r).map (·, s)

def windowSet (config : Config) (owner key : String) (value : HostWrite) (s : State) :
    Option (HostResult × State) := do
  if let .prim primitive := value then
    if let some (result, dom) := DOM.write s.dom owner key primitive then
      return (result, {s with dom})
  if let some assignment := MessageChannels.setHandler s.channels owner key value then
    return tracePortAssignment s assignment
  let kind ← match value with
    | .host _ => none
    | .prim _ => some ExpandoKind.primitive
    | .handle .. => some ExpandoKind.handle
  guard (config.allowsExpando owner key kind)
  return setExpando s owner key value

def windowGetValue (config : Config) (owner key : String) (s : State) : Option (WVal × State) :=
  ((DOM.readValue s.dom owner key).orElse fun _ =>
    (MessageChannels.getHandler s.channels owner key).orElse fun _ =>
      ((config.readOnlyValues.lookup (owner, key)).map WVal.prim).orElse fun _ =>
        if config.expandos.any (fun e => e.owner == owner && e.key == key) then
          some (((s.expando? owner key).map HostWrite.value).getD (.prim .undef))
        else none).map (·, s)

def windowObject (config : Config) (name : String) : Option HostObjectIdentity :=
  if callable name ||
      ["window", "document", "location", "navigator", "performance", WebName.abortController,
        WebName.requestAnimationFrame].contains name || HostPremises.windowFeatureFunctions.contains name ||
      config.root.any (·.hostIdentity == .embedder name) || MutationObserver.isObserverIdentity name ||
      name == MutationObserver.observe then some {identity := .embedder name}
  else (MessageChannels.identity? name).orElse fun _ => DOM.hostObject config.dom name

def windowTypeof (config : Config) (name : String) : Option String :=
  if callable name then some "function"
  else if config.root.any (·.hostIdentity == .embedder name) || MutationObserver.isObserverIdentity name ||
      (MessageChannels.identity? name).isSome then some "object"
  else DOM.hostTypeof config.dom name

/-- ECMAScript supplies native calls and the heap-facing host operations. The
Window layer supplies additional host identities and handlers. Both use one
continuation stack, so calls can cross the boundary in either direction. -/
@[expose] def worldWith (config : Config) (services : ECMAScriptStartup.Services Input) : World where
  σ := RealmState Input
  init := {input := services.initial}
  errorRealm := config.errorRealm
  hostRef := fun r s =>
    ((ECMAScriptStartup.hostRef config.toConfig r s.toWindow.toState).map fun (v, js) => (v, {s with toWindow := {s.toWindow with toState := js}})).orElse
      fun _ => (windowRef config r s.toWindow).map fun (v, window) => (v, {s with toWindow := window})
  integerElement := fun backing index s => ECMAScriptStartup.integerElement backing index s.toWindow.toState
  hostSet := fun owner key value s =>
    ((ECMAScriptStartup.hostSet owner key value s.toWindow.toState).map fun (v, js) => (v, {s with toWindow := {s.toWindow with toState := js}})).orElse
      fun _ => do
        let .embedder owner := owner | none
        (windowSet config owner key value s.toWindow).map fun (v, window) => (v, {s with toWindow := window})
  hostGetValue := fun owner key s =>
    ((ECMAScriptStartup.hostGetValue owner key s.toWindow.toState).map fun (v, js) => (v, {s with toWindow := {s.toWindow with toState := js}})).orElse
      fun _ => do
        let .embedder owner := owner | none
        (windowGetValue config owner key s.toWindow).map fun (v, window) => (v, {s with toWindow := window})
  globalTypeof := fun n s =>
    let tag := (DOM.globalTypeof config.dom n).orElse fun _ =>
      if config.undefinedGlobals.contains n then some "undefined" else none
    tag.map fun t => (.ret (.str t), s)
  hostObject := fun name => (ECMAScriptStartup.hostObject name).orElse fun _ => do
    if config.stringCompilation == some .allowed && DynamicFunction.isIdentity name then return {identity := name}
    let .embedder name := name | none
    windowObject config name
  hostTypeof := fun name => (ECMAScriptStartup.hostTypeof name).orElse fun _ => do
    if config.stringCompilation == some .allowed && DynamicFunction.isIdentity name then return "function"
    let .embedder name := name | none
    windowTypeof config name
  hostInObject := fun owner =>
    match owner with
    | .embedder owner => DOM.canObserveIn owner || config.expandos.any (·.owner == owner)
    | _ => false
  hostIn := fun owner key s => do
    let .embedder owner := owner | none
    if (s.toWindow.expando? owner key).isSome then some (true, s)
    else (DOM.inProperty config.dom s.dom owner key).map (·, s)
  step := fun fn self args s =>
    let (result, js, input) := ECMAScriptStartup.step services fn self args s.toWindow.toState s.input
    (result, {s with toWindow := {s.toWindow with toState := js}, input})
  talk := HostDispatch.talk ECMAScriptStartup.receiverName?
    (fun msg s =>
      ((startFunction config msg s.toWindow).map fun next => next.map (fun window => {s with toWindow := window}) Sum.inr).orElse fun _ =>
      ((ECMAScriptStartup.start config.toConfig services (fun | .embedder name => callable name | _ => false) msg s.toWindow.toState s.input).map fun next =>
        next.map (fun (js, input) => {s with toWindow := {s.toWindow with toState := js}, input}) Sum.inl).orElse fun _ =>
        (start config msg s.toWindow).map fun next => next.map (fun window => {s with toWindow := window}) Sum.inr)
    (fun frame msg s =>
      match frame with
      | .inl js => (ECMAScriptStartup.resume js msg s.toWindow.toState).map
          (fun js => {s with toWindow := {s.toWindow with toState := js}}) Sum.inl
      | .inr web => (resume config web msg s.toWindow).map (fun window => {s with toWindow := window}) Sum.inr)
    (·.pending) (fun s pending => {s with pending})

@[expose] def world (config : Config := {}) : World :=
  worldWith config ECMAScriptStartup.Services.empty

end CoreJS.Startup

end

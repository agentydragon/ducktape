module

public import Lean.Data.Json
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Bind
public import EsmSplit.CoreJS.Runtime.ECMAScript.FinalizationRegistry
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.Web.EventTarget
public import EsmSplit.CoreJS.Runtime.ECMAScript.PrimitiveCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Apply
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Flat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.HostCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Slice
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Sequence
public import EsmSplit.CoreJS.Runtime.Web.DOM
public import EsmSplit.CoreJS.Runtime.Web.MessageChannels
public import EsmSplit.CoreJS.Runtime.Web.MutationObserver
public import EsmSplit.CoreJS.Runtime.ECMAScript.NativeCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Assign
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Setup
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Test
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExpMatch
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.SetForEach
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import EsmSplit.CoreJS.HostPromise

public section

open CoreJS CoreJS.NativePrimitiveCalls

namespace CoreJS.Startup

structure RandomDraw where
  bits : UInt64
  radix36 : String

structure ArraySortObservation where
  property : String
  keys : List (List Nat)
  order : List Nat
  deriving Lean.FromJson

inductive ExpandoKind where
  | primitive
  | handle
  deriving BEq

structure Expando where
  owner : String
  key : String
  kind : ExpandoKind

/-- Recorded inputs for one realm. Bindings used by the move checker are
supplied separately, through `HostPremises`. -/
structure Config where
  window : Bool := false
  dom : DOM.Features := {}
  errorRealm : Option ErrorRealmSnapshot := none
  /-- ID and host identity of the unique element installed by the embedding. -/
  root : Option (String × String) := none
  readOnlyRefs : List (HostRef × HostValue) := []
  readOnlyValues : List ((String × String) × Primitive) := []
  undefinedGlobals : List String := []
  expandos : List Expando := []
  recordListenerArguments : Bool := false
  /-- A diagnostic boundary for dynamic imports; it does not load a module. -/
  recordImports : Bool := false
  random : Array RandomDraw := #[]
  now : Array Nat := #[]
  arraySorts : Array ArraySortObservation := #[]
  /-- The embedding's sort fallback when no captured permutation remains. -/
  numericTupleSort : Bool := false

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
  | name => if (config.root.map Prod.snd) == some name then some .other else none

inductive Continuation where
  | enqueueMicrotask (callback : WVal)
  | typedArrayCopy
  | listenerKind (receiver : WVal) (args : List WVal)
  | bind (pending : BoundFunctions.Pending)
  | finalizationRegistry (callback : WVal)
  | optionKind (receiver : WVal) (args : List WVal) (kind : String)
  | ownEnumeration (pending : OwnEnumeration.Pending)
  | array (pending : ArrayHostCalls.Pending)
  | arrayFlat (p : ArrayFlat.Pending)
  | arraySlice (p : ArraySlice.Pending)
  | arraySequence (p : ArraySequence.Pending)
  | setIteration (p : SetMethods.Pending)
  | regexMatch (pending : RegExpMatch.Pending)
  | regexTest (pending : RegExpTest.Pending)
  | apply (pending : ApplyArrayLike.Pending)
  | forward
  | proxyType (target handler : WVal)
  | eventOptions (read : EventTarget.OptionsRead)
  | mutationObserver (pending : MutationObserver.Pending)
  | objectAssign (pending : ObjectAssign.Pending)
  | objectNewTargetPrototype
  | promise (pending : PromiseSetup.Pending)

structure State where
  /-- Ordered calls shared with the browser recorder at synchronous module return. -/
  calls : Array String := #[]
  events : Events := {}
  dom : DOM.State := {}
  expandoValues : List ((String × String) × WVal) := []
  callableExpandos : List (String × String) := []
  memory : TypedArrays.Memory := { littleEndian := true }
  channels : MessageChannels.State := {}
  mutationObservers : MutationObserver.State := {}
  errorMessages : Array JSString := #[]
  microtasks : Array WVal := #[]
  randomConsumed : Nat := 0
  nowConsumed : Nat := 0
  arraySortsConsumed : Nat := 0
  imports : Array String := #[]
  /-- The supported Function.prototype.bind instances retain their original call target and arguments. -/
  boundFunctions : BoundFunctions.State := {}
  promises : PromiseSetup.State := {}
  finalizationRegistries : FinalizationRegistry.State := {}
  /-- Each allocated proxy is distinct and keeps its target and handler alive. -/
  proxies : Array (WVal × WVal) := #[]
  /-- Outstanding primitive requests, including reentry through getters. -/
  pending : List Continuation := []

def State.expando? (s : State) (owner key : String) : Option WVal :=
  s.expandoValues.lookup (owner, key)

def Config.allowsExpando (config : Config) (owner key : String) (kind : ExpandoKind) : Bool :=
  config.expandos.any fun e => e.owner == owner && e.key == key && e.kind == kind

def setExpando (s : State) (owner key : String) (value : WVal) (callable : Bool) :
    HostResult × State :=
  let slot := (owner, key)
  let callableExpandos := s.callableExpandos.filter (· != slot)
  (.ret .undef, {s with
    expandoValues := (slot, value) :: s.expandoValues.filter (fun entry => entry.1 != slot)
    callableExpandos := if callable then slot :: callableExpandos else callableExpandos})

def request (s : State) (next : Request) (frame : Continuation := .forward) : Request × State :=
  match next with
  | .done _ | .throw _ | .unknown _ => (next, s)
  | _ => (next, {s with pending := frame :: s.pending})

def typedArrayStep (s : State) (next : Request) (memory : TypedArrays.Memory) : Request × State :=
  request {s with memory} next (match next with | .numericArray _ => .typedArrayCopy | _ => .forward)

def tracePortAssignment (s : State) (assignment : HostResult × MessageChannels.State) :
    HostResult × State :=
  let (result, channels) := assignment
  let calls := match result with
    | .ret _ => s.calls.push "onmessage"
    | _ => s.calls
  (result, { s with channels, calls })

def propertyName (key : String) : WVal := .prim (.str key)

def bindStep (s : State) (next : BoundFunctions.Next) : Request × State :=
  let (request, pending, boundFunctions) := next
  (request, {s with boundFunctions, pending := pending.toList.map .bind ++ s.pending})

def continueWith {α : Type} (wrap : α → Continuation) (s : State)
    (next : Request × Option α) : Request × State :=
  match next.2 with
  | none => (next.1, s)
  | some pending => (next.1, {s with pending := wrap pending :: s.pending})

def mutationObserverStep (s : State) (next : MutationObserver.Next) : Request × State :=
  let (request, pending, mutationObservers) := next
  continueWith .mutationObserver {s with mutationObservers} (request, pending)

def promiseStep (s : State) (next : PromiseSetup.Next) : Request × State :=
  let (request, pending, promises) := next
  continueWith .promise {s with promises} (request, pending)

def startPromise (msg : Told) (s : State) : Option (Request × State) := do
  let .host fn receiver args construct := msg | none
  return promiseStep s (← PromiseSetup.start fn receiver args construct s.promises)

def eventRequest (s : State) (result : EventTarget.EventStep × EventTarget.State) : Request × State :=
  let s := {s with events := {s.events with toState := result.2}}
  match result.1 with
  | .finish request => (request, s)
  | .read r => (.get r.options (propertyName r.member), {s with pending := .eventOptions r :: s.pending})

def addListener (config : Config) (s : State) (receiver : WVal) (args : List WVal) (kind : String)
    (option : Lean.Json) : Request × State :=
  let (step, listeners) := EventTarget.listenerCall (eventTargetKind config) (BoundFunctions.identities s.boundFunctions)
    false receiver args s.events.toState
  let s := if !config.recordListenerArguments || listeners.calls.size == s.events.calls.size then s
    else {s with events := {s.events with arguments := s.events.arguments.push ⟨kind, option⟩}}
  eventRequest s (step, listeners)

/-- Object.is compares primitive payloads using SameValue and preserves identity
for objects handed to the host. Opaque host values require a separate identity witness. -/
def objectIs : WVal → WVal → Option Bool
  | .prim x, .prim y => (CoreJS.sameValue x.val y.val).toOption
  | .handle x, .handle y => some (x == y)
  | .handle _, .prim _ | .prim _, .handle _ => some false
  | _, _ => none

def deploymentCall (config : Config) (fn : String) (self : Primitive)
    (args : List Primitive) (s : State) : HostResult × State :=
  match fn, self, args with
  | "import()", _, [.str specifier] =>
    if !config.recordImports then (.unknown "dynamic import outside the modeled graph", s) else
    match specifier.toString? with
    | some target => (.ret .undef, {s with imports := s.imports.push target})
    | none => (.unknown "ill-formed dynamic import specifier", s)
  | "%Math.random%", _, [] =>
    match config.random[s.randomConsumed]? with
    | some draw => (.ret (.num (Float.ofBits draw.bits)), {s with randomConsumed := s.randomConsumed + 1, calls := s.calls.push "Math.random"})
    | none => (.unknown "Math.random exhausted the deployment input", s)
  | "Number.prototype.toString", .num n, [.num radix] =>
    if radix == 36 then
      match config.random.find? (fun draw => draw.bits == n.toBits) with
      | some draw => (.ret (.str draw.radix36), s)
      | none => (.unknown "no radix-36 observation for these Number bits", s)
    else (.unknown "unsupported Number.toString radix", s)
  | _, _, _ =>
    ((primitiveCall fn self args).getD (.unknown s!"unimplemented host function {fn}"), s)

/-- The registry of actually modeled function identities, independent of lookup
premises. A recognized identity can still refuse an unsupported receiver,
argument shape, or operation. -/
def callable (config : Config) (name : String) : Bool :=
  ArrayHostCalls.recognizes name ||
    [IntrinsicName.arrayPrototypeSlice, IntrinsicName.arrayPrototypeJoin, IntrinsicName.arrayPrototypeReverse].contains name ||
    name == "Array.prototype.flat" || name == "Array.prototype.sort" ||
    name == "%String.fromCharCode%" || name == Function.prototypeApplyHandle ||
    name == Function.prototypeBindHandle || name == Object.assignHandle || name == Object.isHandle ||
    name == RegExpTest.identity || PromiseSetup.isResolver name ||
    [Promise.identity, Promise.resolve, Promise.reject, Promise.prototypeThen, Promise.prototypeCatch].contains name ||
    (numericCall name []).isSome || name == "Set.prototype.forEach" ||
    (OwnEnumeration.kindFor name).isSome || (NativeCalls.request? name (.prim .undef) []).isSome ||
    HostPremises.mapIteratorFunctions.contains name ||
    (config.window && ["queueMicrotask", "EventTarget.prototype.addEventListener",
      "EventTarget.prototype.removeEventListener", "Document.prototype.getElementById"].contains name)

@[expose] def world (config : Config := {}) : World where
  σ := State
  init := {}
  errorRealm := config.errorRealm
  hostRef := fun r s =>
    let standard := do
      if let .property owner key := r then
        if let some value := s.finalizationRegistries.ref owner key then return (value, s)
        if let some value := TypedArrays.read s.memory owner key then return (value, s)
        if config.window then
          if let some value := s.mutationObservers.ref owner key then return (value, s)
          if let some value := MessageChannels.portRef s.channels owner key then
            return (value, {s with calls := s.calls.push key})
      if config.window then
        if let .property owner key := r then
          if (config.root.map Prod.snd) == some owner then
            match key with
            | "nodeType" => return (.number 0x3ff0000000000000, s)
            | "ownerDocument" => return (.identity "document", s)
            | "addEventListener" | "removeEventListener" => return (.identity s!"EventTarget.prototype.{key}", s)
            | _ => pure ()
        (DOM.read config.dom s.dom r).map (·, s)
      else none
    standard.orElse fun _ =>
      let constructor := if config.errorRealm.isSome then
        match r with
        | .binding name | .property "window" name =>
          (NativeErrorKind.all.find? (·.name == name)).map fun k => HostValue.identity k.identity
        | _ => none
      else none
      (constructor.orElse fun _ => config.readOnlyRefs.lookup r).map (·, s)
  integerElement := fun backing index s => TypedArrays.element s.memory backing index
  hostSet := fun owner key value s =>
    match TypedArrays.write owner key value s.memory with
    | some (result, memory) => some (result, {s with memory})
    | none => do
      guard config.window
      ((DOM.write s.dom owner key value).map fun (result, dom) => (result, {s with dom})).orElse fun _ =>
        match MessageChannels.setPrimitive s.channels owner key value with
        | some assignment => some (tracePortAssignment s assignment)
        | none =>
          if config.allowsExpando owner key .primitive then some (setExpando s owner key (.prim value) false)
          else none
  hostSetHandle := fun owner key handle isCallable s => do
    guard config.window
    match MessageChannels.setHandle s.channels owner key handle isCallable with
    | some assignment => some (tracePortAssignment s assignment)
    | none =>
      if config.allowsExpando owner key .handle then pure (setExpando s owner key (.handle handle) isCallable)
      else none
  hostGetValue := fun owner key s =>
    let standard :=
      if owner == Object.setPrototypeOfHandle && key == "name" then some (.prim (.str "setPrototypeOf"))
      else (BoundFunctions.read s.boundFunctions owner key).orElse fun _ =>
        (HostErrors.read s.errorMessages owner key).orElse fun _ =>
          if config.window then (DOM.readValue s.dom owner key).orElse fun _ =>
            MessageChannels.getHandler s.channels owner key
          else none
    (standard.orElse fun _ =>
      ((config.readOnlyValues.lookup (owner, key)).map WVal.prim).orElse fun _ =>
        if config.window && config.expandos.any (fun e => e.owner == owner && e.key == key) then
          some ((s.expando? owner key).getD (.prim .undef))
        else none).map (·, s)
  globalTypeof := fun n s =>
    let observed := if config.window then DOM.globalTypeof config.dom n else none
    let tag := observed.orElse fun _ => if config.undefinedGlobals.contains n then some "undefined" else none
    some (tag.map (fun t => .ret (.str t)) |>.getD (.unknown s!"typeof {n}"), s)
  hostObject := fun name =>
    if callable config name || BoundFunctions.isIdentity name || name == Array.prototypeAtHandle ||
        name == IntrinsicName.object || (CollectionKind.ofHostHandle? name).isSome ||
        FinalizationRegistry.isIdentity name || name == IntrinsicName.finalizationRegistry ||
        name.startsWith "callable proxy " || name.startsWith "object proxy " then
      some { identity := name }
    else (HostErrors.identity? name).orElse fun _ =>
      if config.window then
        if ["window", "document", "location", "navigator", "performance", "AbortController",
              "requestAnimationFrame"].contains name || HostPremises.windowFeatureFunctions.contains name ||
            (config.root.map Prod.snd) == some name || MutationObserver.isObserverIdentity name ||
            name == MutationObserver.observe then some {identity := name}
        else ((MessageChannels.identity? name).orElse fun _ => DOM.hostObject config.dom name)
      else none
  hostTypeof := fun n =>
    if callable config n || BoundFunctions.isIdentity n || n.startsWith "callable proxy " ||
        n == "Error.captureStackTrace" || (errorRealmConstructor? n).isSome then some "function"
    else if FinalizationRegistry.isIdentity n || n.startsWith "object proxy " ||
        (HostErrors.identity? n).isSome then some "object"
    else if config.window then
      if (config.root.map Prod.snd) == some n || MutationObserver.isObserverIdentity n ||
          (MessageChannels.identity? n).isSome then some "object"
      else DOM.hostTypeof config.dom n
    else none
  hostInObject := fun n => config.window && DOM.canObserveIn n
  hostIn := fun owner key s => do
    guard config.window
    (DOM.inProperty config.dom s.dom owner key).map (·, s)
  step := deploymentCall config
  talk := fun msg s =>
    if let some next := startPromise msg s then next else
    if let .numbers _ := msg then
      match s.pending, TypedArrays.talk msg s.memory with
      | .typedArrayCopy :: rest, some (next, memory) => typedArrayStep {s with pending := rest} next memory
      | _, _ => (.unknown "unexpected typed-array snapshot", s)
    else if let some (next, memory) := TypedArrays.talk msg s.memory then typedArrayStep s next memory
    else if let some (next, dom) := (if config.window then DOM.talk msg s.dom else none) then
      let calls := if dom.canvasImage.contexts.size != s.dom.canvasImage.contexts.size then
        s.calls.push "getContext" else s.calls
      (next, {s with dom, calls})
    else if let some (next, channels) := (if config.window then MessageChannels.talk msg s.channels else none) then
      (next, {s with channels, calls := s.calls.push "MessageChannel"})
    else if let some next := (if config.window then
        MutationObserver.start (fun name => config.root.any (fun root => root.2 == name) || DOM.isNode s.dom name)
          msg s.mutationObservers else none) then
      mutationObserverStep s next
    else if let some (request, callback) := FinalizationRegistry.start msg then
      (request, {s with pending := .finalizationRegistry callback :: s.pending})
    else
    if let some next := RegExpMatch.start msg then continueWith .regexMatch s next
    else if let some next := RegExpTest.start msg then continueWith .regexTest s next
    else match msg with
    | .numbers _ => (.unknown "unexpected typed-array snapshot", s)
    | .setEntry entry =>
      match s.pending with
      | .setIteration p :: rest => continueWith .setIteration {s with pending := rest} (SetMethods.resume p (.setEntry entry))
      | _ => (.unknown "unexpected Set iteration entry", s)
    | .host IntrinsicName.object target@(.handle _) _ true =>
      -- A different new target allocates from its prototype without coercing the first argument.
      (.get target (propertyName "prototype"), {s with pending := .objectNewTargetPrototype :: s.pending})
    | .host Error.identity _ [.prim (.str message)] false =>
      let (request, messages) := HostErrors.call s.errorMessages message
      (request, {s with errorMessages := messages})
    | .host Function.prototypeBindHandle target args false =>
      bindStep s (BoundFunctions.start s.boundFunctions target args)
    | .host "queueMicrotask" (.prim .undef) args false
    | .host "queueMicrotask" (.host "window") args false =>
      if config.window then
        let callback := args.headD (.prim .undef)
        request s (.prim .valueTypeof [callback]) (.enqueueMicrotask callback)
      else (.unknown "queueMicrotask outside a Window", s)
    | .host "%TypedArray%" _ _ _ =>
      (.throw (.error .type "TypedArray is not directly constructible"), s)
    | .host Object.isHandle _ args false =>
      match objectIs (args.getD 0 (.prim .undef)) (args.getD 1 (.prim .undef)) with
      | some b => (.done (.prim (.bool b)), s)
      | none => (.unknown "Object.is requires known JavaScript identities", s)
    | .host "Date.now" _ [] false =>
      match config.now[s.nowConsumed]? with
      | none => (.unknown "Date.now exhausted the deployment input", s)
      | some ms => (.done (.prim (.num (Float.ofNat ms))), {s with nowConsumed := s.nowConsumed + 1, calls := s.calls.push "Date.now"})
    | .host "encodeURIComponent" _ [.prim (.str input)] false => (encodeComponent input, s)
    | .host "String.prototype.toLocaleUpperCase" (.prim (.str text)) [] false =>
      match asciiLocaleUpperCase text with
      | some upper => (.done (.prim (.str upper)), s)
      | none => (.unknown "toLocaleUpperCase requires locale-independent ASCII", s)
    | .host "String.prototype.toLocaleUpperCase" _ _ _ =>
      (.unknown "unsupported toLocaleUpperCase receiver or arguments", s)
    | .host "Document.prototype.getElementById" (.host "document") [.prim (.str key)] false =>
      match config.root with
      | some (id, name) =>
        if config.window && key == id then (.done (.host name), s)
        else (.unknown "document.getElementById queries an unmodeled element", s)
      | none => (.unknown "no modeled element for document.getElementById", s)
    | .host "EventTarget.prototype.addEventListener" self args false =>
      if !config.window then (.unknown "EventTarget outside a Window", s)
      else
        let s := {s with calls := s.calls.push "addEventListener"}
        if config.recordListenerArguments then
          request s (.prim .valueTypeof [args.getD 1 (.prim .undef)]) (.listenerKind self args)
        else addListener config s self args "" .null
    | .host "EventTarget.prototype.removeEventListener" self args false =>
      if !config.window then (.unknown "EventTarget outside a Window", s)
      else eventRequest {s with calls := s.calls.push "removeEventListener"}
        (EventTarget.listenerCall (eventTargetKind config) (BoundFunctions.identities s.boundFunctions)
          true self args s.events.toState)
    | .host "Proxy" _ [target@(.handle _), handler@(.handle _)] true =>
      (.prim .valueTypeof [target], {s with pending := .proxyType target handler :: s.pending})
    | .host Object.assignHandle _ args false =>
      match ObjectAssign.start args with
      | some next => continueWith .objectAssign s next
      | none => (.unknown "unimplemented host function %Object.assign%", s)
    | .host "Set.prototype.forEach" receiver args false => continueWith .setIteration s (SetMethods.start receiver args)
    | .host "Array.prototype.sort" receiver (compareFn :: _) false =>
      match config.arraySorts[s.arraySortsConsumed]? with
      | some observation =>
        (.prim (.replayArraySort observation.property observation.keys observation.order) [receiver, compareFn],
          {s with pending := .forward :: s.pending, arraySortsConsumed := s.arraySortsConsumed + 1})
      | none =>
        request s (.prim (if config.numericTupleSort then .sortNumericTuples else .sortDistinctStringRecords)
          [receiver, compareFn])
    | .host Function.prototypeApplyHandle target args false =>
      let hostCallable := fun name => callable config name || (BoundFunctions.identities s.boundFunctions).contains name
      continueWith .apply s (ApplyArrayLike.start hostCallable target
        (args.headD (.prim .undef)) (args[1]?.getD (.prim .undef)))
    | .host Collection.mapPrototypeValuesHandle receiver _ false =>
      (.prim .mapValues [receiver], {s with pending := .forward :: s.pending})
    | .host Collection.mapIteratorPrototypeNextHandle receiver _ false =>
      (.prim .mapIteratorNext [receiver], {s with pending := .forward :: s.pending})
    | .host Iterator.prototypeIteratorHandle receiver _ false => (.done receiver, s)
    | .host fn self args false =>
      if let some request := BoundFunctions.call? s.boundFunctions fn args then
        (request, {s with pending := .forward :: s.pending})
      else if BoundFunctions.isIdentity fn then
        (.unknown "unknown bound function identity", s)
      else if let some kind := OwnEnumeration.kindFor fn then
        match OwnEnumeration.start kind args with
        | some next => continueWith .ownEnumeration s next
        | none => (.unknown s!"{fn} needs a modeled object", s)
      else if let some next := ArrayHostCalls.start fn self args then continueWith .array s next
      else if fn == ArrayHostCalls.includesIdentity then
        (.unknown "unsupported Array.prototype.includes arguments", s)
      else if let some next := ArraySlice.start fn self args then continueWith .arraySlice s next
      else if let some next := ArraySequence.start fn self args then continueWith .arraySequence s next
      else if let some next := ArrayFlat.start fn self args then continueWith .arrayFlat s next else
      match NativeCalls.request? fn self args with
      | some next => request s next
      | none => (.unknown s!"unimplemented host function {fn}", s)
    | .value v =>
      match s.pending with
      | .promise pending :: rest =>
        promiseStep {s with pending := rest} (PromiseSetup.resume pending v s.promises)
      | .bind pending :: rest =>
        bindStep {s with pending := rest} (BoundFunctions.resume s.boundFunctions pending (.value v))
      | .finalizationRegistry callback :: rest =>
        let (request, finalizationRegistries) := FinalizationRegistry.resume callback v s.finalizationRegistries
        (request, {s with finalizationRegistries, pending := rest})
      | .enqueueMicrotask callback :: rest =>
        let s := {s with pending := rest}
        match v with
        | .prim (.str "function") =>
          (.done (.prim .undef), {s with calls := s.calls.push "queueMicrotask", microtasks := s.microtasks.push callback})
        | .prim (.str _) => (.throw (.error .type "queueMicrotask callback is not a function"), s)
        | _ => (.unknown "unexpected queueMicrotask callback type", s)
      | .listenerKind self args :: rest =>
        match v with
        | .prim (.str name) =>
          let s := {s with pending := rest}
          let kind := toString name
          match (args[2]? : Option WVal) with
          | none => addListener config s self args kind (.str "omitted")
          | Option.some (WVal.prim Primitive.undef) => addListener config s self args kind (.str "undefined")
          | Option.some (WVal.prim Primitive.null) => addListener config s self args kind (.str "null")
          | Option.some (WVal.prim (Primitive.bool b)) => addListener config s self args kind (.bool b)
          | Option.some option => (.prim .valueTypeof [option], {s with pending := .optionKind self args kind :: rest})
        | _ => (.unknown "invalid listener typeof result", s)
      | .optionKind self args kind :: rest =>
        match v with
        | .prim (.str name) => addListener config {s with pending := rest} self args kind (.str (toString name))
        | _ => (.unknown "invalid options typeof result", s)
      | .ownEnumeration pending :: rest =>
        continueWith .ownEnumeration {s with pending := rest} (OwnEnumeration.resume pending (.value v))
      | .array pending :: rest =>
        continueWith .array {s with pending := rest} (ArrayHostCalls.resume pending (.value v) (.done v))
      | .arraySlice p :: rest => continueWith .arraySlice {s with pending := rest} (ArraySlice.resume p v)
      | .arraySequence p :: rest => continueWith .arraySequence {s with pending := rest} (ArraySequence.resume p v)
      | .arrayFlat p :: rest => continueWith .arrayFlat {s with pending := rest} (ArrayFlat.resume p v)
      | .setIteration p :: rest => continueWith .setIteration {s with pending := rest} (SetMethods.resume p (.value v))
      | .regexMatch p :: rest => continueWith .regexMatch {s with pending := rest} (RegExpMatch.resume p v)
      | .regexTest p :: rest => continueWith .regexTest {s with pending := rest} (RegExpTest.resume p v)
      | .apply pending :: rest =>
        continueWith .apply {s with pending := rest} (ApplyArrayLike.resume pending (.value v))
      | .mutationObserver p :: rest =>
        mutationObserverStep {s with pending := rest} (MutationObserver.resume p v s.mutationObservers)
      | .eventOptions r :: rest => eventRequest {s with pending := rest} (r.resume v s.events.toState)
      | .objectAssign pending :: rest =>
        continueWith .objectAssign {s with pending := rest} (ObjectAssign.resume pending (.value v))
      | .objectNewTargetPrototype :: rest =>
        match v with
        | .handle _ => (.newObject (some v), {s with pending := .forward :: rest})
        | .prim _ | .wellKnownSymbol _ => (.newObject none, {s with pending := .forward :: rest})
        | .host _ | .error .. =>
          (.unknown "Object constructor has an unmodeled new-target prototype", {s with pending := rest})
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
      | .bind pending :: rest =>
        bindStep {s with pending := rest} (BoundFunctions.resume s.boundFunctions pending (.keys keys))
      | .ownEnumeration pending :: rest =>
        continueWith .ownEnumeration {s with pending := rest} (OwnEnumeration.resume pending (.keys keys))
      | .objectAssign pending :: rest =>
        continueWith .objectAssign {s with pending := rest} (ObjectAssign.resume pending (.keys keys))
      | _ => (.unknown "unexpected host keys", s)
    | .threw v =>
      match s.pending with
      | .promise pending :: rest =>
        promiseStep {s with pending := rest} (PromiseSetup.threw pending v s.promises)
      | .apply pending :: rest =>
        continueWith .apply {s with pending := rest} (ApplyArrayLike.resume pending (.threw v))
      | .bind pending :: rest =>
        bindStep {s with pending := rest} (BoundFunctions.resume s.boundFunctions pending (.threw v))
      | .objectAssign pending :: rest =>
        continueWith .objectAssign {s with pending := rest} (ObjectAssign.resume pending (.threw v))
      | .ownEnumeration pending :: rest =>
        continueWith .ownEnumeration {s with pending := rest} (OwnEnumeration.resume pending (.threw v))
      | .array pending :: rest =>
        continueWith .array {s with pending := rest} (ArrayHostCalls.resume pending (.threw v) (.throw v))
      | .typedArrayCopy :: rest =>
        (.throw v, {s with pending := rest, memory := {s.memory with pendingCopy := none}})
      | _ :: rest => (.throw v, {s with pending := rest})
      | [] => (.unknown "unexpected host throw", s)
    | .run code part .. => (.unknown s!"opaque unit {code}, part {part}", s)
    | .host fn .. => (.unknown s!"unimplemented host constructor {fn}", s)

end CoreJS.Startup

end

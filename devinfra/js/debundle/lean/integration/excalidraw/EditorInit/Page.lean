module

public import EditorInit.PageReads
public import EditorInit.ReactRoot
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Bind
public import EsmSplit.CoreJS.Runtime.ECMAScript.FinalizationRegistry
public import EditorInit.HostErrors
public import EsmSplit.CoreJS.Runtime.Web.EventTarget
public import EsmSplit.CoreJS.Runtime.ECMAScript.PrimitiveCalls
public import EditorInit.Text
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Apply
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Callbacks
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Concat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Push
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Flat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Slice
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Sequence
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Includes
public import EsmSplit.CoreJS.Runtime.Web.DOM
public import EsmSplit.CoreJS.Runtime.Web.MessageChannels
public import EsmSplit.CoreJS.Runtime.Web.MutationObserver
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Assign
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Setup
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExpMatch
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.SetForEach
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import EsmSplit.CoreJS.HostPromise

public section

open CoreJS CoreJS.NativePrimitiveCalls

namespace EditorInit

/-- Argument shape recorded by the browser wrapper without reading option properties. -/
structure ListenerArguments where
  listenerKind : String
  option : Lean.Json
  deriving Lean.ToJson

structure PageEvents extends EventTarget.State where
  arguments : Array ListenerArguments := #[]

def eventTargetKind : String → Option EventTarget.TargetKind
  | "window" => some .window
  | "document" => some .document
  | "root" => some .other
  | _ => none

structure RegexRead where
  receiver : WVal
  input : JSString
  source : String := ""
  flags : String := ""

inductive Continuation where
  | enqueueMicrotask (handle : Nat)
  | listenerKind (receiver : WVal) (args : List WVal)
  | bind (pending : BoundFunctions.Pending)
  | finalizationRegistry (callback : WVal)
  | optionKind (receiver : WVal) (args : List WVal) (kind : String)
  | ownEnumeration (pending : OwnEnumeration.Pending)
  | arrayCallbacks (p : ArrayCallbacks.Pending)
  | arrayConcat (p : ArrayConcat.Pending)
  | arrayPush (p : ArrayPush.Pending)
  | arrayFlat (p : ArrayFlat.Pending)
  | arraySlice (p : ArraySlice.Pending)
  | arraySequence (p : ArraySequence.Pending)
  | arrayIncludes (p : ArrayIncludes.Pending)
  | setIteration (p : SetMethods.Pending)
  | regexExec (read : RegexRead)
  | regexMatch (pending : RegExpMatch.Pending)
  | regexIndex (read : RegexRead)
  | regexSource (read : RegexRead)
  | regexFlag (read : RegexRead) (flag : Char) (rest : List Char)
  | apply (pending : ApplyArrayLike.Pending)
  | forward
  | proxyType (target handler : WVal)
  | eventOptions (read : EventTarget.OptionsRead)
  | mutationObserver (pending : MutationObserver.Pending)
  | hasOwn (key : String)
  | objectAssign (pending : ObjectAssign.Pending)
  | objectNewTargetPrototype
  | promise (pending : PromiseSetup.Pending)

structure PageState where
  /-- Ordered calls shared with the browser recorder at synchronous module return. -/
  calls : Array String := #[]
  events : PageEvents := {}
  dom : DOM.State := {}
  reactRoot : ReactRoot.State := {}
  memory : TypedArrays.Memory := { littleEndian := true }
  channels : MessageChannels.State := {}
  mutationObservers : MutationObserver.State := {}
  errorMessages : Array JSString := #[]
  microtasks : Array Nat := #[]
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

def tracePortAssignment (s : PageState) (assignment : HostResult × MessageChannels.State) :
    HostResult × PageState :=
  let (result, channels) := assignment
  let calls := match result with
    | .ret _ => s.calls.push "onmessage"
    | _ => s.calls
  (result, { s with channels, calls })

def propertyName (key : String) : WVal := .prim (.str key)

def bindStep (s : PageState) (next : BoundFunctions.Next) : Request × PageState :=
  let (request, pending, boundFunctions) := next
  (request, {s with boundFunctions, pending := pending.toList.map .bind ++ s.pending})

def continueWith {α : Type} (wrap : α → Continuation) (s : PageState)
    (next : Request × Option α) : Request × PageState :=
  match next.2 with
  | none => (next.1, s)
  | some pending => (next.1, {s with pending := wrap pending :: s.pending})

def mutationObserverStep (s : PageState) (next : MutationObserver.Next) : Request × PageState :=
  let (request, pending, mutationObservers) := next
  continueWith .mutationObserver {s with mutationObservers} (request, pending)

def promiseStep (s : PageState) (next : PromiseSetup.Next) : Request × PageState :=
  let (request, pending, promises) := next
  continueWith .promise {s with promises} (request, pending)

def startPromise (msg : Told) (s : PageState) : Option (Request × PageState) := do
  let .host fn receiver args construct := msg | none
  return promiseStep s (← PromiseSetup.start fn receiver args construct s.promises)

def eventRequest (s : PageState) (result : EventTarget.EventStep × EventTarget.State) : Request × PageState :=
  let s := {s with events := {s.events with toState := result.2}}
  match result.1 with
  | .finish request => (request, s)
  | .read r => (.get r.options (propertyName r.member), {s with pending := .eventOptions r :: s.pending})

def addListener (s : PageState) (receiver : WVal) (args : List WVal) (kind : String)
    (option : Lean.Json) : Request × PageState :=
  let (step, listeners) := EventTarget.listenerCall eventTargetKind (BoundFunctions.identities s.boundFunctions)
    false receiver args s.events.toState
  let s := if listeners.calls.size == s.events.calls.size then s
    else {s with events := {s.events with arguments := s.events.arguments.push ⟨kind, option⟩}}
  eventRequest s (step, listeners)

def regexFlags (read : RegexRead) (s : PageState) : List Char → Request × PageState
  | flag :: rest =>
    (.prim (.regExpGet (.flag flag)) [read.receiver], {s with pending := .regexFlag read flag rest :: s.pending})
  | [] =>
    match regexpSearch read.source read.flags read.input with
    | some result => (.done (.prim (.bool result)), s)
    | none => (.unknown "unsupported regular expression or input to RegExp.test", s)

/-- Object.is compares primitive payloads using SameValue and preserves identity
for objects handed to the host. Opaque host values require a separate identity witness. -/
def objectIs : WVal → WVal → Option Bool
  | .prim x, .prim y => (CoreJS.sameValue x.val y.val).toOption
  | .handle x, .handle y => some (x == y)
  | .handle _, .prim _ | .prim _, .handle _ => some false
  | _, _ => none

def deploymentCall (deployment : Deployment) (fn : String) (self : Primitive)
    (args : List Primitive) (s : PageState) : HostResult × PageState :=
  match fn, self, args with
  | "import()", _, [.str specifier] =>
    match specifier.toString? with
    | some target => (.ret .undef, {s with imports := s.imports.push target})
    | none => (.unknown "ill-formed dynamic import specifier", s)
  | "%Math.random%", _, [] =>
    match deployment.random[s.randomConsumed]? with
    | some draw => (.ret (.num (Float.ofBits draw.bits)), {s with randomConsumed := s.randomConsumed + 1, calls := s.calls.push "Math.random"})
    | none => (.unknown "Math.random exhausted the deployment input", s)
  | "Number.prototype.toString", .num n, [.num radix] =>
    if radix == 36 then
      match deployment.random.find? (fun draw => draw.bits == n.toBits) with
      | some draw => (.ret (.str draw.radix36), s)
      | none => (.unknown "no radix-36 observation for these Number bits", s)
    else (.unknown "unsupported Number.toString radix", s)
  | _, _, _ =>
    ((primitiveCall fn self args).getD (.unknown s!"unimplemented host function {fn}"), s)

/-- Window, Document and CSSOM members the pinned Chromium deployment observed. -/
def domFeatures : DOM.Features := {
  window := [("Element", .interfaceObject), ("AnimationEvent", .interfaceObject),
    ("TransitionEvent", .interfaceObject), ("CompositionEvent", .presence true), ("TextEvent", .presence true),
    ("netscape", .presence false), ("top", .presence true), ("showOpenFilePicker", .presence true),
    ("ResizeObserver", .presence true)]
  document := [("oninput", true), ("ontouchend", false), ("documentMode", false)]
  inlineStyle := [("animation", true), ("WebkitAnimation", true), ("transition", true),
    ("WebkitTransition", true), ("MozAnimation", false), ("MozTransition", false)]
  nativeReplaceChildren := true }
@[expose] def basePage (deployment : Deployment) : World where
  σ := PageState
  init := {}
  errorRealm := some .chromium
  hostRef := fun r s =>
    ((embeddingRead r).map (·, s)).orElse fun _ => do
      if let .property owner key := r then
        if let some value := s.mutationObservers.ref owner key then return (value, s)
        if let some value := s.finalizationRegistries.ref owner key then return (value, s)
        if let some value := TypedArrays.read s.memory owner key then return (value, s)
        if let some value := MessageChannels.portRef s.channels owner key then
          return (value, {s with calls := s.calls.push key})
      (DOM.read domFeatures s.dom r).map (·, s)
  integerElement := fun backing index s => TypedArrays.element s.memory backing index
  hostSet := fun owner key value s =>
    match TypedArrays.write owner key value s.memory with
    | some (result, memory) => some (result, {s with memory})
    | none =>
      ((DOM.write s.dom owner key value).map fun (result, dom) => (result, {s with dom})).orElse fun _ =>
        match MessageChannels.setPrimitive s.channels owner key value with
        | some assignment => some (tracePortAssignment s assignment)
        | none => (ReactRoot.setExpandoPrimitive deployment s.reactRoot owner key value).map fun (result, reactRoot) =>
          (result, {s with reactRoot})
  hostSetHandle := fun owner key handle callable s =>
    match MessageChannels.setHandle s.channels owner key handle callable with
    | some assignment => some (tracePortAssignment s assignment)
    | none => (ReactRoot.setExpandoHandle deployment s.reactRoot owner key handle callable).map fun (result, reactRoot) =>
        (result, {s with reactRoot})
  hostGetValue := fun owner key s =>
    let text : Option String := match owner, key with
      | "window", "EXCALIDRAW_ASSET_PATH" => some "/"
      | Object.setPrototypeOfHandle, "name" => some "setPrototypeOf"
      | _, _ => none
    ((text.map fun value => WVal.prim (.str value)).orElse fun _ =>
      (DOM.readValue s.dom owner key).orElse fun _ =>
      (BoundFunctions.read s.boundFunctions owner key).orElse fun _ =>
      ((MessageChannels.getHandler s.channels owner key).orElse fun _ => ReactRoot.getExpando deployment s.reactRoot owner key).orElse
        fun _ => HostErrors.read s.errorMessages owner key).map (·, s)
  globalTypeof := fun n s =>
    let type :=
      if ["require", "DO_NOT_EXPORT_CRC", "Buffer", "define", "exports", "module", "global",
          "setImmediate", "__REACT_DEVTOOLS_GLOBAL_HOOK__"].contains n then some "undefined"
      else DOM.globalTypeof domFeatures n
    type.map fun t => (.ret (.str t), s)
  hostObject := fun name =>
    if HostPremises.mapIteratorFunctions.contains name || name == IntrinsicName.arrayPrototypeSlice || HostPremises.windowFeatureFunctions.contains name || BoundFunctions.isIdentity name || PromiseSetup.isResolver name || ["window", "document", "root", "location", "navigator", "performance", "%Math.clz32%", IntrinsicName.object, Object.assignHandle,
        CoreJS.Promise.identity, "AbortController", "requestAnimationFrame", Array.prototypeAtHandle].contains name ||
        name == Object.setPrototypeOfHandle || (CollectionKind.ofHostHandle? name).isSome then
      some { identity := name }
    else if MutationObserver.isObserverIdentity name || name == MutationObserver.observe then
      some { identity := name }
    else if FinalizationRegistry.isIdentity name || name == IntrinsicName.finalizationRegistry then
      some { identity := name }
    else ((MessageChannels.identity? name).orElse fun _ => DOM.hostObject domFeatures name).orElse fun _ => HostErrors.identity? name
  hostTypeof := fun n =>
      if BoundFunctions.isIdentity n || PromiseSetup.isResolver n || n.startsWith "callable proxy " || n == "Error.captureStackTrace" ||
          (errorRealmConstructor? n).isSome || HostPremises.mapIteratorFunctions.contains n || n == IntrinsicName.arrayPrototypeSlice then some "function"
      else if n == "root" || MutationObserver.isObserverIdentity n || FinalizationRegistry.isIdentity n || n.startsWith "object proxy " ||
          ((MessageChannels.identity? n).isSome || (HostErrors.identity? n).isSome) then some "object"
      else DOM.hostTypeof domFeatures n
  hostInObject := fun n => DOM.canObserveIn n
  hostIn := fun owner key s =>
    (DOM.inProperty domFeatures s.dom owner key).map (·, s)
  step := deploymentCall deployment
  talk := fun msg s =>
    if let some next := startPromise msg s then next else
    if let some (request, memory) := TypedArrays.talk msg s.memory then
      let s := {s with memory}
      match request with
      | .newIntegerView .. => (request, {s with pending := .forward :: s.pending})
      | _ => (request, s)
    else
    if let some (request, dom) := DOM.talk msg s.dom then
      let calls := if dom.canvasImage.contexts.size != s.dom.canvasImage.contexts.size then
        s.calls.push "getContext" else s.calls
      (request, {s with dom, calls})
    else if let some (request, channels) := MessageChannels.talk msg s.channels then
      (request, {s with channels, calls := s.calls.push "MessageChannel"})
    else if let some next := MutationObserver.start (fun name => name == "root" || DOM.isNode s.dom name) msg s.mutationObservers then
      mutationObserverStep s next
    else if let some (request, callback) := FinalizationRegistry.start msg then
      (request, {s with pending := .finalizationRegistry callback :: s.pending})
    else
    if let some next := RegExpMatch.start msg then continueWith .regexMatch s next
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
    | .host "queueMicrotask" (.prim .undef) [.handle handle] false
    | .host "queueMicrotask" (.host "window") [.handle handle] false =>
      (.prim .valueTypeof [.handle handle], {s with pending := .enqueueMicrotask handle :: s.pending})
    | .host "%TypedArray%" _ _ _ =>
      (.throw (.error .type "TypedArray is not directly constructible"), s)
    | .host Object.isHandle _ args false =>
      match objectIs (args.getD 0 (.prim .undef)) (args.getD 1 (.prim .undef)) with
      | some b => (.done (.prim (.bool b)), s)
      | none => (.unknown "Object.is requires known JavaScript identities", s)
    | .host "Date.now" _ [] false =>
      match deployment.now[s.nowConsumed]? with
      | none => (.unknown "Date.now exhausted the deployment input", s)
      | some ms => (.done (.prim (.num (Float.ofNat ms))), {s with nowConsumed := s.nowConsumed + 1, calls := s.calls.push "Date.now"})
    | .host "encodeURIComponent" _ [.prim (.str input)] false => (encodeComponent input, s)
    | .host "RegExp.prototype.test" self@(.handle _) [.prim (.str text)] false =>
      (.get self (propertyName "exec"), {s with pending := .regexExec ⟨self, text, "", ""⟩ :: s.pending})
    | .host "String.prototype.toLocaleUpperCase" (.prim (.str text)) [] false =>
      match asciiLocaleUpperCase text with
      | some upper => (.done (.prim (.str upper)), s)
      | none => (.unknown "toLocaleUpperCase requires locale-independent ASCII", s)
    | .host "String.prototype.toLocaleUpperCase" _ _ _ =>
      (.unknown "unsupported toLocaleUpperCase receiver or arguments", s)
    -- The pinned HTML installs this unique root before importing the module graph.
    -- DOM operations that could remove or rename it require a world transition.
    | .host "Document.prototype.getElementById" (.host "document") [.prim (.str key)] false =>
      if key == "root" then (.done (.host "root"), s)
      else (.unknown "document.getElementById queries another element", s)
    | .host "EventTarget.prototype.addEventListener" self args false =>
      (.prim .valueTypeof [args.getD 1 (.prim .undef)], {s with calls := s.calls.push "addEventListener", pending := .listenerKind self args :: s.pending})
    | .host "EventTarget.prototype.removeEventListener" self args false =>
      eventRequest {s with calls := s.calls.push "removeEventListener"}
        (EventTarget.listenerCall eventTargetKind (BoundFunctions.identities s.boundFunctions)
          true self args s.events.toState)
    | .host "Proxy" _ [target@(.handle _), handler@(.handle _)] true =>
      (.prim .valueTypeof [target], {s with pending := .proxyType target handler :: s.pending})
    | .host Object.assignHandle _ args false =>
      match ObjectAssign.start args with
      | some next => continueWith .objectAssign s next
      | none => (.unknown "unimplemented host function %Object.assign%", s)
    -- The deployment checks String.prototype has no own Symbol.split before entry.
    -- The evaluator stops on writes it cannot model to the opaque String.prototype.
    | .host "String.prototype.split" receiver args false =>
      (.prim .stringSplit [receiver, args.headD (.prim .undef), args[1]?.getD (.prim .undef)],
        {s with pending := .forward :: s.pending})
    | .host "Set.prototype.forEach" receiver args false => continueWith .setIteration s (SetMethods.start receiver args)
    | .host "Array.prototype.sort" receiver (compareFn :: _) false =>
      match deployment.arraySorts[s.arraySortsConsumed]? with
      | some observation =>
        (.prim (.replayArraySort observation.property observation.keys observation.order) [receiver, compareFn],
          {s with pending := .forward :: s.pending, arraySortsConsumed := s.arraySortsConsumed + 1})
      | none => (.prim .sortNumericTuples [receiver, compareFn], {s with pending := .forward :: s.pending})
    | .host Function.prototypeApplyHandle target [thisArg, arrayLike] false =>
      let hostCallable := fun name =>
        [Object.assignHandle, "%String.fromCharCode%"].contains name ||
          (BoundFunctions.identities s.boundFunctions).contains name
      continueWith .apply s (ApplyArrayLike.start hostCallable target thisArg arrayLike)
    | .host Function.prototypeCallHandle fn (thisArg :: args) false =>
      (.call fn thisArg args, {s with pending := .forward :: s.pending})
    | .host "Object.prototype.hasOwnProperty" self [(.prim (.str k))] false =>
      match k.toString? with
      | some key => (.stringKeys self, {s with pending := .hasOwn key :: s.pending})
      | none => (.unknown "a property key contains an isolated UTF-16 surrogate", s)
    | .host "%Object.entries%" _ args false =>
      match OwnEnumeration.start .entries args with
      | some next => continueWith .ownEnumeration s next
      | none => (.unknown "unimplemented host function %Object.entries%", s)
    | .host "%Object.keys%" _ args false =>
      match OwnEnumeration.start .keys args with
      | some next => continueWith .ownEnumeration s next
      | none => (.unknown "unimplemented host function %Object.keys%", s)
    | .host "%Object.values%" _ args false =>
      match OwnEnumeration.start .values args with
      | some next => continueWith .ownEnumeration s next
      | none => (.unknown "unimplemented host function %Object.values%", s)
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
      else if fn == "Array.prototype.includes" then
        match ArrayIncludes.start self args with
        | some result => continueWith .arrayIncludes s result
        | none => (.unknown "unsupported Array.prototype.includes arguments", s)
      else if let some next := ArrayCallbacks.start fn self args then continueWith .arrayCallbacks s next
      else if let some next := ArrayConcat.start fn self args then continueWith .arrayConcat s next
      else if let some next := ArrayPush.start fn self args then continueWith .arrayPush s next
      else if let some next := ArraySlice.start fn self args then continueWith .arraySlice s next
      else if let some next := ArraySequence.start fn self args then continueWith .arraySequence s next
      else if let some next := ArrayFlat.start fn self args then continueWith .arrayFlat s next else
      match ([("%Object.create%", Prim.create),
              ("%Object.defineProperty%", Prim.defineProperty),
              ("%Object.getOwnPropertyDescriptor%", Prim.getOwnPropertyDescriptor),
              ("%Object.getPrototypeOf%", Prim.getPrototypeOf),
              (Object.setPrototypeOfHandle, Prim.setPrototypeOf)] : List _).lookup fn with
      | some op => (.prim op args, {s with pending := .forward :: s.pending})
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
      | .enqueueMicrotask handle :: rest =>
        let callable := match v with
          | .prim (.str kind) => kind == "function"
          | _ => false
        if callable then (.done (.prim .undef), {s with calls := s.calls.push "queueMicrotask", microtasks := s.microtasks.push handle, pending := rest})
        else (.unknown "queueMicrotask needs a callable", {s with pending := rest})
      | .listenerKind self args :: rest =>
        match v with
        | .prim (.str name) =>
          let s := {s with pending := rest}
          let kind := toString name
          match (args[2]? : Option WVal) with
          | none => addListener s self args kind (.str "omitted")
          | Option.some (WVal.prim Primitive.undef) => addListener s self args kind (.str "undefined")
          | Option.some (WVal.prim Primitive.null) => addListener s self args kind (.str "null")
          | Option.some (WVal.prim (Primitive.bool b)) => addListener s self args kind (.bool b)
          | Option.some option => (.prim .valueTypeof [option], {s with pending := .optionKind self args kind :: rest})
        | _ => (.unknown "invalid listener typeof result", s)
      | .optionKind self args kind :: rest =>
        match v with
        | .prim (.str name) => addListener {s with pending := rest} self args kind (.str (toString name))
        | _ => (.unknown "invalid options typeof result", s)
      | .ownEnumeration pending :: rest =>
        continueWith .ownEnumeration {s with pending := rest} (OwnEnumeration.resume pending (.value v))
      | .arrayCallbacks p :: rest => continueWith .arrayCallbacks {s with pending := rest} (ArrayCallbacks.resume p v)
      | .arrayConcat p :: rest => continueWith .arrayConcat {s with pending := rest} (ArrayConcat.resume p v)
      | .arrayPush p :: rest => continueWith .arrayPush {s with pending := rest} (ArrayPush.resume p v)
      | .arraySlice p :: rest => continueWith .arraySlice {s with pending := rest} (ArraySlice.resume p v)
      | .arraySequence p :: rest => continueWith .arraySequence {s with pending := rest} (ArraySequence.resume p v)
      | .arrayFlat p :: rest => continueWith .arrayFlat {s with pending := rest} (ArrayFlat.resume p v)
      | .arrayIncludes p :: rest => continueWith .arrayIncludes {s with pending := rest} (ArrayIncludes.resume p (.value v))
      | .setIteration p :: rest => continueWith .setIteration {s with pending := rest} (SetMethods.resume p (.value v))
      | .regexExec r :: rest =>
        if v matches .host "RegExp.prototype.exec" then
          (.get r.receiver (propertyName "lastIndex"), {s with pending := .regexIndex r :: rest})
        else (.unknown "RegExp.test with a replaced exec", s)
      | .regexMatch p :: rest => continueWith .regexMatch {s with pending := rest} (RegExpMatch.resume p v)
      | .regexIndex r :: rest =>
        if (match v with | .prim (.num n) => n == 0 | _ => false) then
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
      | .hasOwn k :: rest => (.done (.prim (.bool (keys.contains k))), {s with pending := rest})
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
      | _ :: rest => (.throw v, {s with pending := rest})
      | [] => (.unknown "unexpected host throw", s)
    | .run code part .. => (.unknown s!"opaque unit {code}, part {part}", s)
    | .host fn .. => (.unknown s!"unimplemented host constructor {fn}", s)

def pageWindow (origin : String) (deployment : Deployment) : WindowEnvironment :=
  { deployment.window with origin := some origin }

@[expose] def page (origin : String) (deployment : Deployment) : World :=
  startupWorld (pageWindow origin deployment) (basePage deployment)

/-- Discharge a single lookup in this deployment model. This uses the page's
declared binding data; the browser integration checks it independently. -/
def nativeCollectionAt? (origin : String) (deployment : Deployment) (k : CollectionKind)
    (t : (page origin deployment).σ) :
    Option (PLift ((page origin deployment).hostRef (.binding k.global) t = some (.identity k.identity, t))) :=
  if h : startupFacts.refs.lookup (.binding k.global) = some (.identity k.identity) then
    some ⟨by simp [page, startupWorld, HostPremises.specialize, h]⟩
  else none

def pageEvidence (origin : String) (deployment : Deployment) :
    Except String (PLift (HostPromise.Worlds promises (page origin deployment))) :=
  HostPromise.admitObservations (startupFacts.satisfied_specialize ((pageWindow origin deployment).specialize (basePage deployment))) promises

end EditorInit

end

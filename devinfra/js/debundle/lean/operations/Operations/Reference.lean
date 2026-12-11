module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Flat
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.HostCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.SetForEach
public import EsmSplit.CoreJS.Runtime.ECMAScript.Date.Now
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Apply
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Bind
public import EsmSplit.CoreJS.Runtime.ECMAScript.Math.Random
public import EsmSplit.CoreJS.Runtime.ECMAScript.NativeCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Assign
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.OwnEnumeration
public import EsmSplit.CoreJS.Runtime.ECMAScript.PrimitiveCalls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Setup
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp.Test
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations
public import EsmSplit.CoreJS.Runtime.Web.DOM
public import EsmSplit.CoreJS.Runtime.Web.EventTarget
public import EsmSplit.CoreJS.Runtime.Web.MessageChannels
public import Lean.Data.Json

public section

/-! Where a run of the original stops, in one concrete world, to report how
much of each accepted move the guarantee covers. A move's guarantee says
nothing about effects after the source stops (`StopEquivalent`), so a moved
unit that runs after this world's stop has no modeled behavior in this world.
A normal run in a world admitted by the selected promises can also certify
startup completion. -/

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior (CheckedLink run_after_link)

private inductive ReferencePending where
  | forward
  | eventOptions (read : EventTarget.OptionsRead)
  | enqueueMicrotask (callback : WVal)
  | typedArrayCopy
  | array (pending : ArrayHostCalls.Pending)
  | arrayFlat (pending : ArrayFlat.Pending)
  | apply (pending : ApplyArrayLike.Pending)
  | bind (pending : BoundFunctions.Pending)
  | assign (pending : ObjectAssign.Pending)
  | regexTest (pending : RegExpTest.Pending)
  | ownEnumeration (pending : OwnEnumeration.Pending)
  | promise (pending : PromiseSetup.Pending)
  | setIteration (pending : SetMethods.Pending)

private structure ReferenceState where
  memory : TypedArrays.Memory := { littleEndian := true }
  dom : DOM.State := {}
  events : EventTarget.State := {}
  channels : MessageChannels.State := {}
  promises : PromiseSetup.State := {}
  boundFunctions : BoundFunctions.State := {}
  nowConsumed : Nat := 0
  errorMessages : Array JSString := #[]
  /-- Callbacks retained for the microtask checkpoint after synchronous startup. -/
  microtasks : Array WVal := #[]
  randomConsumed : Nat := 0
  pending : List ReferencePending := []

/-- Keep an outer step pending while a getter or target makes nested host requests. -/
private def referenceRequest (state : ReferenceState) (request : Request)
    (pending : ReferencePending := .forward) : Request × ReferenceState :=
  match request with
  | .done _ | .throw _ | .unknown _ => (request, state)
  | _ => (request, { state with pending := pending :: state.pending })

private def referenceTypedArray (state : ReferenceState) (request : Request)
    (memory : TypedArrays.Memory) : Request × ReferenceState :=
  let state := { state with memory }
  match request with
  | .numericArray _ => referenceRequest state request .typedArrayCopy
  | _ => referenceRequest state request

private def referenceContinue (state : ReferenceState) (wrap : α → ReferencePending)
    (next : Request × Option α) :
    Request × ReferenceState :=
  match next with
  | (request, some pending) => referenceRequest state request (wrap pending)
  | (request, none) => (request, state)

private def referencePromise (state : ReferenceState) (next : PromiseSetup.Next) :
    Request × ReferenceState :=
  let (request, pending, promises) := next
  referenceContinue { state with promises } .promise (request, pending)

private def referenceBind (state : ReferenceState) (next : BoundFunctions.Next) : Request × ReferenceState :=
  let (request, pending, boundFunctions) := next
  referenceContinue { state with boundFunctions } .bind (request, pending)

private def fromCharCodeIdentity : String := "%String.fromCharCode%"

private def referenceCallable (name : String) : Bool :=
  ArrayHostCalls.recognizes name || name == "Array.prototype.flat" ||
  name == fromCharCodeIdentity || name == Function.prototypeApplyHandle || name == Object.assignHandle ||
    name == RegExpTest.identity || PromiseSetup.isResolver name ||
    [Promise.identity, Promise.resolve, Promise.reject, Promise.prototypeThen, Promise.prototypeCatch].contains name ||
    (NativePrimitiveCalls.numericCall name []).isSome || name == "Set.prototype.forEach" ||
    (OwnEnumeration.kindFor name).isSome ||
    (NativeCalls.request? name (.prim .undef) []).isSome

private def windowEventTargetKind (dom : DOM.Features) : String → Option EventTarget.TargetKind
  | "window" => some .window
  | "document" => some .document
  | name => if dom.isDocumentElement name then some .other else none

private def referenceEventStep (state : ReferenceState)
    (result : EventTarget.EventStep × EventTarget.State) : Request × ReferenceState :=
  let state := { state with events := result.2 }
  match result.1 with
  | .finish request => (request, state)
  | .read read => referenceRequest state (.get read.options (.prim (.str read.member))) (.eventOptions read)

private def referenceResponse (state : ReferenceState) (reply : Told)
    (forwarded : Request) : Request × ReferenceState :=
  match state.pending with
  | .eventOptions read :: rest =>
    let state := { state with pending := rest }
    match reply with
    | .value value => referenceEventStep state (read.resume value state.events)
    | _ => (forwarded, state)
  | .enqueueMicrotask callback :: rest =>
    let state := { state with pending := rest }
    match reply with
    | .value (.prim (.str "function")) =>
      (.done (.prim .undef), { state with microtasks := state.microtasks.push callback })
    | .value (.prim (.str _)) => (.throw (.error .type "queueMicrotask callback is not a function"), state)
    | .value _ => (.unknown "unexpected queueMicrotask callback type", state)
    | _ => (forwarded, state)
  | .apply pending :: rest =>
    referenceContinue { state with pending := rest } .apply (ApplyArrayLike.resume pending reply)
  | .bind pending :: rest =>
    referenceBind { state with pending := rest } (BoundFunctions.resume state.boundFunctions pending reply)
  | .assign pending :: rest =>
    referenceContinue { state with pending := rest } .assign (ObjectAssign.resume pending reply)
  | .regexTest pending :: rest =>
    let state := { state with pending := rest }
    match reply with
    | .value value => referenceContinue state .regexTest (RegExpTest.resume pending value)
    | _ => (forwarded, state)
  | .ownEnumeration pending :: rest =>
    referenceContinue { state with pending := rest } .ownEnumeration (OwnEnumeration.resume pending reply)
  | .setIteration pending :: rest =>
    referenceContinue { state with pending := rest } .setIteration (SetMethods.resume pending reply)
  | .typedArrayCopy :: rest =>
    (forwarded, { state with pending := rest, memory := { state.memory with pendingCopy := none } })
  | .array pending :: rest =>
    referenceContinue { state with pending := rest } .array (ArrayHostCalls.resume pending reply forwarded)
  | .arrayFlat pending :: rest =>
    let state := { state with pending := rest }
    match reply with
    | .value value => referenceContinue state .arrayFlat (ArrayFlat.resume pending value)
    | _ => (forwarded, state)
  | .promise pending :: rest =>
    let state := { state with pending := rest }
    match reply with
    | .value value => referencePromise state (PromiseSetup.resume pending value state.promises)
    | .threw value => referencePromise state (PromiseSetup.threw pending value state.promises)
    | _ => (forwarded, state)
  | .forward :: rest => (forwarded, { state with pending := rest })
  | [] => (forwarded, state)

private def referenceTalk (withWindow : Bool) (dom : DOM.Features) (now : Array Nat) (message : Told) (state : ReferenceState) :
    Request × ReferenceState :=
  match message with
  | .value value => referenceResponse state message (.done value)
  | .threw value => referenceResponse state message (.throw value)
  | .keys _ => referenceResponse state message (.unknown "unexpected own-key snapshot")
  | .setEntry _ => referenceResponse state message (.unknown "unexpected Set iteration entry")
  | .numbers _ =>
    match state.pending, TypedArrays.talk message state.memory with
    | .typedArrayCopy :: rest, some (request, memory) =>
      referenceTypedArray { state with pending := rest } request memory
    | _, _ => (.unknown "unexpected typed-array snapshot", state)
  | .host "Array.prototype.sort" receiver (comparator :: _) false =>
    referenceRequest state (.prim .sortDistinctStringRecords [receiver, comparator])
  | .host "Set.prototype.forEach" receiver args false =>
    referenceContinue state .setIteration (SetMethods.start receiver args)
  | .host "Array.prototype.includes" receiver args false =>
    match ArrayHostCalls.start ArrayHostCalls.includesIdentity receiver args with
    | some next => referenceContinue state .array next
    | none => (.unknown "Array.includes requires one search argument", state)
  | .host Function.prototypeApplyHandle target args false =>
    let callable := fun name => referenceCallable name || (BoundFunctions.identities state.boundFunctions).contains name
    referenceContinue state .apply (ApplyArrayLike.start callable target
      (args.headD (.prim .undef)) (args[1]?.getD (.prim .undef)))
  | .host Function.prototypeBindHandle target args false =>
    referenceBind state (BoundFunctions.start state.boundFunctions target args)
  | .host Error.identity _ [.prim (.str message)] false =>
    let (request, errorMessages) := HostErrors.call state.errorMessages message
    (request, { state with errorMessages })
  | .host "encodeURIComponent" _ [.prim (.str text)] false =>
    (NativePrimitiveCalls.encodeComponent text, state)
  | .host "String.prototype.toLocaleUpperCase" (.prim (.str text)) [] false =>
    match NativePrimitiveCalls.asciiLocaleUpperCase text with
    | some upper => (.done (.prim (.str upper)), state)
    | none => (.unknown "toLocaleUpperCase requires locale-independent ASCII", state)
  | .host Object.assignHandle _ args false =>
    match ObjectAssign.start args with
    | some next => referenceContinue state .assign next
    | none => (.unknown "Object.assign needs a modeled target object", state)
  | .host "Date.now" _ _ false =>
    if withWindow then
      let (request, nowConsumed) := DateNow.step now state.nowConsumed
      (request, { state with nowConsumed })
    else (.unknown "host function Date.now", state)
  | .host "queueMicrotask" (.prim .undef) args false
  | .host "queueMicrotask" (.host "window") args false =>
    if withWindow then
      let callback := args.headD (.prim .undef)
      referenceRequest state (.prim .valueTypeof [callback]) (.enqueueMicrotask callback)
    else (.unknown "host function queueMicrotask", state)
  | .host fn receiver args false =>
    if let some request := BoundFunctions.call? state.boundFunctions fn args then
      referenceRequest state request
    else if withWindow && (fn == "EventTarget.prototype.addEventListener" || fn == "EventTarget.prototype.removeEventListener") then
      referenceEventStep state (EventTarget.listenerCall (windowEventTargetKind dom) (BoundFunctions.identities state.boundFunctions)
        (fn == "EventTarget.prototype.removeEventListener") receiver args state.events)
    else if let some kind := OwnEnumeration.kindFor fn then
      match OwnEnumeration.start kind args with
      | some next => referenceContinue state .ownEnumeration next
      | none => (.unknown s!"{fn} needs a modeled object", state)
    else if let some next := RegExpTest.start message then referenceContinue state .regexTest next
    else if let some next := ArrayFlat.start fn receiver args then referenceContinue state .arrayFlat next
    else if let some next := ArrayHostCalls.start fn receiver args then referenceContinue state .array next
    else referenceRequest state ((NativeCalls.request? fn receiver args).getD (.unknown s!"host function {fn}"))
  | .host fn _ _ true =>
    match TypedArrays.talk message state.memory with
    | some (request, memory) => referenceTypedArray state request memory
    | none =>
      let channel := if withWindow then MessageChannels.talk message state.channels else none
      match channel with
      | some (request, channels) => (request, { state with channels })
      | none => (.unknown s!"host constructor {fn}", state)
  | _ => (.unknown "opaque code", state)

/-- A concrete reference realm with little-endian integer typed arrays.
Window deployments also use the shared DOM, EventTarget, and MessageChannel models.
Specializing with the selected promises supplies the ambient bindings. -/
def referenceWorld (withWindow : Bool := false) (dom : DOM.Features := {})
    (random : Array RandomDraw := #[]) (now : Array Nat := #[]) : World where
  σ := ReferenceState
  init := {}
  hostRef := fun ref state =>
    let property := match ref with
      | .property receiver key => (TypedArrays.read state.memory receiver key).orElse fun _ =>
        if withWindow then MessageChannels.portRef state.channels receiver key else none
      | _ => none
    (property.orElse fun _ =>
      if withWindow then DOM.read dom state.dom ref else none).map (·, state)
  integerElement := fun backing index state => TypedArrays.element state.memory backing index
  hostSet := fun receiver key value state =>
    match TypedArrays.write receiver key value state.memory with
    | some (result, memory) => some (result, { state with memory })
    | none => do
      guard withWindow
      match DOM.write state.dom receiver key value dom with
      | some (result, next) => return (result, { state with dom := next })
      | none =>
        let (result, channels) ← MessageChannels.setPrimitive state.channels receiver key value
        return (result, { state with channels })
  hostSetHandle := fun receiver key handle callable state => do
    guard withWindow
    match DOM.writeExpando dom state.dom receiver key (.handle handle) with
    | some (result, next) => return (result, { state with dom := next })
    | none =>
      let (result, channels) ← MessageChannels.setHandle state.channels receiver key handle callable
      return (result, { state with channels })
  hostObject := fun name =>
    if name == Array.prototypeAtHandle || BoundFunctions.isIdentity name || referenceCallable name then some { identity := name }
    else (HostErrors.identity? name).orElse fun _ =>
      if withWindow then
        (DOM.hostObject dom name).orElse fun _ => MessageChannels.identity? name
      else none
  hostTypeof := fun name =>
    if PromiseSetup.isResolver name || BoundFunctions.isIdentity name then some "function"
    else if (HostErrors.identity? name).isSome then some "object"
    else if withWindow then
      (DOM.hostTypeof dom name).orElse fun _ => (MessageChannels.identity? name).map fun _ => "object"
    else none
  hostGetValue := fun owner key state =>
    if owner == Object.setPrototypeOfHandle && key == "name" then some (.prim (.str "setPrototypeOf"), state)
    else ((BoundFunctions.read state.boundFunctions owner key).orElse fun _ =>
      (HostErrors.read state.errorMessages owner key).orElse fun _ =>
        if withWindow then
          (DOM.readValue state.dom owner key dom).orElse fun _ => MessageChannels.getHandler state.channels owner key
        else none).map (·, state)
  hostInObject := fun name => withWindow && DOM.canObserveIn name dom
  hostIn := fun receiver key state =>
    if withWindow then
      (DOM.inProperty dom state.dom receiver key).map (·, state)
    else none
  step := fun fn receiver args state =>
    match fn, receiver, args with
    -- CoreJS has allocated the Promise. Only the request is synchronous.
    | "import()", .undef, [.str _] => (.ret .undef, state)
    | _, _, _ =>
      let observed := if withWindow then RandomDraw.step random state.randomConsumed fn receiver args else none
      match observed with
      | some (result, randomConsumed) => (result, { state with randomConsumed })
      | none => ((NativePrimitiveCalls.primitiveCall fn receiver args).getD (.unknown s!"host function {fn}"), state)
  globalTypeof := fun name state =>
    let observed := if withWindow then DOM.globalTypeof dom name else none
    some (observed.map (fun value => .ret (.str value)) |>.getD (.unknown s!"typeof {name}"), state)
  talk := fun message state =>
    let promise := match message with
      | .host fn receiver args construct => PromiseSetup.start fn receiver args construct state.promises
      | _ => none
    match promise with
    | some next => referencePromise state next
    | none =>
      if withWindow then
        match DOM.talk message state.dom dom with
        | some (request, next) => (request, { state with dom := next })
        | none => referenceTalk withWindow dom now message state
      else referenceTalk withWindow dom now message state

inductive Stop where
  /-- The evaluator reached unsupported code or the reference world declined a request. -/
  | unknown (reason : UnknownReason)
  /-- The unit exceeded the evaluation bound. -/
  | fuel
  /-- The unit modified an object the world seals (`World.sealed`). -/
  | violated (promise : String)

inductive Ending where
  | normal
  | threw (unit position : Nat)
  /-- `unit` stopped at schedule `position`. -/
  | stopped (stop : Stop) (unit position : Nat)
  /-- The run did not finish within the wall-clock budget. -/
  | budget

private def Stop.report : Stop → String × String
  | .unknown reason =>
    let cause := match reason with
      | .world _ | .unansweredHostRef _ => "reference-world"
      | .model _ => "model"
    (cause, reason.message)
  | .fuel => ("fuel", "the evaluation bound ran out")
  | .violated promise => ("promise-violated", promise)

/-- The actual linked original completes startup in a modeled world that
satisfies the promises used by the layout checker. -/
def StartupCompletes (promises : List HostPromise) (original : Program) : Prop :=
  ∃ (world : World) (fuel : Nat) (final : State world),
    HostPromise.Worlds promises world ∧ runProgram world [] fuel original = .ok () final

structure ReferenceRun (promises : List HostPromise) (original : Program) where
  ending : Ending
  /-- The schedule position of each linked unit. -/
  positions : Std.HashMap Nat Nat
  units : Nat
  certificate : Except String (PLift (StartupCompletes promises original))

def referenceFuel : Nat :=
  100000

/-- Like the ordinary evaluator, but records the unit on incomplete runs.
The proof that normal completion agrees with the evaluator is erased. -/
private def referenceTrace (w : World) (position : Nat) (units : List LinkedUnit) (s : State w) :
    (ending : Ending) ×' PLift (ending = .normal → ∃ final, runUnits referenceFuel units s = .ok () final) :=
  match units with
  | [] => ⟨.normal, ⟨fun _ => ⟨s, rfl⟩⟩⟩
  | (id, stmt, env) :: rest =>
    match step : runUnit referenceFuel env id stmt s with
    | .ok _ next =>
      let ⟨ending, ⟨complete⟩⟩ := referenceTrace w (position + 1) rest next
      ⟨ending, ⟨fun normal => by
        obtain ⟨final, run⟩ := complete normal
        exact ⟨final, by simpa only [runUnits, M.bind_apply, step] using run⟩⟩⟩
    | .throw _ _ => ⟨.threw id position, ⟨by intro h; cases h⟩⟩
    | .unknown why _ => ⟨.stopped (.unknown why) id position, ⟨by intro h; cases h⟩⟩
    | .fuel => ⟨.stopped .fuel id position, ⟨by intro h; cases h⟩⟩
    | .violated promise => ⟨.stopped (.violated promise) id position, ⟨by intro h; cases h⟩⟩

/-- Run the linked units of `link` in the reference world, unit by unit. A
completed diagnostic run supplies a certificate only if its world is admitted. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World := referenceWorld) : ReferenceRun promises p :=
  let premises := HostPromise.premisesFor promises
  let world := premises.specialize base
  let linked := link.forWorld world []
  let units := unitsOf linked.linked
  let positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let ⟨ending, ⟨complete⟩⟩ := referenceTrace world 0 units linked.ready
  let certificate := match ending with
    | .normal => do
      let ⟨admitted⟩ ← HostPromise.admitObservations (premises.satisfied_specialize base) promises
      return ⟨by
        obtain ⟨final, run⟩ := complete rfl
        exact ⟨world, referenceFuel, final, admitted, (run_after_link referenceFuel linked).trans run⟩⟩
    | .threw _ position => .error s!"reference startup threw at schedule position {position}"
    | .stopped stop _ position => .error s!"reference startup stopped at schedule position {position}: {stop.report.2}"
    | .budget => .error "reference startup exceeded its wall-clock budget"
  { ending, positions, units := units.length, certificate }

/-- `ReferenceRun.of` on a dedicated thread, given up after `budgetMs`
milliseconds. Fuel bounds each loop's turns and the call depth, but not the
total work of nested finite loops (a 1000 × 1000 nest takes about 10 s), so
the wall-clock budget keeps an initialization-time loop from hanging the CLI.
A run given up keeps computing until the process exits (`main` exits
explicitly). The verdict then depends on timing only for runs near the budget. -/
def ReferenceRun.bounded {p : Program} (link : CheckedLink p World.probe []) (budgetMs : Nat)
    (promises : List HostPromise) (base : World := referenceWorld) : IO (ReferenceRun promises p) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (ReferenceRun.of link promises base)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs.toUInt32)
  match ← IO.waitAny [run, timer.map fun _ => none] with
  | some finished => return finished
  | none =>
    let units := unitsOf link.linked
    return { ending := .budget
             positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
             units := units.length
             certificate := .error "reference startup exceeded its wall-clock budget" }

/-- How much of a move the reference run covers. -/
inductive Coverage where
  /-- The run did not stop. -/
  | covered
  /-- Every moved unit completes before the stop. -/
  | before
  /-- No moved unit completes before the stop. -/
  | after
  | straddles
  /-- The run exceeded its budget: where it stops is not known. -/
  | unknown

def Coverage.label : Coverage → String
  | .covered => "covered"
  | .before => "before-stop"
  | .after => "after-stop"
  | .straddles => "straddles-stop"
  | .unknown => "unknown"

/-- Classify the moved linked units `ids`. -/
def ReferenceRun.coverage (run : ReferenceRun promises original) (ids : List Nat) : Coverage :=
  match run.ending with
  | .stopped _ _ stop | .threw _ stop =>
    let positions := ids.filterMap run.positions.get?
    if positions.all (· < stop) then .before
    else if positions.all (· ≥ stop) then .after
    else .straddles
  | .budget => .unknown
  | _ => .covered

/-- The verdict's `reference` field. `locate` names a linked unit's module and ordinal. -/
def ReferenceRun.toJson (run : ReferenceRun promises original) (locate : Nat → Option (String × Nat))
    (world : String := "reference") : Lean.Json :=
  let common : List (String × Lean.Json) :=
    [("world", .str world), ("units", Lean.toJson run.units)]
  let place (unit position : Nat) : List (String × Lean.Json) :=
    [("position", Lean.toJson position)] ++
      match locate unit with
      | some (module, ordinal) => [("module", .str module), ("ordinal", Lean.toJson ordinal)]
      | none => []
  let fields : List (String × Lean.Json) := match run.ending with
    | .normal => [("end", .str "normal")]
    | .threw unit position => [("end", .str "threw")] ++ place unit position
    | .budget => [("end", .str "budget")]
    | .stopped stop unit position =>
      let (cause, reason) := stop.report
      [("end", .str "stopped"), ("cause", .str cause), ("reason", .str reason)] ++ place unit position
  Lean.Json.mkObj (common ++ fields)

end EsmSplit.Approaches.Operations

end

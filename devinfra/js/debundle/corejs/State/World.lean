module

public import CoreJS.Runtime.ECMAScript.Error.Basic

@[expose] public section

/-! The host interface, including observations and conversations with JavaScript. -/

namespace CoreJS

/-- What the world holds of a value: an object only as its position in the list of the objects it was handed
(`Host.handed`), so the world can name no other object. -/
inductive WVal where
  | prim (p : Primitive)
  | wellKnownSymbol (symbol : WellKnownSymbol)
  | handle (k : Nat)
  | error (kind : ErrorKind) (msg : String)
  | host (name : HostIdentity)

/-- The host's recorded comparison keys and selected permutation for a
guarded Array.sort replay. The model rechecks both against its live heap. -/
structure ArraySortObservation where
  property : String
  keys : List (List Nat)
  order : List Nat
  deriving DecidableEq, Repr

/-- The values the evaluator can store on a host object. Only a previously
handed object can cross by reference. Keep its callability with the handle
so a later write cannot leave stale metadata behind. -/
inductive HostWrite where
  | host (id : HostIdentity)
  | prim (value : Primitive)
  | handle (index : Nat) (callable : Bool)

def HostWrite.value : HostWrite → WVal
  | .host id => .host id
  | .prim p => .prim p
  | .handle k _ => .handle k

/-- What the model tells the world: run part `part` of the opaque code `code` (part 0 is a statement, another part a
function the world made or a statement declared), as a call of `callee` with `this` and `args`; call the host value
`fn`; or how the last request ended. -/
inductive Told where
  | run (code part : Nat) (callee this : WVal) (args : List WVal) (construct : Bool)
  /-- A call (`construct`: a `new`) of the host value `fn` that requires a conversation. What it does is the
  world's, which may make requests about the objects it is handed. -/
  | host (fn : HostIdentity) (this : WVal) (args : List WVal) (construct : Bool)
  | value (v : WVal)
  | threw (v : WVal)
  | keys (ks : List String)
  | numbers (values : List Float)
  | setEntry (value : Option WVal)

/-- Local work bounds are independent of machine fuel. Each operation
identifies what the evaluator counts. -/
inductive ResourceOperation where
  | stringReplaceInput | stringReplaceTemplate | stringReplaceSearch | stringReplaceOutput
  | proxyGet | proxySet | proxyOwnKeys
  | forInDepth | arraySnapshot
  | bigintMagnitude | bigintShift | bigintMultiply | bigintExponentiate
  | typedArrayAllocate | typedArrayCopy
  deriving BEq

def ResourceOperation.label : ResourceOperation → String
  | .stringReplaceInput => "string_replace_input"
  | .stringReplaceTemplate => "string_replace_template"
  | .stringReplaceSearch => "string_replace_search"
  | .stringReplaceOutput => "string_replace_output"
  | .forInDepth => "for_in_depth"
  | .arraySnapshot => "array_snapshot"
  | .bigintMagnitude => "bigint_magnitude"
  | .bigintShift => "bigint_shift"
  | .bigintMultiply => "bigint_multiply"
  | .bigintExponentiate => "bigint_exponentiate"
  | .proxyGet => "proxy_get"
  | .proxySet => "proxy_set"
  | .proxyOwnKeys => "proxy_own_keys"
  | .typedArrayAllocate => "typed_array_allocate"
  | .typedArrayCopy => "typed_array_copy"

structure ResourceLimit where
  operation : ResourceOperation
  limit : Nat
  /-- Only for requests whose full size is known before doing the work. -/
  requested : Option Nat := none
  deriving BEq

/-- What the world asks of the model while it runs opaque code. `readVar`, `writeVar` and `initVar` name a binding by
its position in the names of the code (`opaqueNames`); every other request names objects by handle. -/
inductive Request where
  /-- The code ends with this value, or throws it. -/
  | done (v : WVal)
  | throw (v : WVal)
  /-- The world does not define what the code does. -/
  | unknown (why : String)
  | resource (bound : ResourceLimit)
  | readVar (i : Nat)
  | writeVar (i : Nat) (v : WVal)
  | initVar (i : Nat) (v : WVal)
  /-- Queue a validated callback on the same FIFO as Promise reactions. -/
  | enqueueMicrotask (callback : WVal)
  | get (o k : WVal)
  | set (o k v : WVal)
  | delete (o k : WVal)
  | has (k o : WVal)
  /-- The names of the own properties of an object, in order. -/
  | keys (o : WVal)
  /-- The string own keys of an object in enumeration order, ignoring symbol keys. -/
  | stringKeys (o : WVal)
  /-- Read a dense array of own numeric data through its intrinsic array iterator. -/
  | numericArray (o : WVal)
  /-- Read the Set's current entry at an insertion-order index.
  A missing entry ends traversal. The value `undefined` is an entry. -/
  | setEntry (receiver : WVal) (index : Nat)
  | call (f this : WVal) (args : List WVal)
  | construct (f : WVal) (args : List WVal)
  /-- A new object whose prototype is `proto`, or `Object.prototype`. -/
  | newObject (proto : Option WVal)
  /-- Allocate an Error or NativeError in the current realm. Only the allocator
  chooses its prototype and address. The reply is an ordinary handed handle. -/
  | newError (kind : Option NativeErrorKind) (message : Option JSString)
  /-- A view with the fixed prototype of the observed native constructor. -/
  | newIntegerView (kind : IntegerViewKind) (backing : HostIdentity) (length : Nat) (target : WVal)
  /-- A function whose body is part `part` of the code that runs; it keeps the bindings that code was handed. -/
  | newFunction (part : Nat) (name : String) (length : Nat) (constructor : Bool)
  /-- Apply a recorded Array.sort observation to these handed values. The
  evaluator validates the comparator, keys and permutation before writing. -/
  | arraySortReplay (observation : ArraySortObservation) (receiver comparator : WVal)
  | prim (p : Prim) (args : List WVal)

/-- How a call of a host function ends. The world can also report an unrepresentable result. -/
inductive HostResult where
  | resource (bound : ResourceLimit)
  | ret (v : Primitive)
  | throw (v : Primitive)
  | error (kind : ErrorKind) (msg : String)
  | unknown (why : String)

/-- Ambient bindings and properties of opaque host objects are distinct observations. -/
inductive HostRef where
  | binding (name : String)
  | property (receiver : HostIdentity) (key : String)
  /-- `import.meta.<key>`: one observation for every module, so lowering it is
  faithful only under a promise that makes every module's read agree
  (`HostPromise.importMetaAbsent`, `HostPromise.importMetaAbsoluteRequire`). -/
  | importMeta (key : String)
  deriving DecidableEq, Repr

/-- ECMAScript typeof result spellings. Worlds still exchange JS strings. -/
inductive TypeofTag where
  | undefined | object | boolean | number | string | symbol | function | bigint
  deriving DecidableEq, Hashable

def TypeofTag.text : TypeofTag → String
  | .undefined => "undefined"
  | .object => "object"
  | .boolean => "boolean"
  | .number => "number"
  | .string => "string"
  | .symbol => "symbol"
  | .function => "function"
  | .bigint => "bigint"

def TypeofTag.parse? : String → Option TypeofTag
  | "undefined" => some .undefined
  | "object" => some .object
  | "boolean" => some .boolean
  | "number" => some .number
  | "string" => some .string
  | "symbol" => some .symbol
  | "function" => some .function
  | "bigint" => some .bigint
  | _ => none

/-- A direct host read can return an opaque identity or the exact bits of a Number.
Neither result grants a handle to a CoreJS heap object. -/
inductive HostValue where
  | identity (name : HostIdentity)
  | number (bits : UInt64)
  | undef
  deriving DecidableEq

def HostValue.val : HostValue → Val
  | .identity name => .host name
  | .number bits => .num (Float.ofBits bits)
  | .undef => .undef

/-- An object owned by the host, distinct from objects in the CoreJS heap.
Handles for the same object share a canonical identity and the same HTMLDDA
classification. HTML's `document.all` is the HTMLDDA object. -/
structure HostObjectIdentity where
  identity : HostIdentity
  htmlDda : Bool := false
  /-- For an observed ordinary callable linked directly to this realm's
  Function.prototype throughout startup, whether it has an own @@toStringTag
  descriptor. Neither its value nor a getter result is observed. The two
  inherited descriptors live in the mutable CoreJS heap. -/
  ownFunctionTag : Option Bool := none
  /-- Object.prototype.toString reaches the builtin tag Function without
  effects before its Get of @@toStringTag. Presence alone cannot supply
  this observation. -/
  builtinFunctionTag : Bool := false

/-- A supported initial snapshot for the host Error and DOMException constructors. -/
inductive ErrorRealmSnapshot where
  | chromium
  | node
  | standard

/-- Which side of the model boundary stopped evaluation. -/
inductive UnknownReason where
  | resource (bound : ResourceLimit)
  | model (message : String)
  | world (message : String)
  | unansweredHostRef (ref : HostRef)
  /-- `typeof` of a global. -/
  | unansweredTypeof (name : String)
  deriving BEq

/-- One stateful interaction, indexed by the reply the evaluator can consume.
Primitive calls cannot return heap addresses or request callbacks. Conversations
can reenter through a Request, which names objects only by handed handles.
A reference read may fall back to a represented property value. A direct
observation (e.g. typed array metadata) must not use that fallback. -/
inductive HostInteraction : Type → Type where
  | call (fn : HostIdentity) (receiver : Primitive) (args : List Primitive) : HostInteraction HostResult
  | message (told : Told) : HostInteraction Request
  | read (ref : HostRef) : HostInteraction (HostValue ⊕ WVal)
  | metadata (backing : HostIdentity) (key : String) : HostInteraction HostValue
  | bindingType (name : String) (classify : HostValue → Option String) : HostInteraction HostResult
  | has (owner : HostIdentity) (key : String) : HostInteraction Bool
  | write (owner : HostIdentity) (key : String) (value : HostWrite) : HostInteraction HostResult

/-- Maximum nested dispatches on each path, and keys per trap result.
Ordinary prototype walks use the size of the heap instead. -/
structure ProxyBudget where
  getDepth : Nat := 32
  setDepth : Nat := 32
  keys : Nat := 1024

/-- A world's handlers share private state. `World.respond` gives their common
request/reply semantics. Pure classifications, snapshots and the assumptions
that restrict a world do not advance its state. -/
structure World where
  σ : Type
  init : σ
  proxyBudget : ProxyBudget := {}
  step : (fn : HostIdentity) → (this : Primitive) → (args : List Primitive) → σ → HostResult × σ
  /-- An ambient `typeof` observation may fail, throw, or change host state. -/
  globalTypeof : String → σ → Option (HostResult × σ) := fun _ _ => none
  /-- Read a host-owned identity and the resulting state. -/
  hostRef : HostRef → σ → Option (HostValue × σ) := fun _ _ => none
  /-- A global data slot may contain a program object previously handed
  to the world. A missing reply is distinct from explicit undefined. -/
  bindingValue : String → σ → Option (WVal × σ) := fun _ _ => none
  /-- Classify a host object handle without running JavaScript or changing state.
  Return `none` when the handle's value is unknown or is not a host-owned object. -/
  hostObject : HostIdentity → Option HostObjectIdentity := fun _ => none
  /-- Snapshot a previously allocated view's in-bounds integer element.
  This reads private bytes, without invoking JavaScript. Missing storage
  or a mismatch with the heap view must return no answer. -/
  integerElement : IntegerView → Nat → σ → Option Float := fun _ _ _ => none
  /-- Assign a primitive or a handed object to a string property. -/
  hostSet : HostIdentity → String → HostWrite → σ → Option (HostResult × σ) := fun _ _ _ _ => none
  /-- **Stage two**: opaque code, a conversation. Told what to run, or how its last request ended, the world makes its
  next request. It sees the program's objects only through what it was handed, and its own state. -/
  talk : Told → σ → Request × σ
  /-- Region-0 objects the bundle promises no code modifies, by index, each with the id of
  the promise a modification breaks (`writeObj`). -/
  sealed : List (Nat × String) := []
  /-- Global absence observations for which the reference model cannot
  follow an inherited lookup after a write to Object.prototype. -/
  absentRootKeys : List (PropertyKey × String) := []
  /-- `typeof` of the host value with this name, if the world says. ECMAScript `typeof` runs no code and an object's
  type never changes, so the answer depends on the value alone; a value whose type would change is another value. -/
  hostTypeof : HostIdentity → Option String := fun _ => none
  /-- Identities whose host property presence the world models. A predicate also classifies
  identities allocated during evaluation. -/
  hostInObject : HostIdentity → Bool := fun _ => false
  /-- The actual `in` result and next private host state for a classified object.
  An absent answer is unknown; it does not mean the property is absent. -/
  hostIn : HostIdentity → String → σ → Option (Bool × σ) := fun _ _ _ => none
  /-- Observe a host property that may contain a handed object. Used when the
  ordinary ambient-reference observation has no answer. -/
  hostGetValue : HostIdentity → String → σ → Option (WVal × σ) := fun _ _ _ => none
  /-- `%Error%` and `DOMException` observations name the constructors of
  the same realm, with the initial own properties and prototype links of
  the selected Error snapshot. Those objects use the CoreJS
  heap for property operations and still delegate calls and construction. -/
  errorRealm : Option ErrorRealmSnapshot := none

/-- The promise a modification of the object at `a` breaks. Sealed objects are in region 0. -/
def World.sealedBy (W : World) (a : Addr) : Option String :=
  if a.region = 0 then W.sealed.lookup a.index else none

theorem World.sealedBy_of_region {W : World} {a : Addr} (h : a.region ≠ 0) : W.sealedBy a = none := by
  simp [World.sealedBy, h]

/-- The concrete world the linker check runs in. `LinkWorld` transports a checked
link to every world. -/
def World.probe : World where
  σ := Unit
  init := ()
  step := fun _ _ _ st => (.ret .undef, st)
  talk := fun
    | .host fn _ _ false, st => (.unknown s!"host function {fn} is called", st)
    | .host fn _ _ true, st => (.unknown s!"host value {fn} is constructed", st)
    | _, st => (.unknown "unexpected opaque code in a closed linked program", st)

/-- A direct observation takes precedence. Property and binding reads can fall
back to a represented value from the world. -/
def World.observeRef (w : World) (ref : HostRef) (state : w.σ) :
    Option ((HostValue ⊕ WVal) × w.σ) :=
  match w.hostRef ref state with
  | some (value, next) => some (.inl value, next)
  | none =>
    match ref with
    | .binding name => (w.bindingValue name state).map fun (value, next) => (.inr value, next)
    | .property owner key => (w.hostGetValue owner key state).map fun (value, next) => (.inr value, next)
    | _ => none

/-- A binding read may already settle `typeof`. Commit its state only when
it does. Otherwise ask for the type on the original state so the two
alternatives never commit two getter effects. -/
def World.observeBindingType (w : World) (name : String) (classify : HostValue → Option String)
    (s : w.σ) : Option (HostResult × w.σ) :=
  (do
    let (value, next) ← w.hostRef (.binding name) s
    let t ← classify value
    return (HostResult.ret (.str t), next)).orElse fun _ => w.globalTypeof name s

/-- An unavailable operation has no successor state. An explicit decline or
throw is a reply with its own successor, distinct from returning undefined. -/
def World.respond (w : World) {α : Type} (op : HostInteraction α) (s : w.σ) :
    Except UnknownReason (α × w.σ) :=
  let require {β : Type} (answer : Option β) (why : UnknownReason) : Except UnknownReason β :=
    match answer with
    | some reply => .ok reply
    | none => .error why
  match op with
  | .call fn receiver args => .ok (w.step fn receiver args s)
  | .message told => .ok (w.talk told s)
  | .read ref => require (w.observeRef ref s) (.unansweredHostRef ref)
  | .metadata backing key => require (w.hostRef (.property backing key) s)
      (.model s!"unsupported typed array metadata {key}")
  | .bindingType name classify => require (w.observeBindingType name classify s) (.unansweredTypeof name)
  | .has owner key =>
    if w.hostInObject owner then
      require (w.hostIn owner key s) (.model s!"unsupported host in {key} in {owner}")
    else .error (.model s!"unclassified host in {key} in {owner}")
  | .write owner key value =>
    require (w.hostSet owner key value s) (.model (match value with
      | .prim _ => s!"a property of host value {owner} is written"
      | .host _ | .handle .. => s!"an object is written to a property of host value {owner}"))

/-- A legal reply to an ambient reference read. Direct observations take
precedence; only properties and bindings may be answered by a represented world value.
In particular, `HostValue.undef` is an answer, while `none` is unavailable. -/
def World.RefReply (w : World) (ref : HostRef) (before : w.σ)
    (answer : HostValue ⊕ WVal) (after : w.σ) : Prop :=
  match w.hostRef ref before with
  | some (value, next) => answer = .inl value ∧ after = next
  | none =>
    match ref with
    | .property owner key =>
      ∃ value next, w.hostGetValue owner key before = some (value, next) ∧
        answer = .inr value ∧ after = next
    | .binding name =>
      ∃ value next, w.bindingValue name before = some (value, next) ∧
        answer = .inr value ∧ after = next
    | .importMeta _ => False

/-- The common observation path accepts exactly the replies provided by the
world's direct reference observation or its property-value fallback. -/
theorem World.observeRef_reply_iff (w : World) (ref : HostRef) (before : w.σ)
    (answer : HostValue ⊕ WVal) (after : w.σ) :
    w.observeRef ref before = some (answer, after) ↔ w.RefReply ref before answer after := by
  cases observed : w.hostRef ref before with
  | none =>
    cases ref with
    | binding name =>
      cases fallback : w.bindingValue name before with
      | none => simp [World.observeRef, World.RefReply, observed, fallback]
      | some result =>
        rcases result with ⟨value, next⟩
        simp [World.observeRef, World.RefReply, observed, fallback]
        constructor
        · rintro ⟨hanswer, hstate⟩
          exact ⟨value, ⟨rfl, hstate⟩, hanswer.symm⟩
        · rintro ⟨other, ⟨hvalue, hstate⟩, hanswer⟩
          subst other
          exact ⟨hanswer.symm, hstate⟩
    | importMeta key => simp [World.observeRef, World.RefReply, observed]
    | property owner key =>
      cases fallback : w.hostGetValue owner key before with
      | none => simp [World.observeRef, World.RefReply, observed, fallback]
      | some result =>
        rcases result with ⟨value, next⟩
        simp [World.observeRef, World.RefReply, observed, fallback]
        constructor
        · rintro ⟨hanswer, hstate⟩
          exact ⟨value, ⟨rfl, hstate⟩, hanswer.symm⟩
        · rintro ⟨other, ⟨hvalue, hstate⟩, hanswer⟩
          subst other
          exact ⟨hanswer.symm, hstate⟩
  | some result =>
    rcases result with ⟨value, next⟩
    simp [World.observeRef, World.RefReply, observed, eq_comm]

end CoreJS

end

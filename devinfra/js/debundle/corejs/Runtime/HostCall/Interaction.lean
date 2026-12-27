module

public import CoreJS.State.Basic

@[expose] public section

/-! Dispatch of primitive calls and state transitions at the host boundary. -/

namespace CoreJS

variable {W : World}

/-- The methods the world answers for, by prototype. Left out: `match`, `matchAll` and `split`, which return objects;
the methods that depend on the locale of the host beyond `localeCompare`; the ones that write HTML. -/
def worldMethodNames : List (String × List String) :=
  [("String.prototype",
      ["at", "charAt", "charCodeAt", "codePointAt", "concat", "endsWith", "includes", "indexOf",
        "isWellFormed", "lastIndexOf", "localeCompare", "normalize", "padEnd", "padStart", "repeat",
        "replace", "replaceAll", "search", "slice", "startsWith", "substr", "substring",
        "toLowerCase", "toString", "toUpperCase", "toWellFormed", "trim", "trimEnd", "trimLeft",
        "trimRight", "trimStart", "valueOf"]),
    ("Number.prototype", ["toExponential", "toFixed", "toPrecision", "toString", "valueOf"]),
    ("Boolean.prototype", ["toString", "valueOf"])]

/-- Native functions for which the world implements primitive calls, grouped by namespace.
The current value of a writable property requires a separate observation. -/
def hostNamespaces : List (String × List String) :=
  [("Math",
      ["abs", "acos", "acosh", "asin", "asinh", "atan", "atanh", "atan2", "ceil", "cbrt", "expm1",
        "clz32", "cos", "cosh", "exp", "floor", "fround", "hypot", "imul", "log", "log1p", "log2",
        "log10", "max", "min", "pow", "random", "round", "sign", "sin", "sinh", "sqrt", "tan",
        "tanh", "trunc"]),
    ("Number", ["isFinite", "isInteger", "isNaN", "isSafeInteger", "parseFloat", "parseInt"]),
    ("String", ["fromCharCode", "fromCodePoint"])]

/-- The globals of the host that the world answers for when they are called. -/
def hostFunctions : List String :=
  ["Boolean", "Number", "isFinite", "isNaN", "parseFloat", "parseInt"]

/-- List paths or runtime identities from the same owner/member table. -/
def qualifiedMembers {α : Type} (encode : String → String → α)
    (table : List (String × List String)) : List α :=
  table.flatMap fun (owner, members) => members.map (encode owner)

/-- The catalog associates a call behavior with the identity of a native function.
It supplies no evidence about reading the property in an arbitrary realm. -/
def staticFunctionIdentities : List HostIdentity :=
  hostNamespaces.flatMap fun (owner, keys) => keys.map fun key => (.intrinsic (.member owner key))

/-- Does the world answer for the host function `name`? `some true`: a method, which also takes its receiver. -/
def worldFunction (name : HostIdentity) : Option Bool :=
  if (qualifiedMembers (fun owner key => (.intrinsic (.member owner key))) worldMethodNames).contains name then some true
  else
    if hostFunctions.any (IntrinsicName.ofPath · == name) || staticFunctionIdentities.contains name then some false
    else none

/-- The receiver and the arguments the world gets, if it answers for `name` and all of them are primitives. A function
that is not a method gets no receiver. -/
def worldArgs (name : HostIdentity) (this : Val) (args : List Val) :
    Option (Primitive × List Primitive) := do
  let method ← worldFunction name
  let this ←
    if method then
      this.primitive?
    else
      some .undef
  pure (this, ← args.mapM Val.primitive?)

/-- What the world gave back, as the model's result. -/
def fromWorld : HostResult → M W Val
  | .ret v => fun s => .ok v.val s
  | .throw v => fun s => .throw v.val s
  | .error kind msg => fun s => .throw (.error kind msg) s
  | .resource bound => resourceLimit bound
  | .unknown why => fun s => .unknown (.world why) s

/-- A normal evaluator result from a host interaction requires a concrete
`HostResult.ret` reply. Throws, engine errors, and declines remain distinct. -/
theorem fromWorld_accepted_iff {s : State W} {result : HostResult} {value : Val} {next : State W} :
    fromWorld result s = .ok value next ↔
      ∃ reply, result = .ret reply ∧ value = reply.val ∧ next = s := by
  cases result <;> simp [fromWorld, resourceLimit, eq_comm]

/-- What `new` of the host value `name` gives: the object the world made, which is a program object it was handed or
made, a host value, or an engine error. -/
def hostConstructed (name : HostIdentity) : Val → M W Val
  | .obj a => pure (.obj a)
  | .host h => pure (.host h)
  | .error kind msg => pure (.error kind msg)
  | _ => unknown s!"host value {name} constructed a primitive"

/-- What the world answers to a dynamic import request. HostLoadImportedModule reports
load failures through the request's Promise, never synchronously. -/
def importAccepted : HostResult → M W Val
  | .resource bound => resourceLimit bound
  | .ret _ => pure .undef
  | _ => unknown "the host did not accept a dynamic import request"

/-- Commit precisely the private state of one reply before decoding it.
Unavailable operations leave the entire evaluator state untouched. -/
def worldAnswer {α β : Type} (op : HostInteraction α) (decode : α → M W β) : M W β := fun s =>
  match W.respond op s.world.state with
  | .ok (value, state) => decode value { s with world := { s.world with state } }
  | .error why => .unknown why s

theorem worldAnswer_unavailable {α β : Type} {op : HostInteraction α} (decode : α → M W β)
    {s : State W} {why : UnknownReason} (missing : W.respond op s.world.state = .error why) :
    worldAnswer op decode s = .unknown why s := by
  simp [worldAnswer, missing]

theorem worldAnswer_success_iff {α β : Type} (op : HostInteraction α) (decode : α → M W β)
    {s next : State W} {value : β} :
    worldAnswer op decode s = .ok value next ↔
      ∃ reply state, W.respond op s.world.state = .ok (reply, state) ∧
        decode reply { s with world := { s.world with state } } = .ok value next := by
  cases answer : W.respond op s.world.state with
  | error why => simp [worldAnswer, answer]
  | ok result =>
    obtain ⟨reply, state⟩ := result
    simp [worldAnswer, answer]
    constructor
    · exact fun h => ⟨reply, state, ⟨rfl, rfl⟩, h⟩
    · rintro ⟨_, _, ⟨rfl, rfl⟩, h⟩
      exact h

/-- A successful primitive call, write or typeof must have returned its
actual primitive. Only the world's private state can have changed. -/
theorem worldAnswer_return_iff (op : HostInteraction HostResult) {s next : State W} {value : Val} :
    worldAnswer op fromWorld s = .ok value next ↔
      ∃ p state, W.respond op s.world.state = .ok (.ret p, state) ∧
        value = p.val ∧ next = { s with world := { s.world with state } } := by
  rw [worldAnswer_success_iff]
  simp only [fromWorld_accepted_iff]
  constructor
  · rintro ⟨_, state, reply, p, rfl, val, updated⟩
    exact ⟨p, state, reply, val, updated⟩
  · rintro ⟨p, state, reply, val, updated⟩
    exact ⟨_, state, reply, p, rfl, val, updated⟩

/-- Ask the world to start loading the module at `target`. The request changes only the
world's private state; the load and its reactions run in later jobs, outside this model. -/
def requestImport (target : String) : M W Val :=
  worldAnswer (.call (.embedder "import()") .undef [.str target]) importAccepted

/-! ## The world, stage two: opaque code

The world runs opaque code as a conversation (`converse` in `Eval.lean`): it makes a request, the model carries it out
and tells it how it ended. The model keeps the list of objects the world was handed (`Host.handed`); the world names
an object only by its position there, so it can reach only what it was handed and what it reads from that. A request
that throws is told to the world as a throw, which it may catch.
-/

/-- The next request in a conversation sees the state left by its last step. -/
def talk (told : Told) : M W Request :=
  worldAnswer (.message told) pure

theorem talk_apply (told : Told) (s : State W) :
    talk told s = .ok (W.talk told s.world.state).1
      { s with world := { s.world with state := (W.talk told s.world.state).2 } } := rfl

/-- The world's name for a value. An object the world has not been handed before goes on the end of its list. -/
def toW (v : Val) : M W WVal :=
  match v with
  | .obj a => fun s =>
    match s.world.handed.findIdx? (· == a) with
    | some k => .ok (.handle k) s
    | none =>
      .ok (.handle s.world.handed.size)
        { s with world := { s.world with handed := s.world.handed.push a } }
  | .error kind msg => pure (.error kind msg)
  | .host name => pure (.host name)
  | .checkerSymbol _ _ => unknown "checker symbol crosses the host boundary"
  | .undef => pure (.prim .undef)
  | .null => pure (.prim .null)
  | .bool b => pure (.prim (.bool b))
  | .bigint n => pure (.prim (.bigint n))
  | .num n => pure (.prim (.num n))
  | .str x => pure (.prim (.str x))
  | .symbol (.wellKnown sym) => unknown s!"{sym.description} crosses the opaque host boundary"
  | .symbol (.fresh _) => unknown "a fresh symbol crosses the opaque host boundary"
  | .symbol (.registered _) => unknown "a registered symbol crosses the opaque host boundary"

/-- The value the world names. -/
def fromW : WVal → M W Val
  | .prim p => pure p.val
  | .wellKnownSymbol sym => pure (.symbol (.wellKnown sym))
  | .handle k => fun s =>
    match s.world.handed[k]? with
    | some a => .ok (.obj a) s
    | none => .unknown (.model "the world names an object it was not handed") s
  | .error kind msg => pure (.error kind msg)
  | .host name => pure (.host name)

/-- Crossing the world boundary preserves the whole identity, including its kind.
Neither direction reparses a display name or allocates a heap handle. -/
theorem host_roundtrip (s : State W) (id : HostIdentity) :
    (do fromW (← toW (.host id))) s = .ok (.host id) s := rfl

/-- Direct observations grant no access to heap objects. Only a represented
property value can consult the table of previously handed objects. -/
def decodeHostRef : HostValue ⊕ WVal → M W Val
  | .inl value => pure value.val
  | .inr value => fromW value

def readHostRef (ref : HostRef) : M W Val :=
  worldAnswer (.read ref) decodeHostRef

theorem readHostRef_direct (s : State W) {ref : HostRef} {value : HostValue} {state : W.σ}
    (answer : W.hostRef ref s.world.state = some (value, state)) :
    readHostRef ref s = .ok value.val { s with world := { s.world with state } } := by
  simp [readHostRef, worldAnswer, World.respond, World.observeRef, answer, decodeHostRef, pure]

theorem readHostRef_missing (s : State W) {ref : HostRef}
    (missing : W.observeRef ref s.world.state = none) :
    readHostRef ref s = .unknown (.unansweredHostRef ref) s := by
  apply worldAnswer_unavailable
  simp [World.respond, missing]

/-- A successful ambient read has an actual legal observation reply. An
unavailable reference cannot be accepted as a value. -/
theorem readHostRef_success_has_reply {ref : HostRef} {s : State W} {value : Val} {next : State W}
    (accepted : readHostRef ref s = .ok value next) :
    ∃ answer state, W.RefReply ref s.world.state answer state := by
  unfold readHostRef at accepted
  obtain ⟨answer, state, reply, _⟩ := (worldAnswer_success_iff _ _).mp accepted
  refine ⟨answer, state, (World.observeRef_reply_iff W ref _ _ _).mp ?_⟩
  cases observed : W.observeRef ref s.world.state <;> simp [World.respond, observed] at reply
  exact congrArg some reply

/-- A world observation for `key in host`, available only for explicitly classified identities.
`in` tests presence through the prototype chain without reading a property value. -/
def observeHostIn (name : HostIdentity) (key : String) : M W Val :=
  worldAnswer (.has name key) fun present => pure (.bool present)

def writeHostProperty (owner : HostIdentity) (key : String) (value : HostWrite) : M W Val :=
  worldAnswer (.write owner key value) fromWorld

section Write

variable {owner : HostIdentity} {key : String} {value : HostWrite} {s next : State W} {v : Val}

/-- Only the setter for this receiver, key and payload can answer. Decode
even a decline or an exception in the state supplied with that reply. -/
theorem writeHostProperty_reply {reply : HostResult} {state : W.σ}
    (answer : W.hostSet owner key value s.world.state = some (reply, state)) :
    writeHostProperty owner key value s = fromWorld reply { s with world := { s.world with state } } := by
  simp [writeHostProperty, worldAnswer, World.respond, answer]

/-- An unsupported write stops at the state reached after handoff. -/
theorem writeHostProperty_missing (missing : W.hostSet owner key value s.world.state = none) :
    ∃ reason, writeHostProperty owner key value s = .unknown (.model reason) s := by
  simp [writeHostProperty, worldAnswer, World.respond, missing]

theorem writeHostProperty_return_iff :
    writeHostProperty owner key value s = .ok v next ↔
      ∃ p state, W.hostSet owner key value s.world.state = some (.ret p, state) ∧
        v = p.val ∧ next = { s with world := { s.world with state } } := by
  rw [writeHostProperty, worldAnswer_return_iff]
  cases answer : W.hostSet owner key value s.world.state <;> simp [World.respond, answer]

/-- Both a thrown JS primitive and a host-reported engine error are
abrupt completions. Neither rolls back the setter's private state. -/
theorem writeHostProperty_throw_iff :
    writeHostProperty owner key value s = .throw v next ↔
      ∃ state, next = { s with world := { s.world with state } } ∧
        ((∃ p, W.hostSet owner key value s.world.state = some (.throw p, state) ∧ v = p.val) ∨
         (∃ kind msg, W.hostSet owner key value s.world.state = some (.error kind msg, state) ∧
            v = .error kind msg)) := by
  cases answer : W.hostSet owner key value s.world.state with
  | none =>
    obtain ⟨_, stopped⟩ := writeHostProperty_missing answer
    simp [stopped]
  | some result =>
    obtain ⟨reply, state⟩ := result
    rw [writeHostProperty_reply answer]
    cases reply <;> simp [fromWorld, resourceLimit, and_assoc] <;> grind

end Write

def setHostProperty (owner : HostIdentity) (key : String) (value : Val) : M W Unit := do
  match value with
  | .host id => discard (writeHostProperty owner key (.host id))
  | .obj addr =>
    let callable := (← getNonProxyObj addr).code.isSome
    match ← toW (.obj addr) with
    | .handle handle => discard (writeHostProperty owner key (.handle handle callable))
    | _ => unknown "a modeled object crosses the host property boundary without a handle"
  | value =>
    match value.primitive? with
    | some primitive => discard (writeHostProperty owner key (.prim primitive))
    | none => unknown "a nonprimitive value is written to a host property"

/-- The binding at position `i` of what the code was handed. A name that the program does not declare is the host's,
and the world holds it itself. -/
def opaqueCell (cells : List (Option Addr)) (i : Nat) : M W Addr :=
  match cells[i]? with
  | some (some a) => pure a
  | some none => unknown "the world asks for the binding of a name the program does not declare"
  | none => unknown "the world names a binding the code was not handed"

end CoreJS

end

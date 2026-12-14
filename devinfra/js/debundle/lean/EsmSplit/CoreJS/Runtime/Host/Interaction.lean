module

public import EsmSplit.CoreJS.State

@[expose] public section

/-! Dispatch of primitive calls and state transitions at the host boundary. -/

namespace CoreJS

variable {W : World}

/-- The string-keyed members of `String.prototype`. A property of a string that is none of them is looked up on
`Object.prototype`, which the program can change. -/
def stringProtoNames : List String :=
  ["length", "constructor", "anchor", "at", "big", "blink", "bold", "charAt", "charCodeAt",
    "codePointAt", "concat", "endsWith", "fontcolor", "fontsize", "fixed", "includes", "indexOf",
    "isWellFormed", "italics", "lastIndexOf", "link", "localeCompare", "match", "matchAll",
    "normalize", "padEnd", "padStart", "repeat", "replace", "replaceAll", "search", "slice",
    "small", "split", "strike", "sub", "substr", "substring", "sup", "startsWith", "toString",
    "toWellFormed", "trim", "trimStart", "trimLeft", "trimEnd", "trimRight", "toLocaleLowerCase",
    "toLocaleUpperCase", "toLowerCase", "toUpperCase", "valueOf"]

def numberProtoNames : List String :=
  ["constructor", "toExponential", "toFixed", "toPrecision", "toString", "valueOf",
    "toLocaleString"]

def booleanProtoNames : List String :=
  ["constructor", "toString", "valueOf"]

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
def qualifiedMembers (encode : String → String → String)
    (table : List (String × List String)) : List String :=
  table.flatMap fun (owner, members) => members.map (encode owner)

/-- The catalog associates a call behavior with the identity of a native function.
It supplies no evidence about reading the property in an arbitrary realm. -/
def staticFunctionIdentities : List String :=
  hostNamespaces.flatMap fun (owner, keys) => keys.map fun key => (IntrinsicIdentity.member owner key).handle

/-- Does the world answer for the host function `name`? `some true`: a method, which also takes its receiver. -/
def worldFunction (name : String) : Option Bool :=
  if (qualifiedMembers (fun owner key => (IntrinsicIdentity.member owner key).handle) worldMethodNames).contains name then some true
  else
    if hostFunctions.contains name || staticFunctionIdentities.contains name then some false
    else none

/-- The receiver and the arguments the world gets, if it answers for `name` and all of them are primitives. A function
that is not a method gets no receiver. -/
def worldArgs (name : String) (this : Val) (args : List Val) :
    Option (Primitive × List Primitive) := do
  let method ← worldFunction name
  let this ←
    if method then
      this.primitive?
    else
      some .undef
  pure (this, ← args.mapM Val.primitive?)

/-- What the world gave back, as the model's result. -/
def fromWorld (s : State W) : HostResult → Res W Val
  | .ret v => .ok v.val s
  | .throw v => .throw v.val s
  | .error kind msg => .throw (.error kind msg) s
  | .unknown why => .unknown (.world why) s

/-- A normal evaluator result from a host interaction requires a concrete
`HostResult.ret` reply. Throws, engine errors, and declines remain distinct. -/
theorem fromWorld_accepted_iff {s : State W} {result : HostResult} {value : Val} {next : State W} :
    fromWorld s result = .ok value next ↔
      ∃ reply, result = .ret reply ∧ value = reply.val ∧ next = s := by
  cases result <;> simp [fromWorld, eq_comm]

/-- What `new` of the host value `name` gives: the object the world made, which is a program object it was handed or
made, a host value, or an engine error. -/
def hostConstructed (name : String) : Val → M W Val
  | .obj a => pure (.obj a)
  | .host h => pure (.host h)
  | .error kind msg => pure (.error kind msg)
  | _ => unknown s!"host value {name} constructed a primitive"

/-- What the world answers to a dynamic import request. HostLoadImportedModule reports
load failures through the request's Promise, never synchronously. -/
def importAccepted : HostResult → M W Val
  | .ret _ => pure .undef
  | _ => unknown "the host did not accept a dynamic import request"

/-- Ask the world to start loading the module at `target`. The request changes only the
world's private state; the load and its reactions run in later jobs, outside this model. -/
def requestImport (target : String) : M W Val := fun s =>
  let (result, state) := W.step "import()" .undef [.str target] s.world.state
  importAccepted result { s with world := { s.world with state } }

/-! ## The world, stage two: opaque code

The world runs opaque code as a conversation (`converse` in `Eval.lean`): it makes a request, the model carries it out
and tells it how it ended. The model keeps the list of objects the world was handed (`Host.handed`); the world names
an object only by its position there, so it can reach only what it was handed and what it reads from that. A request
that throws is told to the world as a throw, which it may catch.
-/

/-- One step of the world. -/
def talk (told : Told) : M W Request := fun s =>
  let (req, state) := W.talk told s.world.state
  .ok req { s with world := { s.world with state } }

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

/-- Interpret an optional stateful world answer while keeping its state private. -/
abbrev worldAnswer {α : Type} (observe : W.σ → Option (α × W.σ)) (decode : α → M W Val)
    (missing : UnknownReason) : M W Val := fun s =>
  match observe s.world.state with
  | some (value, state) => decode value { s with world := { s.world with state } }
  | none => .unknown missing s

def readHostRef (ref : HostRef) : M W Val :=
  let decode : HostValue ⊕ WVal → M W Val
    | .inl value => pure value.val
    | .inr value => fromW value
  worldAnswer (W.observeRef ref) decode (.unansweredHostRef ref)

/-- A successful ambient read has an actual legal observation reply. An
unavailable reference cannot be accepted as a value. -/
theorem readHostRef_success_has_reply {ref : HostRef} {s : State W} {value : Val} {next : State W}
    (accepted : readHostRef ref s = .ok value next) :
    ∃ answer state, W.RefReply ref s.world.state answer state := by
  unfold readHostRef worldAnswer at accepted
  cases observed : W.observeRef ref s.world.state with
  | none => simp [observed] at accepted
  | some answer =>
    exact ⟨answer.1, answer.2, (World.observeRef_reply_iff W ref _ _ _).mp observed⟩

/-- A world observation for `key in host`, available only for explicitly classified identities.
`in` tests presence through the prototype chain without reading a property value. -/
def observeHostIn (name key : String) : M W Val := fun s =>
  if W.hostInObject name then
    worldAnswer (W.hostIn name key) (fun present => pure (.bool present))
      (.model s!"unsupported host in {key} in {name}") s
  else
    unknown s!"unclassified host in {key} in {name}" s

def writeHostProperty (owner key : String) (value : Primitive) : M W Val := fun s =>
  match W.hostSet owner key value s.world.state with
  | some (result, state) => fromWorld { s with world := { s.world with state } } result
  | none => .unknown (.model s!"a property of host value {owner} is written") s

def writeHostHandle (owner key : String) (handle : Nat) (callable : Bool) : M W Val := fun s =>
  match W.hostSetHandle owner key handle callable s.world.state with
  | some (result, state) => fromWorld { s with world := { s.world with state } } result
  | none => unknown s!"an object is written to a property of host value {owner}" s

def setHostProperty (owner key : String) (value : Val) : M W Unit := do
  match value with
  | .obj addr =>
    let callable := (← getNonProxyObj addr).code.isSome
    match ← toW (.obj addr) with
    | .handle handle => discard (writeHostHandle owner key handle callable)
    | _ => unknown "a modeled object crosses the host property boundary without a handle"
  | value =>
    match value.primitive? with
    | some primitive => discard (writeHostProperty owner key primitive)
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

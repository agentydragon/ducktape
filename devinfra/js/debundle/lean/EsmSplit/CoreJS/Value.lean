module

public import EsmSplit.CoreJS.IntrinsicName
public import EsmSplit.CoreJS.Number
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExp

@[expose] public section

/-!
# CoreJS: values, the state, and the operations that run no program code

**Addresses.** An object or a binding lives at `(region, index)`. An allocation appends to the region the state names,
and a top-level statement has a region of its own: region `i + 1` for the statement with identity `i`. Which address
an allocation gets is not observable in JavaScript, so any policy that hands out unused ones is faithful. This one
makes what a statement allocates independent of the statements that ran before it, so two statements that only
allocate end in equal states in either order, with no renaming of addresses.

**Unknown code.** `Val.host` is a value of the host that the model says nothing about, and `Val.error` an error object
the engine or the host made. Converting a host value or comparing it ends the run with `Res.unknown`, and so does
converting an object to a primitive (`valueOf` and `toString` are not run in this model).

**The world.** A host function that works on primitives is in the model without a definition: the model asks the
`World` it runs in (`hostCall`). Which functions those are is a table in this file (`worldFunction`): for each one the
claim is that, called with a primitive receiver and primitive arguments, it returns a primitive or throws, and that
it reads and changes nothing the program can reach. A call of any other host value, or one that would hand the
host an object, is a conversation with the world (`Told.host`): the world names the objects it is handed and asks
for what it does with them, as it does for opaque code. A property of a host value the model does not define is a
world observation (`hostMember`).
-/

namespace CoreJS

structure Addr where
  region : Nat
  index : Nat
  deriving DecidableEq, Hashable, Repr

inductive ErrorKind where
  | type
  | reference
  | syntax
  | range
  | uri
  deriving DecidableEq, Repr

inductive Val where
  | undef
  | null
  | bool (b : Bool)
  | num (n : Float)
  | str (s : JSString)
  | wellKnownSymbol (sym : WellKnownSymbol)
  /-- An uninspectable identity reserved by the object allocator. -/
  | symbol (identity : Addr)
  /-- The symbol the GlobalSymbolRegistry holds for `key` (ECMA-262 § Symbol.for). The registry is one per agent,
  shared by every realm and module, and never drops an entry, so the key determines the symbol: `Symbol.for` reads
  and writes no state, and which unit registered a key first is not observable. -/
  | registeredSymbol (key : JSString)
  | obj (a : Addr)
  | error (kind : ErrorKind) (msg : String)
  | host (name : String)
  deriving DecidableEq

inductive PropertyKey where
  | str (name : String)
  | wellKnownSymbol (sym : WellKnownSymbol)
  | symbol (identity : Addr)
  | registeredSymbol (key : JSString)
  deriving DecidableEq, Hashable, Repr

instance : Coe String PropertyKey :=
  ⟨.str⟩

@[simp]
theorem PropertyKey.str_beq (a b : String) : (PropertyKey.str a == .str b) = (a == b) := by
  rw [Bool.eq_iff_iff]
  simp only [beq_iff_eq, PropertyKey.str.injEq]

def PropertyKey.string? : PropertyKey → Option String
  | .str name => some name
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => none

def PropertyKey.symbolValue? : PropertyKey → Option Val
  | .str _ => none
  | .wellKnownSymbol sym => some (.wellKnownSymbol sym)
  | .symbol identity => some (.symbol identity)
  | .registeredSymbol key => some (.registeredSymbol key)

instance : ToString PropertyKey where
  toString
    | .str name => name
    | .wellKnownSymbol sym => sym.description
    | .symbol _ => "symbol"
    | .registeredSymbol key => s!"Symbol.for({key.quote})"

inductive Property where
  | data (value : Val) (writable enumerable configurable : Bool)
  | accessor (get set : Val) (enumerable configurable : Bool)
  /-- A data property whose value is the display name of a module-scope binding, a string the state's
  presentation gives (`Display.render`). `SetFunctionName` makes one for a function or class named after the
  binding. The heap keeps the key, so only reading the value consults the presentation. -/
  | named (key : DisplayKey) (writable enumerable configurable : Bool)
  deriving DecidableEq

def Property.enumerable : Property → Bool
  | .data _ _ e _ | .accessor _ _ e _ | .named _ _ e _ => e

def Property.configurable : Property → Bool
  | .data _ _ _ c | .accessor _ _ _ c | .named _ _ _ c => c

/-- A presentation: the display name of each renamed module-scope binding. Every other binding displays its
original spelling. A list, so that states stay comparable. -/
abbrev Display :=
  List (DisplayKey × String)

def Display.render (d : Display) (key : DisplayKey) : String :=
  (d.lookup key).getD key.spelling

/-- The `name` property `SetFunctionName` gives. -/
def DisplayName.property : DisplayName → Property
  | .binding key => .named key false false true
  | .fixed text => .data (.str text) false false true

/-- Names to bindings, innermost first, and the receiver and home object for member access. -/
structure Env where
  vars : List (Name × Addr)
  this : Val
  home : Option Addr := none
  deriving DecidableEq

/-- The bindings of `names`, receiver and home object: what a closure keeps of its scope. A function
keeps the bindings its code can mean (`Func.closes`) and no others, so two scopes that give those names the same
bindings give the same closure. -/
def Env.capture (env : Env) (names : List Name) : Env where
  vars := names.eraseDups.filterMap fun x => (env.vars.lookup x).map (x, ·)
  this := env.this
  home := env.home

/-- A global environment's declarative bindings and object environment share one heap.
The supplied object must be an ordinary modeled object with a complete property snapshot.
`globalThis` can differ from that object (for example, a host global-this proxy). -/
structure GlobalEnv where
  declarative : List (Name × Addr)
  object : Addr
  globalThis : Val

/-- What a callable object runs. `fields` are the instance fields of a class constructor. -/
inductive Code where
  /-- An implicit derived constructor forwards to its current internal prototype. -/
  | derived
  /-- An implicit derived constructor with public instance fields initialized on the superclass result. -/
  | derivedFields (closed : Env) (fields : List (PropertyKey × Expr))
  /-- Execute the prefix, call super, initialize fields, then run the remaining body. -/
  |
  derivedBody (before : List Stmt) (superArgs : SuperCall) (body : Func) (closed : Env)
    (fields : List (PropertyKey × Expr))
  | closure (f : Func) (env : Env) (fields : List (PropertyKey × Expr))
  | host (name : String)
  /-- Part of the code the world runs with the supplied cells. The constructor capability is
  independent of changes to the function's public `prototype` property. -/
  | opaque (code part : Nat) (cells : List (Option Addr)) (constructor : Bool)

inductive PromiseSlot where
  | pending
  | fulfilled (value : Val)
  | rejected (reason : Val)
  deriving DecidableEq

/-- The keyed collections (ECMA-262 § 24.1–24.4). -/
inductive CollectionKind where
  | map
  | set
  | weakMap
  | weakSet
  deriving DecidableEq, BEq, Repr

namespace CollectionKind

def all : List CollectionKind :=
  [.map, .set, .weakMap, .weakSet]

/-- The standard global binding that holds the constructor. -/
def global : CollectionKind → String
  | .map => "Map"
  | .set => "Set"
  | .weakMap => "WeakMap"
  | .weakSet => "WeakSet"

/-- The host identity of the intrinsic constructor, such as `%WeakMap%`. -/
def identity (k : CollectionKind) : String :=
  "%" ++ k.global ++ "%"

def ofIdentity? (name : String) : Option CollectionKind :=
  all.find? (·.identity == name)

theorem ofIdentity?_identity (k : CollectionKind) : ofIdentity? k.identity = some k := by
  cases k <;> decide

end CollectionKind

/-- A primitive value: what the program and the host hand each other. -/
inductive Primitive where
  | undef
  | null
  | bool (b : Bool)
  | num (n : Float)
  | str (s : JSString)
  deriving DecidableEq

inductive IntegerViewKind where
  | uint8 | uint16 | int32 | uint32
  deriving DecidableEq, BEq, Repr

def IntegerViewKind.all : List IntegerViewKind := [.uint8, .uint16, .int32, .uint32]

def IntegerViewKind.name : IntegerViewKind → String
  | .uint8 => "Uint8Array"
  | .uint16 => "Uint16Array"
  | .int32 => "Int32Array"
  | .uint32 => "Uint32Array"

def IntegerViewKind.ofName? (name : String) : Option IntegerViewKind :=
  all.find? (·.name == name)

def IntegerViewKind.width : IntegerViewKind → Nat
  | .uint8 => 1
  | .uint16 => 2
  | .int32 | .uint32 => 4

/-- Integer storage stays in the world. The heap object owns its ordinary
properties and prototype independently of this backing store. -/
structure IntegerView where
  backing : String
  length : Nat
  kind : IntegerViewKind
  deriving DecidableEq, Repr

structure ProxySlots where
  target : Addr
  handler : Addr
  callable : Bool
  deriving DecidableEq

structure MapValueCursor where
  source : Option Addr
  index : Nat := 0
  deriving DecidableEq

structure Obj where
  proto : Option Addr
  props : List (PropertyKey × Property)
  code : Option Code := none
  /-- An array with its indexed properties and length stored in `props`. -/
  array : Bool := false
  integerView : Option IntegerView := none
  regexp : Option RegExpData := none
  frozen : Bool := false
  /-- Internal Promise state, independent of ordinary properties. -/
  promise : Option PromiseSlot := none
  /-- Present only on Sets. These entries contain no references to the heap. -/
  setData : Option (List Primitive) := none
  /-- Present on Maps with represented primitive keys and modeled values. -/
  mapData : Option (List (Primitive × Val)) := none
  mapValueCursor : Option MapValueCursor := none
  /-- Once enumerated, record changes to the prototype, own keys or their enumerability. -/
  forInRevision : Option Nat := none
  /-- Revisions attached to a private `for-in` key table, in prototype-chain order. -/
  forInSnapshot : List Nat := []
  proxy : Option ProxySlots := none

def Obj.propertySnapshot (o : Obj) : Option ProxySlots × List (PropertyKey × Property) :=
  (o.proxy, o.props)

def Obj.forInShape (o : Obj) : List (PropertyKey × Bool) :=
  o.props.map fun (key, property) => (key, property.enumerable)

def Obj.withWrite (f : Obj → Obj) (old : Obj) : Obj :=
  let next := f old
  match old.forInRevision with
  | none => next
  | some revision =>
    let changed := old.proto != next.proto || old.forInShape != next.forInShape
    { next with forInRevision := some (if changed then revision + 1 else revision) }

@[simp] theorem Obj.withWrite_proto (f : Obj → Obj) (o : Obj) : (o.withWrite f).proto = (f o).proto := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_props (f : Obj → Obj) (o : Obj) : (o.withWrite f).props = (f o).props := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_array (f : Obj → Obj) (o : Obj) : (o.withWrite f).array = (f o).array := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_frozen (f : Obj → Obj) (o : Obj) : (o.withWrite f).frozen = (f o).frozen := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_integerView (f : Obj → Obj) (o : Obj) :
    (o.withWrite f).integerView = (f o).integerView := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_proxy (f : Obj → Obj) (o : Obj) :
    (o.withWrite f).proxy = (f o).proxy := by
  unfold Obj.withWrite
  split <;> rfl

/-- A binding: `value` is `none` until it is initialized (the temporal dead zone). -/
structure Binding where
  value : Option Val
  mutable : Bool
  deriving DecidableEq

def Primitive.val : Primitive → Val
  | .undef => .undef
  | .null => .null
  | .bool b => .bool b
  | .num n => .num n
  | .str s => .str s

def Val.primitive? : Val → Option Primitive
  | .undef => some .undef
  | .null => some .null
  | .bool b => some (.bool b)
  | .num n => some (.num n)
  | .str s => some (.str s)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ | .obj _ | .error .. | .host _ => none

/-- What the world holds of a value: an object only as its position in the list of the objects it was handed
(`Host.handed`), so the world can name no other object. -/
inductive WVal where
  | prim (p : Primitive)
  | handle (k : Nat)
  | error (kind : ErrorKind) (msg : String)
  | host (name : String)

/-- What the model tells the world: run part `part` of the opaque code `code` (part 0 is a statement, another part a
function the world made or a statement declared), as a call of `callee` with `this` and `args`; call the host value
`fn`; or how the last request ended. -/
inductive Told where
  | run (code part : Nat) (callee this : WVal) (args : List WVal) (construct : Bool)
  /-- A call (`construct`: a `new`) of the host value `fn` that `hostCall` does not answer. What it does is the
  world's, which may make requests about the objects it is handed. -/
  | host (fn : String) (this : WVal) (args : List WVal) (construct : Bool)
  | value (v : WVal)
  | threw (v : WVal)
  | keys (ks : List String)
  | numbers (values : List Float)
  | setEntry (value : Option Primitive)

/-- What the world asks of the model while it runs opaque code. `readVar`, `writeVar` and `initVar` name a binding by
its position in the names of the code (`opaqueNames`); every other request names objects by handle. -/
inductive Request where
  /-- The code ends with this value, or throws it. -/
  | done (v : WVal)
  | throw (v : WVal)
  /-- The world does not define what the code does. -/
  | unknown (why : String)
  | readVar (i : Nat)
  | writeVar (i : Nat) (v : WVal)
  | initVar (i : Nat) (v : WVal)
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
  /-- Read the primitive Set's current entry at an insertion-order index.
  A missing entry ends traversal. The value `undefined` is an entry. -/
  | setEntry (receiver : WVal) (index : Nat)
  | call (f this : WVal) (args : List WVal)
  | construct (f : WVal) (args : List WVal)
  /-- A new object whose prototype is `proto`, or `Object.prototype`. -/
  | newObject (proto : Option WVal)
  /-- A view with the fixed prototype of the observed native constructor. -/
  | newIntegerView (kind backing : String) (length : Nat) (target : WVal)
  /-- A function whose body is part `part` of the code that runs; it keeps the bindings that code was handed. -/
  | newFunction (part : Nat) (name : String) (length : Nat) (constructor : Bool)
  | prim (p : Prim) (args : List WVal)

/-- How a call of a host function ends. The world can also report an unrepresentable result. -/
inductive HostResult where
  | ret (v : Primitive)
  | throw (v : Primitive)
  | error (kind : ErrorKind) (msg : String)
  | unknown (why : String)

/-- Ambient bindings and properties of opaque host objects are distinct observations. -/
inductive HostRef where
  | binding (name : String)
  | property (receiver key : String)
  /-- `import.meta.<key>`: one observation for every module, so lowering it is
  faithful only under a promise that makes every module's read agree
  (`HostPromise.importMetaAbsent`). -/
  | importMeta (key : String)
  deriving DecidableEq, Repr

/-- A direct host read can return an opaque identity or the exact bits of a Number.
Neither result grants a handle to a CoreJS heap object. -/
inductive HostValue where
  | identity (name : String)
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
  identity : String
  htmlDda : Bool := false

/-- A supported initial snapshot for the host Error and DOMException constructors. -/
inductive ErrorRealmSnapshot where
  | chromium

/-- The ordinary-object root in the initial realm heap. -/
def objectProto : Addr :=
  ⟨0, 0⟩

/-- **The world**: the host functions that work on primitives, without their definitions. It has a state of its own
and one deterministic step: the host function `fn`, called with the receiver `this` and the arguments `args` in a
state, ends as `step` says and leaves the next state. The model says which functions it asks the world about
(`worldFunction`); any other call of a host value is a conversation (`talk`, `Told.host`). Everything proved about the
model holds for every world. -/
structure World where
  σ : Type
  init : σ
  step : (fn : String) → (this : Primitive) → (args : List Primitive) → σ → HostResult × σ
  /-- An ambient `typeof` observation may fail, throw, or change host state. -/
  globalTypeof : String → σ → Option (HostResult × σ) := fun _ _ => none
  /-- Read a host-owned identity and the resulting state. -/
  hostRef : HostRef → σ → Option (HostValue × σ) := fun _ _ => none
  /-- Classify a host object handle without running JavaScript or changing state.
  Return `none` when the handle's value is unknown or is not a host-owned object. -/
  hostObject : String → Option HostObjectIdentity := fun _ => none
  /-- Snapshot a previously allocated view's in-bounds integer element.
  This reads private bytes, without invoking JavaScript. -/
  integerElement : String → Nat → σ → Float := fun _ _ _ => 0
  /-- Assign a primitive to a string property of a host-owned identity. -/
  hostSet : String → String → Primitive → σ → Option (HostResult × σ) := fun _ _ _ _ => none
  /-- **Stage two**: opaque code, a conversation. Told what to run, or how its last request ended, the world makes its
  next request. It sees the program's objects only through what it was handed, and its own state. -/
  talk : Told → σ → Request × σ
  /-- Region-0 objects the bundle promises no code modifies, by index, each with the id of
  the promise a modification breaks (`writeObj`). -/
  sealed : List (Nat × String) := []
  /-- Keys promised absent from the null-prototype ordinary-object root. Each
  entry carries the promise id to report if a write would break the condition. -/
  absentRootKeys : List (PropertyKey × String) := []
  /-- `typeof` of the host value with this name, if the world says. ECMAScript `typeof` runs no code and an object's
  type never changes, so the answer depends on the value alone; a value whose type would change is another value. -/
  hostTypeof : String → Option String := fun _ => none
  /-- Identities whose host property presence the world models. A predicate also classifies
  identities allocated during evaluation. -/
  hostInObject : String → Bool := fun _ => false
  /-- The actual `in` result and next private host state for a classified object.
  An absent answer is unknown; it does not mean the property is absent. -/
  hostIn : String → String → σ → Option (Bool × σ) := fun _ _ _ => none
  /-- Store a handed object in a string property of a host-owned object. The
  handle is canonical and the flag records whether the object is callable. -/
  hostSetHandle : String → String → Nat → Bool → σ → Option (HostResult × σ) := fun _ _ _ _ _ => none
  /-- Observe a host property that may contain a handed object. Used when the
  ordinary ambient-reference observation has no answer. -/
  hostGetValue : String → String → σ → Option (WVal × σ) := fun _ _ _ => none
  /-- `%Error%` and `%DOMException%` observations name the constructors of
  the same realm, with the initial own properties and prototype links of
  the pinned Chromium snapshot modeled below. Those objects use the CoreJS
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

/-- The world's side of the state: its own state, and the objects it was handed, in the order it got them. -/
structure Host (W : World) where
  state : W.σ
  handed : Array Addr

structure State (W : World) where
  heap : Array (Array Obj)
  cells : Array (Array Binding)
  /-- Where allocations go. -/
  region : Nat
  /-- One entry for each `console.log`. -/
  out : Array String
  /-- The state of the world. -/
  world : Host W
  /-- How binding-derived names read, fixed when the run starts (`initialState`). Nothing writes it. -/
  display : Display

/-- Which side of the model boundary stopped evaluation. -/
inductive UnknownReason where
  | model (message : String)
  | world (message : String)
  | unansweredHostRef (ref : HostRef)
  deriving BEq

def UnknownReason.message : UnknownReason → String
  | .model message | .world message => message
  | .unansweredHostRef ref =>
    let name := match ref with
      | .binding name => name
      | .property receiver key => s!"{receiver}.{key}"
      | .importMeta key => s!"import.meta.{key}"
    s!"unsupported host reference {name}"

instance : ToString UnknownReason := ⟨UnknownReason.message⟩

/-- How a computation ends. `unknown`: it reached code the model does not define. `fuel`: the bound ran out.
`violated`: it modified an object the world seals (`World.sealed`), breaking the promise `promise`; like
`fuel`, such a run is outside what is modeled and constrains nothing. -/
inductive Res (W : World) (α : Type) where
  | ok (a : α) (s : State W)
  | throw (v : Val) (s : State W)
  | unknown (why : UnknownReason) (s : State W)
  | fuel
  | violated (promise : String)

def M (W : World) (α : Type) : Type :=
  State W → Res W α

variable {W : World}

instance : Monad (M W) where
  pure a := fun s => .ok a s
  bind m f := fun s =>
    match m s with
    | .ok a s' => f a s'
    | .throw v s' => .throw v s'
    | .unknown why s' => .unknown why s'
    | .fuel => .fuel
    | .violated promise => .violated promise

theorem M.bind_apply {α β : Type} (m : M W α) (f : α → M W β) (s : State W) :
    (m >>= f) s =
      match m s with
      | .ok a s' => f a s'
      | .throw v s' => .throw v s'
      | .unknown why s' => .unknown why s'
      | .fuel => .fuel
      | .violated promise => .violated promise :=
  rfl

instance : LawfulMonad (M W) := LawfulMonad.mk' (M W)
  (id_map := by
    intro α m
    change (m >>= fun a => pure a) = m
    funext s
    simp only [M.bind_apply]
    cases m s <;> rfl)
  (pure_bind := by intros; rfl)
  (bind_assoc := by
    intros α β γ m f g
    funext s
    simp only [M.bind_apply]
    cases m s <;> rfl)

def getState : M W (State W) := fun s => .ok s s

def modifyState (f : State W → State W) : M W Unit := fun s => .ok () (f s)

def throwVal {α : Type} (v : Val) : M W α := fun s => .throw v s

def throwErr {α : Type} (kind : ErrorKind) (msg : String) : M W α :=
  throwVal (.error kind msg)

def unknown {α : Type} (why : String) : M W α := fun s => .unknown (.model why) s

def worldUnknown {α : Type} (why : String) : M W α := fun s => .unknown (.world why) s

def outOfFuel {α : Type} : M W α := fun _ => .fuel

def violate {α : Type} (promise : String) : M W α := fun _ => .violated promise

/-- Why an operation on values does not give a value. -/
inductive Abort where
  | error (kind : ErrorKind) (msg : String)
  | unknown (why : String)

/-- An operation on values that reads no state. -/
def lift {α : Type} : Except Abort α → M W α
  | .ok a => pure a
  | .error (.error kind msg) => throwErr kind msg
  | .error (.unknown why) => unknown why

/-! ## The heap and the bindings -/

def State.objAt (s : State W) (a : Addr) : Option Obj :=
  (s.heap[a.region]?).bind (·[a.index]?)

/-- Ordinary property lookup for this key stops at the root with no own descriptor. -/
def State.RootOwnAbsent (s : State W) (key : PropertyKey) : Prop :=
  ∃ root, s.objAt objectProto = some root ∧ root.proto = none ∧ root.integerView = none ∧ root.proxy = none ∧ root.props.lookup key = none

def State.rootWriteViolation (s : State W) (a : Addr) (f : Obj → Obj) : Option String :=
  if a = objectProto then
    (s.objAt a).bind fun o =>
      let next := f o
      (W.absentRootKeys.find? fun slot => next.proto.isSome || next.integerView.isSome || next.proxy.isSome || (next.props.lookup slot.1).isSome).map Prod.snd
  else none

theorem State.rootWriteViolation_of_region {s : State W} {a : Addr} (h : a.region ≠ 0) (f : Obj → Obj) :
    s.rootWriteViolation a f = none := by
  have different : a ≠ objectProto := fun eq => h (congrArg Addr.region eq)
  simp [rootWriteViolation, different]

theorem State.rootWriteViolation_sound {s : State W} {o : Obj} {f : Obj → Obj} {key : PropertyKey}
    {promise : String} (found : s.objAt objectProto = some o) (offered : (key, promise) ∈ W.absentRootKeys)
    (allows : s.rootWriteViolation objectProto f = none) :
    (f o).proto = none ∧ (f o).integerView = none ∧ (f o).proxy = none ∧ (f o).props.lookup key = none := by
  simp only [rootWriteViolation, ↓reduceIte, found, Option.bind_some, Option.map_eq_none_iff,
    List.find?_eq_none] at allows
  have valid := allows _ offered
  cases proto : (f o).proto <;> cases view : (f o).integerView <;> cases proxy : (f o).proxy <;> cases property : (f o).props.lookup key <;>
    simp [proto, view, proxy, property] at valid ⊢

def State.cellAt (s : State W) (a : Addr) : Option Binding :=
  (s.cells[a.region]?).bind (·[a.index]?)

/-- An address that is in use names an object; `model:` marks a state the rules cannot reach. -/
def getObj (a : Addr) : M W Obj := fun s =>
  match s.objAt a with
  | some o =>
    if o.proxy.isSome then unknown "unsupported Proxy internal method" s else .ok o s
  | none => .unknown (.model "model: no object at the address") s

theorem getObj_ok {a : Addr} {s t : State W} {o : Obj}
    (h : getObj a s = .ok o t) : s.objAt a = some o ∧ o.proxy = none ∧ t = s := by
  cases hobj : s.objAt a with
  | none => simp [getObj, hobj] at h
  | some actual =>
    cases hproxy : actual.proxy with
    | none =>
      simp [getObj, hobj, hproxy] at h
      obtain ⟨rfl, rfl⟩ := h
      exact ⟨rfl, hproxy, rfl⟩
    | some proxy => simp [getObj, hobj, hproxy, unknown] at h

def alloc (o : Obj) : M W Addr := fun s =>
  match s.heap[s.region]? with
  | some objs => .ok ⟨s.region, objs.size⟩ { s with heap := s.heap.set! s.region (objs.push o) }
  | none => .unknown (.model "model: no such region") s

def modifyObj (a : Addr) (f : Obj → Obj) : M W Unit := fun s =>
  .ok () { s with heap := s.heap.modify a.region (·.modify a.index f) }

/-- Install data on a newly allocated object. This internal setup can only
update the current allocation region. -/
def initializeObj (a : Addr) (f : Obj → Obj) : M W Unit := fun s =>
  if a.region = s.region then modifyObj a f s else .ok () s

/-- Modify an object that existed before the current operation. Every such modification
(`defineOwn`, property deletion, `[[SetPrototypeOf]]`) goes through here; `modifyObj` alone only
initializes objects the same operation allocated. -/
def writeObj (a : Addr) (f : Obj → Obj) : M W Unit := fun s =>
  match (W.sealedBy a).orElse (fun _ => s.rootWriteViolation a f) with
  | some promise => violate promise s
  | none => modifyObj a (Obj.withWrite f) s

theorem writeObj_ok {a : Addr} {f : Obj → Obj} {s t : State W} {x : Unit}
    (h : (writeObj a f : M W Unit) s = .ok x t) : W.sealedBy a = none ∧ modifyObj a (Obj.withWrite f) s = .ok x t := by
  cases hs : W.sealedBy a with
  | some p => simp [writeObj, hs, violate] at h
  | none =>
    cases allowed : s.rootWriteViolation a f with
    | some p => simp [writeObj, hs, allowed, violate] at h
    | none => exact ⟨rfl, by simpa [writeObj, hs, allowed] using h⟩

theorem writeObj_of_region {a : Addr} (h : a.region ≠ 0) (f : Obj → Obj) :
    (writeObj a f : M W Unit) = modifyObj a (Obj.withWrite f) := by
  funext s
  simp [writeObj, World.sealedBy_of_region h, State.rootWriteViolation_of_region h]

def newCell (b : Binding) : M W Addr := fun s =>
  match s.cells[s.region]? with
  | some bs => .ok ⟨s.region, bs.size⟩ { s with cells := s.cells.set! s.region (bs.push b) }
  | none => .unknown (.model "model: no such region") s

private theorem modify_push {α : Type} (rows : Array (Array α)) (r : Nat) (h : r < rows.size)
    (x : α) : rows.modify r (·.push x) = rows.set! r (rows[r].push x) := by
  refine Array.ext_getElem? fun j => ?_
  rw [Array.getElem?_modify, Array.set!_eq_setIfInBounds, Array.getElem?_setIfInBounds]
  by_cases hrj : r = j
  · subst hrj; simp [h]
  · simp [hrj]

/-- `alloc`, pushing onto the region's row in place. Reading the row out of the
heap first shares it, so each allocation would copy the whole row. -/
def allocInPlace (o : Obj) : M W Addr := fun s =>
  if h : s.region < s.heap.size then
    let index := s.heap[s.region].size
    .ok ⟨s.region, index⟩ { s with heap := s.heap.modify s.region (·.push o) }
  else
    .unknown (.model "model: no such region") s

@[csimp] theorem alloc_eq_inPlace : @alloc = @allocInPlace := by
  funext W o s
  unfold alloc allocInPlace
  by_cases h : s.region < s.heap.size
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_getElem h, modify_push _ _ h]
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_none (by omega)]

/-- `newCell`, pushing onto the region's row in place (`allocInPlace`). -/
def newCellInPlace (b : Binding) : M W Addr := fun s =>
  if h : s.region < s.cells.size then
    let index := s.cells[s.region].size
    .ok ⟨s.region, index⟩ { s with cells := s.cells.modify s.region (·.push b) }
  else
    .unknown (.model "model: no such region") s

@[csimp] theorem newCell_eq_inPlace : @newCell = @newCellInPlace := by
  funext W b s
  unfold newCell newCellInPlace
  by_cases h : s.region < s.cells.size
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_getElem h, modify_push _ _ h]
  · simp only [h, ↓reduceDIte]
    rw [Array.getElem?_eq_none (by omega)]

def setCell (a : Addr) (v : Val) : M W Unit := fun s =>
  .ok ()
    { s with
      cells := s.cells.modify a.region (·.modify a.index fun b => { b with value := some v }) }

/-- New bindings, in order: each name with where its binding is. -/
def newCells : List (Name × Binding) → M W (List (Name × Addr))
  | [] => pure []
  | (x, b) :: rest => do
    let a ← newCell b
    let frame ← newCells rest
    pure ((x, a) :: frame)

/-- A new innermost frame. -/
def declare (env : Env) (bs : List (Name × Binding)) : M W Env := do
  let frame ← newCells bs
  pure { env with vars := frame ++ env.vars }

def readVar (env : Env) (x : Name) : M W Val := do
  match env.vars.lookup x with
  | none =>
    throwErr .reference s!"{x} is not defined"
  | some a =>
    match (← getState).cellAt a with
    | some { value := some v, .. } =>
      pure v
    | _ =>
      throwErr .reference s!"cannot access '{x}' before initialization"

/-- An assignment to a name. In strict code one that does not resolve throws. -/
def writeVar (env : Env) (x : Name) (v : Val) : M W Unit := do
  match env.vars.lookup x with
  | none =>
    throwErr .reference s!"{x} is not defined"
  | some a =>
    match (← getState).cellAt a with
    | some { value := some _, mutable := true } =>
      setCell a v
    | some { value := some _, mutable := false } =>
      throwErr .type "assignment to constant variable"
    | _ =>
      throwErr .reference s!"cannot access '{x}' before initialization"

/-- The declaration of a name gives it its first value. -/
def initVar (env : Env) (x : Name) (v : Val) : M W Unit :=
  match env.vars.lookup x with
  | some a => setCell a v
  | none => unknown "model: a declaration outside its scope"

/-! ## The objects of the host that every program reaches -/

def functionProto : Addr :=
  ⟨0, 1⟩

def arrayProto : Addr :=
  ⟨0, 2⟩

def asyncFunctionProto : Addr :=
  ⟨0, 3⟩

def iteratorProto : Addr :=
  ⟨0, 4⟩

def generatorProto : Addr :=
  ⟨0, 5⟩

def generatorFunctionProto : Addr :=
  ⟨0, 6⟩

def asyncIteratorProto : Addr :=
  ⟨0, 7⟩

def asyncGeneratorProto : Addr :=
  ⟨0, 8⟩

def asyncGeneratorFunctionProto : Addr :=
  ⟨0, 9⟩

def regexpProto : Addr :=
  ⟨0, 10⟩

def FuncKind.hasOwnPrototype : FuncKind → Bool
  | .normal | .generator | .asyncGenerator => true
  | _ => false

def FuncKind.instanceProto : FuncKind → Addr
  | .generator => generatorProto
  | .asyncGenerator => asyncGeneratorProto
  | _ => objectProto

def Func.intrinsicProto (f : Func) : Addr :=
  if f.kind.isAsync then asyncFunctionProto
  else
    if f.kind == .asyncGenerator then asyncGeneratorFunctionProto
    else if f.kind == .generator then generatorFunctionProto else functionProto

/-- The string-keyed members of `Object.prototype`. A program reads one from any object that has no property of that name. -/
def objectProtoMethods : List String :=
  ["__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__",
    "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf",
    "toLocaleString"]

def arrayProtoMethods : List String :=
  ["at", "concat", "copyWithin", "fill", "find", "findIndex", "findLast",
    "findLastIndex", "lastIndexOf", "pop", "push", "reverse", "shift", "unshift", "slice", "sort",
    "splice", "includes", "indexOf", "join", "keys", "entries", "values", "forEach", "filter",
    "flat", "flatMap", "map", "every", "some", "reduce", "reduceRight", "toReversed", "toSorted",
    "toSpliced", "with", "toLocaleString", "toString"]

def hostMembers (owner : String) (names : List String) : List (PropertyKey × Property) :=
  names.map fun k => (.str k, .data (.host (IntrinsicName.prototypeMethod owner k)) true false true)

/-- A writable, non-enumerable, configurable property initialized with this intrinsic identity,
for example [Array.prototype.constructor](https://tc39.es/ecma262/#sec-array.prototype.constructor). -/
def intrinsicLink (key : String) (identity : IntrinsicIdentity) : PropertyKey × Property :=
  (.str key, .data (.host identity.handle) true false true)

def hostAccessor (owner k : String) : PropertyKey × Property :=
  (.str k, .accessor (.host s!"get {owner}.{k}") (.host s!"set {owner}.{k}") false true)

def hostIterator (name : String) : PropertyKey × Property :=
  (.wellKnownSymbol .iterator, .data (.host name) true false true)

def stringTag (name : String) : PropertyKey × Property :=
  (.wellKnownSymbol .toStringTag, .data (.str name) false false true)

/-- Own properties of %AsyncFunction.prototype%. -/
def asyncFunctionPrototype : Obj :=
  { proto := some functionProto,
    props :=
      [("constructor", .data (.host "AsyncFunction") false false true), stringTag "AsyncFunction"] }

def hostTagAccessor : PropertyKey × Property :=
  (.wellKnownSymbol .toStringTag,
    .accessor (.host "get Iterator.prototype[Symbol.toStringTag]")
      (.host "set Iterator.prototype[Symbol.toStringTag]") false true)

/-- The modeled properties on the synchronous generator prototype chain. -/
def iteratorPrototype : Obj :=
  { proto := some objectProto,
    props :=
      [hostAccessor "Iterator.prototype" "constructor"] ++
        hostMembers "Iterator.prototype"
          ["reduce", "toArray", "forEach", "some", "every", "find", "map", "filter", "take", "drop",
            "flatMap"] ++
        [hostIterator IntrinsicName.iteratorPrototypeIterator, hostTagAccessor] }

def generatorBase (parent fn : Addr) (brand : String) : Obj :=
  { proto := some parent,
    props :=
      [(PropertyKey.str "constructor", Property.data (.obj fn) false false true)] ++
        hostMembers (brand ++ ".prototype") ["next", "return", "throw"] ++
        [stringTag brand] }

def generatorFunctionBase (parent : Addr) (name : String) : Obj :=
  { proto := some functionProto,
    props :=
      [("prototype", .data (.obj parent) false false true),
        ("constructor", .data (.host name) false false true), stringTag name] }

def generatorPrototype :=
  generatorBase iteratorProto generatorFunctionProto "Generator"

def generatorFunctionPrototype :=
  generatorFunctionBase generatorProto "GeneratorFunction"

def asyncIteratorPrototype : Obj :=
  { proto := some objectProto, props := [] }

def asyncGeneratorPrototype :=
  generatorBase asyncIteratorProto asyncGeneratorFunctionProto "AsyncGenerator"

def asyncGeneratorFunctionPrototype :=
  generatorFunctionBase asyncGeneratorProto "AsyncGeneratorFunction"

/-- Getters in the string-key order of the modeled realm. Their function objects
follow %RegExp.prototype% in the intrinsic heap. -/
def regexpGetters : List (String × RegExpGetter) :=
  [("dotAll", .flag 's'), ("flags", .flags), ("global", .flag 'g'), ("hasIndices", .flag 'd'),
    ("ignoreCase", .flag 'i'), ("multiline", .flag 'm'), ("source", .source), ("sticky", .flag 'y'),
    ("unicode", .flag 'u'), ("unicodeSets", .flag 'v')]

def arrayIteratorProto : Addr :=
  ⟨0, regexpProto.index + 1 + regexpGetters.length⟩

/-- NativeError constructors observed in the startup realm.
[NativeError object structure](https://tc39.es/ecma262/#sec-nativeerror-object-structure). -/
inductive NativeErrorKind where
  | range | type
  deriving DecidableEq, BEq, Repr

def NativeErrorKind.all : List NativeErrorKind := [.range, .type]

def NativeErrorKind.name : NativeErrorKind → String
  | .range => "RangeError"
  | .type => "TypeError"

def NativeErrorKind.identity (k : NativeErrorKind) : String := "%" ++ k.name ++ "%"

/-- Slots reserved after the existing prototype objects. The global object is host-owned. -/
inductive RealmSlot where
  | errorPrototype
  | errorConstructor
  | globalObject
  | promisePrototype
  | collectionPrototype (k : CollectionKind)
  | chromiumErrorPrototype
  | chromiumErrorConstructor
  | domExceptionPrototype
  | domExceptionConstructor
  | integerViewBase
  | integerViewBaseConstructor
  | integerViewPrototype (kind : IntegerViewKind)
  | integerViewConstructor (kind : IntegerViewKind)
  | nativeErrorPrototype (kind : NativeErrorKind)
  | nativeErrorConstructor (kind : NativeErrorKind)
  | mapIteratorPrototype
  | objectConstructorLink
  deriving DecidableEq, BEq, Repr

/-- The same ordered list determines addresses and materializes the corresponding objects. -/
def realmSlots : List RealmSlot :=
  [.errorPrototype, .errorConstructor, .globalObject, .promisePrototype] ++
    CollectionKind.all.map .collectionPrototype ++
    [.chromiumErrorPrototype, .chromiumErrorConstructor, .domExceptionPrototype, .domExceptionConstructor,
      .integerViewBase, .integerViewBaseConstructor] ++
    IntegerViewKind.all.map .integerViewPrototype ++ IntegerViewKind.all.map .integerViewConstructor ++
    NativeErrorKind.all.map .nativeErrorPrototype ++ NativeErrorKind.all.map .nativeErrorConstructor ++ [.mapIteratorPrototype, .objectConstructorLink]

def realmSlotAddr (slot : RealmSlot) (_present : realmSlots.contains slot = true) : Addr :=
  ⟨0, arrayIteratorProto.index + 1 + realmSlots.idxOf slot⟩

def integerViewBase : Addr := realmSlotAddr .integerViewBase (by decide)

def integerViewBaseConstructor : Addr := realmSlotAddr .integerViewBaseConstructor (by decide)

def integerViewProto (kind : IntegerViewKind) : Addr :=
  realmSlotAddr (.integerViewPrototype kind) (by cases kind <;> decide)

def integerViewConstructor (kind : IntegerViewKind) : Addr :=
  realmSlotAddr (.integerViewConstructor kind) (by cases kind <;> decide)

def errorProto : Addr :=
  realmSlotAddr .errorPrototype (by decide)

def errorConstructor : Addr :=
  realmSlotAddr .errorConstructor (by decide)

/-- An empty synthetic global object. Hosts must supply a complete snapshot before use. -/
def globalObject : Addr :=
  realmSlotAddr .globalObject (by decide)

def promiseProto : Addr :=
  realmSlotAddr .promisePrototype (by decide)

def collectionProto (k : CollectionKind) : Addr :=
  realmSlotAddr (.collectionPrototype k) (by cases k <;> decide)

def chromiumErrorProto : Addr :=
  realmSlotAddr .chromiumErrorPrototype (by decide)

def chromiumErrorConstructor : Addr :=
  realmSlotAddr .chromiumErrorConstructor (by decide)

def nativeErrorProto (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.nativeErrorPrototype kind) (by cases kind <;> decide)

def nativeErrorConstructor (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.nativeErrorConstructor kind) (by cases kind <;> decide)

def domExceptionProto : Addr :=
  realmSlotAddr .domExceptionPrototype (by decide)

def domExceptionConstructor : Addr :=
  realmSlotAddr .domExceptionConstructor (by decide)

/-- A prototype-chain link to the host-owned %Object% constructor.
The slot carries the constructor identity while its properties stay host-owned. -/
def objectConstructorLink : Addr := realmSlotAddr .objectConstructorLink (by decide)

/-- Decode a prototype link when JavaScript observes the parent value. -/
def prototypeValue (parent : Addr) : Val :=
  if parent == objectConstructorLink then .host IntrinsicName.object else .obj parent

def mapIteratorProto : Addr := realmSlotAddr .mapIteratorPrototype (by decide)

def arrayIteratorPrototype : Obj :=
  { proto := some iteratorProto,
    props := hostMembers "ArrayIterator.prototype" ["next"] ++ [stringTag "Array Iterator"] }

def regexpPrototype : Obj :=
  let getters :=
    regexpGetters.zipIdx.map fun ((name, _), i) =>
      (PropertyKey.str name,
        Property.accessor (.obj ⟨0, regexpProto.index + 1 + i⟩) .undef false true)
  { proto := some objectProto,
    props :=
      [intrinsicLink "constructor" .regExp] ++ hostMembers "RegExp.prototype" ["exec"] ++ getters ++
        hostMembers "RegExp.prototype" ["compile", "toString", "test"] ++
        [(.wellKnownSymbol .replace,
            .data (.host "RegExp.prototype[Symbol.replace]") true false true)] }

def regexpGetterObject (name : String) (getter : RegExpGetter) : Obj :=
  let label := "get " ++ name
  let f := Func.mk (.fixed label) .method false [] [.ret (.prim (.regExpGet getter) [.this])]
  { proto := some functionProto, code := some (.closure f ⟨[], .undef, none⟩ []),
    props :=
      [("length", .data (.num 0) false false true), ("name", .data (.str label) false false true)] }

def regexpObject (data : RegExpData) : Obj :=
  { proto := some regexpProto, regexp := some data,
    props := [("lastIndex", .data (.num 0) true false false)] }

def errorPrototypeFor (constructor : Val) : Obj :=
  { proto := some objectProto,
    props :=
      [("constructor", .data constructor true false true),
        ("name", .data (.str "Error") true false true),
        ("message", .data (.str "") true false true),
        ("toString", .data (.host "Error.prototype.toString") true false true)] }

def errorConstructorFor (prototype : Addr) : Obj :=
  { proto := some functionProto, code := some (.host "%Error%"),
    props :=
      [(.str "length", .data (.num 1) false false true), (.str "name", .data (.str "Error") false false true),
        (.str "prototype", .data (.obj prototype) false false false)] }

/-- The standard own properties of %Error.prototype%. Outside a pinned realm,
its constructor and `toString` remain opaque host functions. -/
def errorPrototype : Obj := errorPrototypeFor (.host "%Error%")

/-- The standard own properties of %Error%. Calling or constructing it uses its opaque host function. -/
def errorConstructorObject : Obj := errorConstructorFor errorProto

/-- Additional own properties in the pinned Chromium realm. -/
def chromiumErrorConstructorObject : Obj :=
  let ctor := errorConstructorFor chromiumErrorProto
  { ctor with props := ctor.props ++ hostMembers "Error" ["captureStackTrace", "isError"] ++
    [(.str "stackTraceLimit", .data (.num 10) true true true)] }

/-- Web IDL legacy constants, installed in the same order on both DOMException objects. -/
def domExceptionConstants : List (PropertyKey × Property) :=
  ["INDEX_SIZE_ERR", "DOMSTRING_SIZE_ERR", "HIERARCHY_REQUEST_ERR", "WRONG_DOCUMENT_ERR",
    "INVALID_CHARACTER_ERR", "NO_DATA_ALLOWED_ERR", "NO_MODIFICATION_ALLOWED_ERR", "NOT_FOUND_ERR",
    "NOT_SUPPORTED_ERR", "INUSE_ATTRIBUTE_ERR", "INVALID_STATE_ERR", "SYNTAX_ERR",
    "INVALID_MODIFICATION_ERR", "NAMESPACE_ERR", "INVALID_ACCESS_ERR", "VALIDATION_ERR",
    "TYPE_MISMATCH_ERR", "SECURITY_ERR", "NETWORK_ERR", "ABORT_ERR", "URL_MISMATCH_ERR",
    "QUOTA_EXCEEDED_ERR", "TIMEOUT_ERR", "INVALID_NODE_TYPE_ERR", "DATA_CLONE_ERR"].zipIdx.map
    fun (key, i) => (.str key, .data (.num (Float.ofNat (i + 1))) false true false)

def domExceptionPrototype : Obj :=
  let getters := ["code", "name", "message"].map fun key =>
    (PropertyKey.str key, Property.accessor (.host s!"get DOMException.prototype.{key}") .undef true true)
  { proto := some chromiumErrorProto,
    props := getters ++ domExceptionConstants ++
      [(PropertyKey.str "constructor", .data (.obj domExceptionConstructor) true false true), stringTag "DOMException"] }

def domExceptionConstructorObject : Obj :=
  { proto := some functionProto, code := some (.host "%DOMException%"),
    props :=
      [(PropertyKey.str "length", Property.data (.num 0) false false true),
        (.str "name", .data (.str "DOMException") false false true),
        (.str "prototype", .data (.obj domExceptionProto) false false false)] ++ domExceptionConstants }

/-- The intrinsic prototype exists even without a global Promise binding.
Its constructor and methods can use the synchronous setup protocol. -/
def promisePrototype : Obj :=
  { proto := some objectProto,
    props :=
      (PropertyKey.str "constructor", Property.data (.host IntrinsicName.promise) true false true) ::
        (hostMembers "Promise.prototype" ["then", "catch", "finally"] ++ [stringTag "Promise"]) }

/-- All modeled Promises start pending and inherit from the realm's Promise prototype. -/
def pendingPromiseObject : Obj :=
  { proto := some promiseProto, props := [], promise := some .pending }

/-- An intrinsic collection prototype (ECMA-262 § 24.1.3, 24.2.4, 24.3.3, 24.4.3).
Every method is a host value; `size` has no setter. `Map.prototype[@@iterator]`
is `entries`, and `Set.prototype.keys` and `[@@iterator]` are `values`. -/
def collectionPrototype (k : CollectionKind) : Obj :=
  let owner := k.global ++ ".prototype"
  let size : PropertyKey × Property :=
    ("size", .accessor (.host s!"get {owner}.size") .undef false true)
  let members :=
    match k with
    | .map =>
      hostMembers owner ["clear", "delete", "entries", "forEach", "get", "has", "keys", "set"] ++
        [size] ++ [intrinsicLink "values" ⟨IntrinsicName.mapPrototypeValues⟩, hostIterator "Map.prototype.entries"]
    | .set =>
      hostMembers owner
          ["add", "clear", "delete", "difference", "entries", "forEach", "has", "intersection",
            "isDisjointFrom", "isSubsetOf", "isSupersetOf"] ++
        [(PropertyKey.str "keys", Property.data (.host "Set.prototype.values") true false true),
          size] ++
        hostMembers owner ["symmetricDifference", "union", "values"] ++
        [hostIterator "Set.prototype.values"]
    | .weakMap => hostMembers owner ["delete", "get", "has", "set"]
    | .weakSet => hostMembers owner ["add", "delete", "has"]
  { proto := some objectProto,
    props :=
      (PropertyKey.str "constructor", Property.data (.host k.identity) true false true) ::
        (members ++ [stringTag k.global]) }

def fixedProperty (key : PropertyKey) (value : Val) : PropertyKey × Property :=
  (key, .data value false false false)

def constructorLink (addr : Addr) : PropertyKey × Property :=
  ("constructor", .data (.obj addr) true false true)

def nativeFunctionProperties (name : String) (length : Nat) : List (PropertyKey × Property) :=
  [("length", .data (.num (Float.ofNat length)) false false true),
   ("name", .data (.str name) false false true)]

def integerViewBaseObject : Obj :=
  { proto := some objectProto,
    props := [constructorLink integerViewBaseConstructor] ++
      ["buffer", "byteLength", "byteOffset", "length"].map (hostAccessor "TypedArray.prototype") ++
      hostMembers "TypedArray.prototype"
        ["at", "copyWithin", "entries", "every", "fill", "filter", "find", "findIndex",
         "findLast", "findLastIndex", "forEach", "includes", "indexOf", "join", "keys",
         "lastIndexOf", "map", "reduce", "reduceRight", "reverse", "set", "slice", "some",
         "sort", "subarray", "toLocaleString", "toReversed", "toSorted", "values", "with"] ++
      [((PropertyKey.str "toString"), .data (.host "Array.prototype.toString") true false true),
       hostIterator "TypedArray.prototype.values",
       (.wellKnownSymbol .toStringTag, .accessor (.host "get TypedArray.prototype.[Symbol.toStringTag]") .undef false true)] }

/-- Materialize the reserved slots in the same order used by `realmSlotAddr`. -/
def realmSlotObject : RealmSlot → Obj
  | .objectConstructorLink => { proto := some functionProto, code := some (.host IntrinsicName.object), props := [] }
  | .mapIteratorPrototype =>
    { proto := some iteratorProto,
      props := [intrinsicLink "next" ⟨IntrinsicName.mapIteratorPrototypeNext⟩, stringTag "Map Iterator"] }
  | .errorPrototype => errorPrototype
  | .errorConstructor => errorConstructorObject
  | .globalObject => { proto := none, props := [] }
  | .promisePrototype => promisePrototype
  | .collectionPrototype k => collectionPrototype k
  | .chromiumErrorPrototype => errorPrototypeFor (.obj chromiumErrorConstructor)
  | .chromiumErrorConstructor => chromiumErrorConstructorObject
  | .nativeErrorPrototype kind =>
    { proto := some chromiumErrorProto, props := [constructorLink (nativeErrorConstructor kind),
      ("name", .data (.str kind.name) true false true), ("message", .data (.str "") true false true)] }
  | .nativeErrorConstructor kind =>
    { proto := some chromiumErrorConstructor, code := some (.host kind.identity),
      props := nativeFunctionProperties kind.name 1 ++ [fixedProperty "prototype" (.obj (nativeErrorProto kind))] }
  | .domExceptionPrototype => domExceptionPrototype
  | .domExceptionConstructor => domExceptionConstructorObject
  | .integerViewBase => integerViewBaseObject
  | .integerViewBaseConstructor =>
    { proto := some functionProto, code := some (.host "%TypedArray%"),
      props := nativeFunctionProperties "TypedArray" 0 ++
        [fixedProperty "prototype" (.obj integerViewBase)] ++
        hostMembers "TypedArray" ["from", "of"] }
  | .integerViewPrototype kind =>
    { proto := some integerViewBase,
      props := [constructorLink (integerViewConstructor kind),
        fixedProperty "BYTES_PER_ELEMENT" (.num (Float.ofNat kind.width))] }
  | .integerViewConstructor kind =>
    { proto := some integerViewBaseConstructor, code := some (.host kind.name),
      props := nativeFunctionProperties kind.name 3 ++
        [fixedProperty "prototype" (.obj (integerViewProto kind)),
         fixedProperty "BYTES_PER_ELEMENT" (.num (Float.ofNat kind.width))] }

/-- The intrinsic prototypes, with every member a value of the host. `Function.prototype` is itself callable. -/
def builtins : Array Obj :=
  #[{ proto := none,
      props :=
        [intrinsicLink "constructor" .object] ++ hostMembers "Object.prototype" objectProtoMethods ++
          [hostAccessor "Object.prototype" "__proto__"] },
      { proto := some objectProto, code := some (.host "Function.prototype"),
        props :=
          [(PropertyKey.str "length", Property.data (.num 0) false false true),
              ("name", .data (.str "") false false true),
              (.wellKnownSymbol .hasInstance,
                .data (.host "Function.prototype[Symbol.hasInstance]") false false false),
              hostAccessor "Function.prototype" "arguments",
              hostAccessor "Function.prototype" "caller"] ++
            hostMembers "Function.prototype" ["apply", "bind", "call"] ++
            [intrinsicLink "constructor" .function] ++ hostMembers "Function.prototype" ["toString"] },
      { proto := some objectProto, array := true,
        props :=
          ("length", .data (.num 0) true false false) ::
            ([intrinsicLink "constructor" .array] ++ hostMembers "Array.prototype" arrayProtoMethods ++
              [hostIterator "Array.prototype.values"]) },
      asyncFunctionPrototype, iteratorPrototype, generatorPrototype, generatorFunctionPrototype,
      asyncIteratorPrototype, asyncGeneratorPrototype, asyncGeneratorFunctionPrototype,
      regexpPrototype] ++
    (regexpGetters.map fun (k, g) => regexpGetterObject k g).toArray ++
    #[arrayIteratorPrototype] ++
    (realmSlots.map realmSlotObject).toArray

example : builtins.size = arrayIteratorProto.index + 1 + realmSlots.length := by decide

example : realmSlots.eraseDups.length = realmSlots.length := by decide

example :
    errorProto ≠ errorConstructor ∧ errorProto ≠ globalObject ∧ errorConstructor ≠ globalObject := by
  decide

/-! ## The host functions the world answers for -/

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
  hostNamespaces.flatMap fun (owner, keys) => keys.map fun key => (IntrinsicIdentity.staticMethod owner key).handle

/-- Does the world answer for the host function `name`? `some true`: a method, which also takes its receiver. -/
def worldFunction (name : String) : Option Bool :=
  if (qualifiedMembers IntrinsicName.prototypeMethod worldMethodNames).contains name then some true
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

/-- An empty intrinsic collection has no own properties. Maps and Sets
carry their entries in private slots. Weak collection brands remain opaque. -/
def collectionObject (k : CollectionKind) : Obj :=
  { proto := some (collectionProto k), props := [],
    setData := if k == .set then some [] else none,
    mapData := if k == .map then some [] else none }

/-- An Array constructor result. A numeric single argument sets the length
without creating an indexed property; all other arguments create dense data
properties. Keeping length separate avoids allocating billions of holes. -/
def constructedArrayObject (length : Nat) (values : List Val) : Obj :=
  { proto := some arrayProto, array := true,
    props :=
      (values.zipIdx.map fun (v, i) =>
        (PropertyKey.str (toString i), Property.data v true true true)) ++
        [(PropertyKey.str "length",
            Property.data (.num (Float.ofNat length)) true false false)] }

/-- `%Array%` as a function or as its own new target. The one-number form
accepts exactly a uint32 length, including negative zero. -/
def constructArray (args : List Val) : M W Val :=
  match args with
  | [.num n] =>
    let length := (Num.truncInt n).toNat
    if n == Float.ofNat length && length ≤ 4294967295 then
      .obj <$> alloc (constructedArrayObject length [])
    else
      throwErr .range "invalid array length"
  | _ =>
    if args.length ≤ 4294967295 then
      .obj <$> alloc (constructedArrayObject args.length args)
    else
      throwErr .range "invalid array length"

/-- Validate the source and flags before allocating the instance. Restrict the
constructor to patterns whose stored spelling is already their observable source. -/
def regexpConstructorData (args : List Val) : Except String RegExpData := do
  let (input, flags) ← match args with
    | [.str input] => pure (input, "")
    | [.str input, .str rawFlags] => do
      let some flags := rawFlags.toString? | throw "ill-formed RegExp flags"
      pure (input, flags)
    | _ => throw "RegExp constructor requires a primitive source string and optional flags string"
  let some source := input.toString? | throw "ill-formed RegExp source"
  unless flags.isEmpty || flags == "g" || flags == "i" do throw "unsupported RegExp constructor flags"
  unless validConstructedSource source flags do throw "unsupported or invalid RegExp constructor pattern"
  return ⟨source, flags⟩

/-- Allocate a RegExp only after its supported constructor arguments pass validation. -/
def constructRegExp (args : List Val) : M W Val := do
  match regexpConstructorData args with
  | .error why => unknown why
  | .ok data => .obj <$> alloc (regexpObject data)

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

/-! ## Conversions and operators -/

def needsPrimitive {α : Type} : Except Abort α :=
  .error (.unknown "an object is converted to a primitive")

def inspectsHost {α : Type} (name : String) : Except Abort α :=
  .error (.unknown s!"host value {name} is inspected")

def toBoolean (v : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) : Except Abort Bool :=
  match v with
  | .undef | .null => pure false
  | .bool b => pure b
  | .num n => pure (!(n == 0.0 || n.isNaN))
  | .str s => pure (!s.isEmpty)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ | .obj _ | .error .. => pure true
  | .host name =>
    match hostObject name with
    | some object => pure (!object.htmlDda)
    | none => inspectsHost name

def toNumber : Val → Except Abort Float
  | .undef => pure Num.nan
  | .null => pure 0.0
  | .bool b => pure (if b then 1.0 else 0.0)
  | .num n => pure n
  | .str s => pure ((Num.ofString <$> s.toString?).getD Num.nan)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => .error (.error .type "cannot convert a symbol to a number")
  | .obj _ | .error .. => needsPrimitive
  | .host name => inspectsHost name

/-- Clamp a slice bound against the length after primitive ToIntegerOrInfinity. -/
def relativeSliceIndex (length : Nat) (arg : Primitive) : Except Abort Nat := do
  let n ← toNumber arg.val
  if n.isInf then return if n < 0 then 0 else length
  let index := Num.truncInt n
  return if index < 0 then (Int.ofNat length + index).toNat else min length index.toNat

def toStr : Val → Except Abort JSString
  | .undef => pure "undefined"
  | .null => pure "null"
  | .bool b => pure (if b then "true" else "false")
  | .num n => pure (Num.toString n : String)
  | .str s => pure s
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => .error (.error .type "cannot convert a symbol to a string")
  | .obj _ | .error .. => needsPrimitive
  | .host name => inspectsHost name

/-- Allocate an identity for an unregistered symbol in the current unit's region. -/
def allocSymbol : M W Val :=
  .symbol <$> alloc { proto := none, props := [] }

/-- `Symbol(description)` converts a supplied description before allocating. The evaluator records the identity;
reading the description is outside its fragment. -/
def symbolCreate : Val → M W Val
  | .undef => allocSymbol
  | description => lift (toStr description) >>= fun _ => allocSymbol

/-- `Symbol.for(key)` (ECMA-262 § Symbol.for): ToString of `key`, then the registry's symbol for that string. A key
that needs user code to convert (an object) ends the run, as every such conversion does (`needsPrimitive`). -/
def symbolFor (key : Val) : M W Val := do
  let key ← lift (toStr key)
  pure (.registeredSymbol key)

/-- `Symbol.keyFor(sym)` (ECMA-262 § Symbol.keyFor): the key of a registered symbol; `undefined` for any other symbol,
the well-known ones included. -/
def symbolKeyFor : Val → M W Val
  | .registeredSymbol key => pure (.str key)
  | .wellKnownSymbol _ | .symbol _ => pure .undef
  | .host name => unknown s!"host value {name} is inspected"
  | .undef | .null | .bool _ | .num _ | .str _ | .obj _ | .error .. =>
    throwErr .type "Symbol.keyFor needs a symbol"

/-- SameValueZero on primitives whose values are represented directly. -/
def Primitive.sameValueZero : Primitive → Primitive → Bool
  | .undef, .undef | .null, .null => true
  | .bool a, .bool b => a == b
  | .num a, .num b => a == b || (a.isNaN && b.isNaN)
  | .str a, .str b => a == b
  | _, _ => false

def isNullish : Val → Bool
  | .undef | .null => true
  | _ => false

def canonicalCollectionKey : Primitive → Primitive
  | .num n => .num (if n == 0 then 0 else n)
  | key => key

def readPrimitiveSet : Val → M W (List Primitive)
  | .obj address => do
    let some entries := (← getObj address).setData | throwErr .type "incompatible Set receiver"
    pure entries
  | .host name => unknown s!"cannot determine the Set brand of host value {name}"
  | _ => throwErr .type "incompatible Set receiver"

def setAdd (receiver value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let entries ← readPrimitiveSet (.obj address)
    match value.primitive? with
    | some key =>
      if entries.any (·.sameValueZero key) then
        pure (.obj address)
      else
        writeObj address fun o => {o with setData := some (entries ++ [canonicalCollectionKey key])}
        pure (.obj address)
    | none => unknown "Set.add requires a represented primitive key"
  | .host name => unknown s!"cannot determine the Set brand of host value {name}"
  | _ => throwErr .type "incompatible Set receiver"

def setHas (receiver value : Val) : M W Val := do
  let entries ← readPrimitiveSet receiver
  let some key := value.primitive? | unknown "Set.has requires a represented primitive key"
  pure (.bool (entries.any (·.sameValueZero key)))

def setSize (receiver : Val) : M W Val := do
  let entries ← readPrimitiveSet receiver
  pure (.num (Float.ofNat entries.length))

def readMap : Val → M W (List (Primitive × Val))
  | .obj address => do
    let some entries := (← getObj address).mapData | throwErr .type "incompatible Map receiver"
    pure entries
  | .host name => unknown s!"cannot determine the Map brand of host value {name}"
  | _ => throwErr .type "incompatible Map receiver"

def mapHas (receiver key : Val) : M W Val := do
  let entries ← readMap receiver
  let some key := key.primitive? | unknown "Map.has requires a represented primitive key"
  pure (.bool (entries.any (fun entry => key.sameValueZero entry.1)))

/-- `Map.prototype.values` uses [CreateMapIterator](https://tc39.es/ecma262/#sec-createmapiterator)
with the value iteration kind. This model does not yet create key or entry iterators. -/
def mapValues (receiver : Val) : M W Val := do
  let _ ← readMap receiver
  let .obj source := receiver | unknown "Map.values requires a modeled receiver"
  let iterator ← alloc { proto := some mapIteratorProto, props := [], mapValueCursor := some ⟨some source, 0⟩ }
  pure (.obj iterator)

def iteratorResult (value : Val) (done : Bool) : M W Val := do
  let result ← alloc { proto := some objectProto, props := [
    ("value", .data value true true true), ("done", .data (.bool done) true true true)] }
  pure (.obj result)

/-- Resume the modeled [Map Iterator](https://tc39.es/ecma262/#sec-%mapiteratorprototype%.next).
The model represents the iterator's suspended execution with a cursor. -/
def mapIteratorNext (receiver : Val) : M W Val := do
  let .obj a := receiver | throwErr .type "incompatible Map iterator receiver"
  let obj ← getObj a
  let some cursor := obj.mapValueCursor | throwErr .type "incompatible Map iterator receiver"
  let some source := cursor.source | iteratorResult .undef true
  let entries ← readMap (.obj source)
  match entries[cursor.index]? with
  | some (_, value) =>
    modifyObj a (fun o => {o with mapValueCursor := some {cursor with index := cursor.index + 1} })
    iteratorResult value false
  | none =>
    modifyObj a (fun o => {o with mapValueCursor := some {cursor with source := none} })
    iteratorResult .undef true

def mapGet (receiver key : Val) : M W Val := do
  let entries ← readMap receiver
  let some key := key.primitive? | unknown "Map.get requires a represented primitive key"
  return match entries.find? (fun entry => key.sameValueZero entry.1) with
    | some (_, value) => value
    | none => .undef

/-- Map insertion replaces the value of an existing SameValueZero key in place. -/
def insertMapEntry (key : Primitive) (value : α) : List (Primitive × α) → List (Primitive × α)
  | [] => [(canonicalCollectionKey key, value)]
  | (oldKey, oldValue) :: rest =>
    if key.sameValueZero oldKey then (oldKey, value) :: rest
    else (oldKey, oldValue) :: insertMapEntry key value rest

def mapSet (receiver key value : Val) : M W Val :=
  match receiver with
  | .obj address => do
    let entries ← readMap (.obj address)
    match key.primitive? with
    | some k =>
      writeObj address fun o => {o with mapData := some (insertMapEntry k value entries)}
      pure (.obj address)
    | none => unknown "Map.set requires a represented primitive key"
  | .host name => unknown s!"cannot determine the Map brand of host value {name}"
  | _ => throwErr .type "incompatible Map receiver"

def guardedWordReplacement (obj proto : Obj) (text literal : JSString) :
    Option (Bool × JSString) := do
  let rx ← obj.regexp
  let [(PropertyKey.str "lastIndex", Property.data (.num index) true false false)] := obj.props | none
  guard (index.toBits == 0 && obj.proto == some regexpProto && proto.props == regexpPrototype.props)
  return (rx.flags.contains 'g', ← rx.replaceLiteral text literal)

/-- Handle the intrinsic String replacement path only for an ordinary, untouched RegExp,
a literal replacement, and patterns accepted by `RegExpData.replaceLiteral`. -/
def regexpWordReplace (receiver search replacement : Val) : M W Val :=
  match search, receiver, replacement with
  | .obj a, .str text, .str literal => do
    let obj ← getObj a
    let proto ← getObj regexpProto
    match guardedWordReplacement obj proto text literal with
    | some (true, result) =>
      writeObj a id
      pure (.str result)
    | some (false, result) => pure (.str result)
    | none => unknown "unsupported RegExp replacement pattern, descriptor or substitution"
  | _, _, _ => unknown "RegExp replacement needs primitive strings and a modeled RegExp"

def regexpWordReplaceCall (name : String) (this : Val) (args : List Val) : Bool :=
  name == "String.prototype.replace" &&
    (match this, args with
    | .str _, .obj _ :: .str _ :: _ => true
    | _, _ => false)

def regexpWordReplaceEligible (state : State W) (name : String) (this : Val)
    (args : List Val) : Bool :=
  match this, args with
  | .str text, .obj a :: .str literal :: _ =>
    if !regexpWordReplaceCall name this args then false
    else
      match state.objAt a, state.objAt regexpProto with
      | some obj, some proto => (guardedWordReplacement obj proto text literal).isSome
      | _, _ => false
  | _, _ => false

/-- IsArray reads the modeled array brand. An opaque object may be a Proxy
whose target and revocation state belong to the host. -/
def arrayIsArray : Val → M W Val
  | .obj a => do
    return .bool (← getObj a).array
  | .host name => unknown s!"cannot determine the array brand of host value {name}"
  | _ => pure (.bool false)

/-- SetIntegrityLevel(frozen) retains the value or accessor functions and the
enumerable flag of each own property. -/
def Property.freeze : Property → Property
  | .data v _ enumerable _ => .data v false enumerable false
  | .accessor g s enumerable _ => .accessor g s enumerable false
  | .named name _ enumerable _ => .named name false enumerable false

def Obj.freeze (o : Obj) : Obj :=
  {o with frozen := true, props := o.props.map fun (key, p) => (key, p.freeze)}

theorem Obj.withWrite_freeze (o : Obj) : Obj.withWrite Obj.freeze o = o.freeze := by
  have same (p : Property) : p.freeze.enumerable = p.enumerable := by cases p <;> rfl
  have shape : o.freeze.forInShape = o.forInShape := by
    simp [Obj.freeze, Obj.forInShape, List.map_map, Function.comp_def, same]
  unfold Obj.withWrite
  cases h : o.forInRevision with
  | none => rfl
  | some revision =>
    have proto : o.freeze.proto = o.proto := rfl
    simp only [proto, shape, bne_self_eq_false, Bool.false_or, Bool.false_eq_true, ↓reduceIte]
    cases o
    simp_all [Obj.freeze]

/-- Ordinary modeled objects keep their address. A primitive is already
frozen. Opaque objects may be proxies and stay on the host-call route. -/
def objectFreeze (arg : Val) : M W Val := do
  match arg with
  | .obj a =>
    if ((← getObj a).integerView.any (·.length != 0)) then
      unknown "freezing a nonempty typed array"
    writeObj a Obj.freeze
    pure arg
  | .host _ | .error .. => unknown "Object.freeze requires the opaque object's internal methods"
  | _ => pure arg

/-- The object a value is, for a standard function that takes one. -/
def requireObj (what : String) : Val → M W Addr
  | .obj a => pure a
  | .error .. => unknown "an engine error is inspected"
  | .host name => unknown s!"host value {name} is inspected"
  | _ => throwErr .type s!"{what} is not an object"

/-- Create a fresh ordinary object with the supplied prototype. -/
def objectCreate (args : List Val) : M W Val := do
  let parent ←
    match args.getD 0 .undef with
    | .null => pure none
    | v => some <$> requireObj "object prototype" v
  if (args.getD 1 .undef) matches .undef then
    .obj <$> alloc { proto := parent, props := [] }
  else
    unknown "Object.create with properties"

/-- An ECMAScript array-index property name: canonical decimal spelling, excluding `2^32 - 1`. -/
def arrayIndex? (key : String) : Option Nat := do
  let index ← key.toNat?
  if index < 4294967295 ∧ toString index = key then
    some index
  else
    none

/-- Own keys in order: array indices numerically, other strings in insertion order, then symbols. -/
def ownPropertyKeys (props : List (PropertyKey × Property)) : List PropertyKey :=
  let indexed : List (Nat × PropertyKey) :=
    props.filterMap fun (key, _) => (key.string? >>= arrayIndex?).map (·, key)
  (indexed.mergeSort fun a b => decide (a.1 ≤ b.1)).map (·.2) ++
    props.filterMap
      (fun (key, _) =>
        if key.string?.any (fun name => (arrayIndex? name).isNone) then some key else none) ++
    props.filterMap fun (key, _) => if key.string?.isNone then some key else none

def Obj.orderedOwnKeys (o : Obj) : List PropertyKey :=
  let ordinary := ownPropertyKeys o.props
  match o.integerView with
  | some view => (List.range view.length).map (fun i => .str (toString i)) ++ ordinary
  | none => ordinary

inductive OwnKeyKind where
  | all | names | symbols

def OwnKeyKind.ofIntrinsic? : String → Option OwnKeyKind
  | IntrinsicName.reflectOwnKeys => some .all
  | IntrinsicName.objectGetOwnPropertyNames => some .names
  | IntrinsicName.objectGetOwnPropertySymbols => some .symbols
  | _ => none

def OwnKeyKind.value (kind : OwnKeyKind) (key : PropertyKey) : Option Val :=
  match key with
  | .str name => if kind matches .symbols then none else some (.str name)
  | symbol => if kind matches .names then none else symbol.symbolValue?

def OwnKeyKind.values (kind : OwnKeyKind) (object : Obj) : List Val :=
  -- For the symbol suffix, indexes do not affect the answer. In particular,
  -- no synthetic typed-array indexes need to be materialized.
  let keys := if kind matches .symbols then object.props.map Prod.fst else object.orderedOwnKeys
  keys.filterMap kind.value

/-- Reflect.ownKeys requires an object. The two Object methods instead box
primitives, of which only strings have own keys. -/
def reflectedOwnKeys (kind : OwnKeyKind) (target : Val) : M W Val :=
  match target with
  | .obj a => do
    let o ← getObj a
    constructArray (kind.values o)
  | .host _ | .error .. => unknown "own-key reflection requires the opaque object's internal methods"
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | primitive =>
    match kind, primitive with
    | .all, _ => throwErr .type "Reflect.ownKeys requires an object"
    | .names, .str string =>
      constructArray (((List.range string.length).map fun i => .str (toString i)) ++ [.str "length"])
    | _, _ => constructArray []

/-- Dispatch collection methods, RegExp replacement, and calls to a primitive world step. -/
def integerViewBrand : Val → M W (Option IntegerView)
  | .obj a => (·.integerView) <$> getObj a
  | .host name => unknown s!"cannot determine the typed array brand of {name}"
  | _ => pure none

def integerViewGetter (key : String) (receiver : Val) : M W Val := do
  let view ← integerViewBrand receiver
  if key == "[Symbol.toStringTag]" then
    return view.map (fun v => .str v.kind.name) |>.getD .undef
  let some view := view | throwErr .type "typed array getter requires a typed array"
  fun s =>
    match W.hostRef (.property view.backing key) s.world.state with
    | some (value, state) => .ok value.val { s with world := { s.world with state } }
    | none => unknown s!"unsupported typed array metadata {key}" s

def hostCallRemaining (name : String) (this : Val) (args : List Val) : M W Val :=
  if let some key := name.dropPrefix? "get TypedArray.prototype." then
    integerViewGetter key.toString this
  else if name == "Set.prototype.add" then setAdd this (args.headD .undef)
  else if name == "Set.prototype.has" then setHas this (args.headD .undef)
  else if name == "get Set.prototype.size" then setSize this
  else if name == "Map.prototype.has" then mapHas this (args.headD .undef)
  else if name == "Map.prototype.get" then mapGet this (args.headD .undef)
  else if name == "Map.prototype.set" then mapSet this (args.headD .undef) (args[1]?.getD .undef)
  else if regexpWordReplaceCall name this args then
    match args with
    | search :: replacement :: _ => regexpWordReplace this search replacement
    | _ => unknown "RegExp replacement needs a search value and replacement string"
  else
    match worldArgs name this args with
    | none => unknown s!"host function {name} is called"
    | some (this, args) => fun s =>
      let (result, state) := W.step name this args s.world.state
      fromWorld { s with world := { s.world with state } } result

/-- A call of the host function `name`: CoreJS handles the modeled intrinsics and dispatches other supported
functions to the world's step. -/
def hostCall (name : String) (this : Val) (args : List Val) : M W Val :=
  if name == IntrinsicName.throwTypeError then throwErr .type "strict arguments callee"
  else if name == IntrinsicName.symbol then symbolCreate (args.headD .undef)
  else if name == IntrinsicName.symbolFor then symbolFor (args.headD .undef)
  else if name == IntrinsicName.symbolKeyFor then symbolKeyFor (args.headD .undef)
  else if name == IntrinsicName.array then constructArray args
  else if name == IntrinsicName.arrayIsArray then arrayIsArray (args.headD .undef)
  else if name == IntrinsicName.regExp then constructRegExp args
  else if name == IntrinsicName.objectCreate then objectCreate args
  else if name == IntrinsicName.objectFreeze then objectFreeze (args.headD .undef)
  else if let some kind := OwnKeyKind.ofIntrinsic? name then reflectedOwnKeys kind (args.headD .undef)
  else hostCallRemaining name this args

/-- Does `hostCall` answer this call itself? A call of any other host value is a conversation with the world
(`Told.host`). -/
def hostAnswers (state : State W) (name : String) (this : Val) (args : List Val) : Bool :=
  name == IntrinsicName.throwTypeError || name == IntrinsicName.symbol ||
    name == IntrinsicName.symbolFor || name == IntrinsicName.symbolKeyFor ||
    name == IntrinsicName.array ||
    (name == IntrinsicName.arrayIsArray && !(args.headD .undef matches .host _)) ||
    name == IntrinsicName.regExp ||
    name == IntrinsicName.objectCreate ||
    (name == IntrinsicName.objectFreeze && !(args.headD .undef matches .host _ | .error ..)) ||
    ((OwnKeyKind.ofIntrinsic? name).isSome && !(args.headD .undef matches .host _ | .error ..)) ||
    (name == "Set.prototype.add" && !(this matches .host _) && (args.headD .undef).primitive?.isSome) ||
    (["Set.prototype.has", "get Set.prototype.size", "Map.prototype.has", "Map.prototype.get", "Map.prototype.set"].contains name &&
      !(this matches .host _)) ||
    name.startsWith "get TypedArray.prototype." ||
    regexpWordReplaceEligible state name this args ||
    (worldArgs name this args).isSome

def isCallable (s : State W) : Val → Bool
  | .obj a => (s.objAt a).any fun o => o.proxy.map (·.callable) |>.getD o.code.isSome
  | _ => false

/-- ECMAScript typeof result spellings. Worlds still exchange JS strings. -/
inductive TypeofTag where
  | undefined | object | boolean | number | string | symbol | function | bigint

def TypeofTag.text : TypeofTag → String
  | .undefined => "undefined"
  | .object => "object"
  | .boolean => "boolean"
  | .number => "number"
  | .string => "string"
  | .symbol => "symbol"
  | .function => "function"
  | .bigint => "bigint"

/-- Type of a known intrinsic identity, independent of which binding or
property produced it. Opaque identities still require a world observation. -/
def intrinsicType? : String → Option TypeofTag
  | "Number" | IntrinsicName.symbol | IntrinsicName.symbolFor | IntrinsicName.symbolKeyFor
  | IntrinsicName.array | IntrinsicName.arrayIsArray | IntrinsicName.regExp
  | IntrinsicName.function | IntrinsicName.object | IntrinsicName.objectCreate
  | IntrinsicName.objectDefineProperties | IntrinsicName.objectFreeze
  | IntrinsicName.objectGetOwnPropertyDescriptors | IntrinsicName.objectGetOwnPropertyNames
  | IntrinsicName.objectGetOwnPropertySymbols | IntrinsicName.reflectOwnKeys
  | IntrinsicName.throwTypeError => some .function
  | IntrinsicName.math | IntrinsicName.reflect => some .object
  | id => if staticFunctionIdentities.contains id then some .function
    else (CollectionKind.ofIdentity? id).map fun _ => .function

def HostValue.typeof? (hostTypeof : String → Option String) : HostValue → Option String
  | .identity id => ((intrinsicType? id).map TypeofTag.text).orElse fun _ => hostTypeof id
  | .number _ => some TypeofTag.number.text
  | .undef => some TypeofTag.undefined.text

def typeOf (s : State W) : Val → Except Abort String
  | .undef => pure TypeofTag.undefined.text
  | .null => pure TypeofTag.object.text
  | .bool _ => pure TypeofTag.boolean.text
  | .num _ => pure TypeofTag.number.text
  | .str _ => pure TypeofTag.string.text
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure TypeofTag.symbol.text
  | .obj a => pure (if isCallable s (.obj a) then TypeofTag.function.text else TypeofTag.object.text)
  | .error .. => pure TypeofTag.object.text
  | .host name =>
    match (HostValue.identity name).typeof? W.hostTypeof with
    | some t => pure t
    | none => inspectsHost name

/-- `===`. Whether two error objects of the engine are one object is not recorded. -/
def strictEq (a b : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) :
    Except Abort Bool :=
  match a, b with
  | .host a, .host b =>
    if (intrinsicType? a).isSome && (intrinsicType? b).isSome then pure (a == b)
    else match hostObject a, hostObject b with
      | some left, some right => pure (left.identity == right.identity)
      | none, _ => inspectsHost a
      | _, none => inspectsHost b
  | .host name, _ | _, .host name =>
    if (hostObject name).isSome then pure false else inspectsHost name
  | .error .., .error .. => .error (.unknown "two engine errors are compared")
  | .undef, .undef | .null, .null => pure true
  | .wellKnownSymbol a, .wellKnownSymbol b => pure (a == b)
  | .bool a, .bool b => pure (a == b)
  | .num a, .num b => pure (a == b)
  | .str a, .str b => pure (a == b)
  | .symbol a, .symbol b => pure (a == b)
  | .registeredSymbol a, .registeredSymbol b => pure (a == b)
  | .obj a, .obj b => pure (a == b)
  | _, _ => pure false

/-- `SameValue`: as `===`, but a NaN is itself and the two zeros differ. -/
def sameValue : Val → Val → Except Abort Bool
  | .num a, .num b =>
    pure (if a.isNaN then b.isNaN else a == b && Num.isNegZero a == Num.isNegZero b)
  | a, b => strictEq a b

/-- `==`. A host object is loosely equal to null and undefined only if
it has the HTMLDDA internal slot (ECMA-262 Annex B). -/
def looseEq (a b : Val) (hostObject : String → Option HostObjectIdentity) : Except Abort Bool :=
  match a, b with
  | .host name, .null | .host name, .undef | .null, .host name | .undef, .host name =>
    match hostObject name with
    | some object => pure object.htmlDda
    | none => inspectsHost name
  | .host _, .host _ => strictEq a b hostObject
  | .host name, _ | _, .host name => inspectsHost name
  | .obj x, .obj y => pure (x == y)
  | .error .., .error .. => .error (.unknown "two engine errors are compared")
  | .str x, .str y => pure (x == y)
  | .wellKnownSymbol a, .wellKnownSymbol b => pure (a == b)
  | .symbol x, .symbol y => pure (x == y)
  | .registeredSymbol x, .registeredSymbol y => pure (x == y)
  | _, _ =>
    if isNullish a || isNullish b then pure (isNullish a && isNullish b)
    else
      match a, b with
      | .obj _, .error .. | .error .., .obj _ => pure false
      | .obj _, _ | _, .obj _ | .error .., _ | _, .error .. => needsPrimitive
      | .wellKnownSymbol _, _ | _, .wellKnownSymbol _ | .symbol _, _ | _, .symbol _
      | .registeredSymbol _, _ | _, .registeredSymbol _ => pure false
      | _, _ => do
        pure ((← toNumber a) == (← toNumber b))

/-- The relational operators compare two strings by UTF-16 code unit and convert other
primitive operands to numbers. IEEE comparisons all return false for an unordered pair. -/
def relational (num : Float → Float → Bool) (str : Ordering → Bool) : Val → Val → Except Abort Bool
  | .str a, .str b => pure (str (compare a b))
  | .wellKnownSymbol _, .obj _ | .wellKnownSymbol _, .error .. | .symbol _, .obj _ | .symbol _,
    .error .. | .registeredSymbol _, .obj _ | .registeredSymbol _, .error .. => needsPrimitive
  | .wellKnownSymbol _, .host name | .symbol _, .host name | .registeredSymbol _, .host name =>
    inspectsHost name
  | a, b => do
    pure (num (← toNumber a) (← toNumber b))

/-- An int32 as its 32 bits, and back. -/
def bits32 (i : Int) : Nat :=
  (Int.emod i (2 ^ 32)).toNat

def int32Of (u : Nat) : Int :=
  if u % 2 ^ 32 ≥ 2 ^ 31 then ((u % 2 ^ 32 : Nat) : Int) - 2 ^ 32 else ((u % 2 ^ 32 : Nat) : Int)

def ofInt32 (i : Int) : Val :=
  .num (Float.ofInt i)

def binop (op : BinOp) (a b : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) :
    Except Abort Val :=
  let arith (f : Float → Float → Float) : Except Abort Val := do
    let x ← toNumber a
    pure (.num (f x (← toNumber b)))
  let bits (f : Nat → Nat → Nat) : Except Abort Val := do
    let x ← toNumber a
    pure (ofInt32 (int32Of (f (bits32 (Num.toInt32 x)) (bits32 (Num.toInt32 (← toNumber b))))))
  match op with
  | .add =>
    match a, b with
    | .obj _, _ | _, .obj _ | .error .., _ | _, .error .. => needsPrimitive
    | .wellKnownSymbol _, .host name | .symbol _, .host name | .registeredSymbol _, .host name =>
      inspectsHost name
    | .str x, _ => do
      pure (.str (x ++ (← toStr b)))
    | _, .str y => do
      pure (.str ((← toStr a) ++ y))
    | _, _ => arith (· + ·)
  | .sub => arith (· - ·)
  | .mul => arith (· * ·)
  | .div => arith (· / ·)
  | .mod => arith Num.fmod
  | .bitAnd => bits (· &&& ·)
  | .bitOr => bits (· ||| ·)
  | .bitXor => bits (· ^^^ ·)
  | .shl => do
    let x ← toNumber a
    pure (ofInt32 (int32Of (bits32 (Num.toInt32 x) <<< (Num.toUint32 (← toNumber b) % 32))))
  | .shr => do
    let x ← toNumber a
    pure (ofInt32 (Int.fdiv (Num.toInt32 x) (2 ^ (Num.toUint32 (← toNumber b) % 32))))
  | .ushr => do
    let x ← toNumber a
    pure (.num (Float.ofNat (Num.toUint32 x >>> (Num.toUint32 (← toNumber b) % 32))))
  | .eq => .bool <$> looseEq a b hostObject
  | .ne => (fun r => .bool !r) <$> looseEq a b hostObject
  | .strictEq => .bool <$> strictEq a b hostObject
  | .strictNe => (fun r => .bool !r) <$> strictEq a b hostObject
  | .lt => .bool <$> relational (fun x y => decide (x < y)) (· == .lt) a b
  | .le => .bool <$> relational (fun x y => decide (x ≤ y)) (· != .gt) a b
  | .gt => .bool <$> relational (fun x y => decide (x > y)) (· == .gt) a b
  | .ge => .bool <$> relational (fun x y => decide (x ≥ y)) (· != .lt) a b

/-- Changing the classifier preserves a numeric result because only equality
consults it, and equality produces booleans. -/
theorem binop_numericResult {op : BinOp} {a b : Val} {n : Float}
    (result : binop op a b = .ok (.num n)) (hostObject : String → Option HostObjectIdentity) :
    binop op a b hostObject = .ok (.num n) := by
  cases op <;> try exact result
  all_goals
    simp only [binop, Functor.map, Except.map] at result
    split at result <;> cases result

/-- String operands of loose inequality compare their contents without coercion. -/
theorem binop_ne_strings (a b : JSString) : binop .ne (.str a) (.str b) = .ok (.bool (!(a == b))) :=
  rfl

def unop (s : State W) (op : UnOp) (v : Val) : Except Abort Val :=
  match op with
  | .neg => (fun x => .num (-x)) <$> toNumber v
  | .pos => .num <$> toNumber v
  | .not => (fun b => .bool !b) <$> toBoolean v W.hostObject
  | .bitNot => (fun x => ofInt32 (-(Num.toInt32 x) - 1)) <$> toNumber v
  | .typeof => (fun name => .str name) <$> typeOf s v
  | .void => pure .undef
  | .toString => .str <$> toStr v

/-- Does `&&`, `||` or `??` stop at its left operand? -/
def shortCircuits (op : LogOp) (v : Val) (hostObject : String → Option HostObjectIdentity := fun _ => none) :
    Except Abort Bool :=
  match op, v with
  | .nullish, .undef | .nullish, .null => pure false
  | .nullish, .host name =>
    if (hostObject name).isSome then pure true else inspectsHost name
  | .nullish, _ => pure true
  | .and, _ => (!·) <$> toBoolean v hostObject
  | .or, _ => toBoolean v hostObject

/-! ## Properties -/

def setOwn (props : List (PropertyKey × Property)) (k : PropertyKey) (p : Property) :
    List (PropertyKey × Property) :=
  if props.any (·.1 == k) then props.map fun (k', p') => if k' == k then (k', p) else (k', p')
  else props ++ [(k, p)]

/-- CanonicalNumericIndexString, with `some none` for an invalid integer
index. Such a key never falls through a view to its prototype. -/
def integerIndex (key : PropertyKey) : Option (Option Nat) := do
  let name ← key.string?
  if name == "-0" then return none
  let n := Num.ofString name
  guard (Num.toString n == name)
  if n.isNaN || n.isInf || n < 0 || n > 9007199254740991 then return none
  let i := n.toUInt64.toNat
  return if Float.ofNat i == n then some i else none

/-- A terminal lookup result, including a missing integer-indexed property. -/
def propertyAt (s : State W) (o : Obj) (key : PropertyKey) : Option (Option Property) :=
  match o.props.lookup key with
  | some p => some (some p)
  | none =>
    match o.integerView, integerIndex key with
    | some view, some index =>
      some (index.filter (· < view.length) |>.map fun i =>
        .data (.num (W.integerElement view.backing i s.world.state)) true true true)
    | _, _ => none

def findOnPrototype (s : State W) (test : Addr → Obj → Option α) : Nat → Addr → Option α
  | 0, _ => none
  | steps + 1, a =>
    match s.objAt a with
    | none => none
    | some o =>
      match test a o with
      | some result => some result
      | none => o.proto.bind (findOnPrototype s test steps)

/-- The first property named `k` on `a` and its prototypes. `steps` bounds the walk: a chain has no cycle, so the count of objects is enough. -/
def findProp (s : State W) : Nat → Addr → PropertyKey → Option Property
  | 0, _, _ => none
  | steps + 1, a, k =>
    match s.objAt a with
    | none => none
    | some o =>
      match propertyAt s o k with
      | some p => p
      | none => o.proto.bind fun parent => findProp s steps parent k

def State.objectCount (s : State W) : Nat :=
  s.heap.foldl (· + ·.size) 0

/-- Stop descriptor and presence operations when their lookup encounters a proxy.
An earlier ordinary descriptor, including an absent integer-indexed slot, ends the walk. -/
def proxyLookupStep (s : State W) (k : PropertyKey) (_ : Addr) (o : Obj) : Option (Option ProxySlots) :=
  match o.proxy with
  | some proxy => some (some proxy)
  | none => (propertyAt s o k).map (fun _ => none)

def proxyLookup (s : State W) (a : Addr) (k : PropertyKey) : Option ProxySlots :=
  (findOnPrototype s (proxyLookupStep s k) s.objectCount a).join

def inspectProxyLookup (a : Addr) (key : PropertyKey) : M W (Option ProxySlots) :=
  fun s => .ok (proxyLookup s a key) s

def State.proxyOf (s : State W) (v : Val) : Option ProxySlots :=
  match v with
  | .obj a => (s.objAt a).bind (·.proxy)
  | _ => none

def inspectProxy (value : Val) : M W (Option ProxySlots) :=
  fun s => .ok (s.proxyOf value) s

def hostConstructorLookupStep (s : State W) (key : PropertyKey) (addr : Addr) (object : Obj) : Option Bool :=
  match propertyAt s object key with
  | some _ => some false
  | none =>
    if addr == objectConstructorLink && object.proto == some functionProto then some true else none

/-- A prior own property ends the walk. An unmodeled inherited property
on the host constructor is never mistaken for an absent property. -/
def hostConstructorLookup (s : State W) (a : Addr) (key : PropertyKey) : Bool :=
  (findOnPrototype s (hostConstructorLookupStep s key) s.objectCount a).getD false

def lookupProp (a : Addr) (k : PropertyKey) : M W (Option Property) := fun s =>
  match proxyLookup s a k with
  | some _ => unknown "unsupported Proxy property operation" s
  | none =>
    if hostConstructorLookup s a k then unknown "property lookup reaches the host Object constructor" s
    else .ok (findProp s s.objectCount a k) s

def checkArrayIteratorNext : M W Unit := do
  let proto ← getObj arrayIteratorProto
  match proto.props.lookup (.str "next") with
  | some (.data (.host "ArrayIterator.prototype.next") ..) =>
    pure ()
  | _ =>
    unknown "array iterator next differs from the modeled intrinsic"

def denseArrayIndices (bound : Nat) (why : String) (o : Obj) : Except Abort (List Nat) := do
  let reason := Abort.unknown why
  unless o.array do throw reason
  let some (.data (.num size) ..) := o.props.lookup (.str "length") | throw reason
  let length := size.toUInt64.toNat
  unless size == Float.ofNat length && length ≤ bound do throw reason
  pure (List.range length)

/-- Read a snapshot of own array elements under the native iterator guards.
The readers here inspect values without changing the array. Holes and
index accessors require the full iterator protocol. -/
def readDenseArrayWith (read : Val → M W α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) := do
  let .obj address := v | unknown "expected a modeled Array"
  let iterator ← lookupProp address (.wellKnownSymbol .iterator)
  if iterator matches some (.data (.host "Array.prototype.values") ..) then
    checkArrayIteratorNext
    let obj ← getObj address
    let indices ← lift (denseArrayIndices bound why obj)
    indices.mapM fun i =>
      match obj.props.lookup (.str (toString i)) with
      | some (.data value ..) => read value
      | _ => unknown why
  else
    unknown "expected the intrinsic Array iterator"

def readDenseArray (convert : Val → Option α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) :=
  readDenseArrayWith (fun item =>
    match convert item with
    | some value => pure value
    | none => unknown why) bound why v

/-- A nullish input skips the adder lookup. Otherwise validate it before reading the iterable. -/
def guardCollectionInput (kind : CollectionKind) (method : String) (iterable : Val)
    (empty : α) (read : M W α) : M W α := do
  if isNullish iterable then return empty
  let prototype ← getObj (collectionProto kind)
  let expected := s!"{kind.global}.prototype.{method}"
  let intrinsic := match prototype.props.lookup (.str method) with
    | some (.data (.host name) ..) => name == expected
    | _ => false
  if intrinsic then read else unknown s!"{kind.global} constructor requires the intrinsic {expected}"

/-- With a non-nullish iterable, the intrinsic Set constructor checks
`add` before acquiring the iterator. The snapshot is valid only when each
insertion uses the native implementation. -/
def primitiveSetEntries (iterable : Val) : M W (List Primitive) :=
  guardCollectionInput .set "add" iterable [] do
    let values ← readDenseArray Val.primitive? 4096 "Set requires a small dense array of primitive data" iterable
    let reversed := values.foldl (init := []) fun (entries : List Primitive) value =>
      if entries.any (·.sameValueZero value) then entries
      else canonicalCollectionKey value :: entries
    pure reversed.reverse

def constructPrimitiveSet (iterable : Val) : M W Val := do
  let entries ← primitiveSetEntries iterable
  .obj <$> alloc { collectionObject .set with setData := some entries }

def readPrimitiveMapPair (entry : Val) : M W (Primitive × Val) := do
  let pair ← readDenseArrayWith pure 2 "Map entries require dense pairs" entry
  match pair with
  | [key, value] =>
    let some primitive := Val.primitive? key | unknown "Map entries require primitive keys"
    pure (primitive, value)
  | _ => unknown "Map entry is not a pair"

def primitiveMapEntries (iterable : Val) : M W (List (Primitive × Val)) :=
  guardCollectionInput .map "set" iterable [] do
    let entries ← readDenseArrayWith readPrimitiveMapPair 4096
      "Map requires a small dense array of pair entries" iterable
    pure (entries.foldl (init := []) fun map (key, value) => insertMapEntry key value map)

def constructPrimitiveMap (iterable : Val) : M W Val := do
  let entries ← primitiveMapEntries iterable
  .obj <$> alloc { collectionObject .map with mapData := some entries }

def checkEmptyWeakMapInput (iterable : Val) : M W Unit :=
  guardCollectionInput .weakMap "set" iterable () do
    discard (readDenseArray Val.primitive? 0 "WeakMap requires an empty Array iterable" iterable)

def constructEmptyWeakMap (iterable : Val) : M W Val := do
  checkEmptyWeakMapInput iterable
  .obj <$> alloc (collectionObject .weakMap)

def proxyObject (target handler : Addr) (callable : Bool) : Obj :=
  { proto := none, props := [], proxy := some ⟨target, handler, callable⟩ }

/-- Allocate a proxy for two modeled ordinary objects. The handler is not
consulted until a proxy operation needs one of its methods. -/
def constructProxy (args : List Val) : M W Val := do
  match args.headD .undef, args[1]?.getD .undef with
  | .obj target, .obj handler =>
    let object ← getObj target
    let _ ← getObj handler
    .obj <$> alloc (proxyObject target handler object.code.isSome)
  | .host _, _ | _, .host _ | .error .., _ | _, .error .. =>
    unknown "Proxy requires modeled target and handler objects"
  | _, _ => throwErr .type "Proxy target and handler must be objects"

/-- Construct the intrinsic Array or a supported collection as its own new
target. `%Array%.prototype` and the collection constructors' `prototype`
properties are fixed; a different new target goes to the world. -/
def constructHost (other : M W Val) (name : String) (newTarget : Val) (args : List Val) : M W Val :=
  if name == IntrinsicName.array && newTarget == .host IntrinsicName.array then
    constructArray args
  else if name == IntrinsicName.regExp && newTarget == .host IntrinsicName.regExp then
    constructRegExp args
  else if name == "Proxy" && newTarget == .host "Proxy" then
    constructProxy args
  else
    match CollectionKind.ofIdentity? name, newTarget, args with
    | some k, .host target, [] =>
      if target == name then do
        let a ← alloc (collectionObject k)
        pure (.obj a)
      else other
    | some .set, .host target, iterable :: _ =>
      if target == name then constructPrimitiveSet iterable else other
    | some .map, .host target, iterable :: _ =>
      if target == name then constructPrimitiveMap iterable else other
    | some .weakMap, .host target, iterable :: _ =>
      if target == name then constructEmptyWeakMap iterable else other
    | _, _, _ => other

/-- Preserve symbol identities. Other supported keys use `ToString`. -/
def toKey (k : Val) : M W PropertyKey :=
  lift
    (match k with
    | .wellKnownSymbol sym => .ok (.wellKnownSymbol sym)
    | .symbol identity => .ok (.symbol identity)
    | .registeredSymbol key => .ok (.registeredSymbol key)
    | k => do
      match (← toStr k).toString? with
      | some name => .ok (.str name)
      | none => .error (.unknown "a property key contains an isolated UTF-16 surrogate"))

/-- The fields a property descriptor may have. -/
structure Desc where
  value : Option Val := none
  writable : Option Bool := none
  get : Option Val := none
  set : Option Val := none
  enumerable : Option Bool := none
  configurable : Option Bool := none

/-- `ValidateAndApplyPropertyDescriptor` on an extensible object: the property after the definition, or `none` if it is refused. -/
def applyDesc (current : Option Property) (d : Desc) : Except Abort (Option Property) := do
  let isAccessor := d.get.isSome || d.set.isSome
  let isData := d.value.isSome || d.writable.isSome
  let differs (wanted : Option Val) (have_ : Val) : Except Abort Bool :=
    match wanted with
    | some v => (!·) <$> sameValue v have_
    | none => pure false
  match current with
  | none =>
    pure <|
        some <|
        if isAccessor then
          .accessor (d.get.getD .undef) (d.set.getD .undef) (d.enumerable.getD false)
            (d.configurable.getD false)
        else
          .data (d.value.getD .undef) (d.writable.getD false) (d.enumerable.getD false)
            (d.configurable.getD false)
  | some cur =>
    let e := d.enumerable.getD cur.enumerable
    let c := d.configurable.getD cur.configurable
    if !cur.configurable && (d.configurable == some true || e != cur.enumerable) then
      pure none
    else
      match cur with
      | .data v w _ _ =>
        if isAccessor then
          pure
              (if cur.configurable then some (.accessor (d.get.getD .undef) (d.set.getD .undef) e c)
              else none)
        else
          let changed := some (.data (d.value.getD v) (d.writable.getD w) e c)
          if cur.configurable || w then
            pure changed
          else if d.writable == some true then
            pure none
          else if ← differs d.value v then
            pure none
          else
            pure changed
      | .accessor g st _ _ =>
        if isData then
          pure
              (if cur.configurable then
                some (.data (d.value.getD .undef) (d.writable.getD false) e c)
              else none)
        else
          let changed := some (.accessor (d.get.getD g) (d.set.getD st) e c)
          if cur.configurable then
            pure changed
          else if ← differs d.get g then
            pure none
          else if ← differs d.set st then
            pure none
          else
            pure changed
      | .named key w _ _ =>
        if isAccessor then
          pure
              (if cur.configurable then some (.accessor (d.get.getD .undef) (d.set.getD .undef) e c)
              else none)
        else if !cur.configurable && !w && d.writable == some true then
          pure none
        else if !cur.configurable && !w && d.value.isSome then
          throw (.unknown "a value is compared with a fixed display name")
        else
          pure <|
              some <|
              match d.value with
              | some v => .data v (d.writable.getD w) e c
              | none => .named key (d.writable.getD w) e c

/-- An existing index can be redefined in place. A new index below length
fills a hole without changing length. An index at or above a writable length
grows it to index + 1 without creating properties for the skipped indices. -/
def arrayIndexWrite (o : Obj) (k : PropertyKey) : Option (Option Nat) := do
  let i ← k.string? >>= arrayIndex?
  let .data (.num n) writable false false ← o.props.lookup (.str "length") | none
  let len := (Num.truncInt n).toNat
  if n != Float.ofNat len || len > 4294967295 then
    none
  else if i < len then
    some none
  else if writable && (o.props.lookup k).isNone then
    some (some (i + 1))
  else
    none

/-- Only a successful index write beyond the previous last element grows length. -/
def defineOwnProps (growth : Option Nat) (o : Obj) (k : PropertyKey) (p : Property) :
    List (PropertyKey × Property) :=
  let props := setOwn o.props k p
  match growth with
  | some len => setOwn props (.str "length") (.data (.num (Float.ofNat len)) true false false)
  | none => props

/-- Only an array-index write can grow the length. Ordinary named and symbol
properties use the same descriptor rules as other objects. -/
def ownIndexWrite (o : Obj) (k : PropertyKey) : Option (Option Nat) :=
  if o.integerView.isSome && (integerIndex k).isSome then none
  else if o.array && !o.frozen && (k.string?.bind arrayIndex?).isSome then arrayIndexWrite o k
  else some none

/-- `DefinePropertyOrThrow` on the object at `a`. -/
def defineOwn (a : Addr) (k : PropertyKey) (d : Desc) : M W Unit := do
  let original ← getObj a
  if original.frozen && (original.props.lookup k).isNone then
    throwErr .type "cannot add property to a frozen object"
  else if original.array && k == .str "length" && d.value.isSome then
    unknown "array length value is changed"
  else
    if (ownIndexWrite original k).isNone then
      unknown "unsupported array or typed-array property definition"
    else
      match ← lift (applyDesc (original.props.lookup k) d) with
      | some p =>
        writeObj a fun o =>
            { o with props := defineOwnProps ((ownIndexWrite original k).getD none) o k p }
      | none =>
        throwErr .type s!"cannot redefine property: {k}"

/-- `CreateDataPropertyOrThrow`. -/
def createData (a : Addr) (k : PropertyKey) (v : Val) : M W Unit :=
  defineOwn a k
    { value := some v, writable := some true, enumerable := some true, configurable := some true }

/-- What a call does: the callee, `this`, the arguments. The operations below take it as a parameter. -/
abbrev Call (W : World) :=
  Val → Val → List Val → M W Val

/-- String own properties are `length` and canonical indices into its UTF-16 code units.
An indexed property exists even when its value is an isolated surrogate. -/
def stringOwn (s : JSString) : PropertyKey → Option (Except Abort Val)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => none
  | .str k =>
    if k == "length" then some (.ok (.num (Float.ofNat s.length)))
    else do
      let i ← k.toNat?.filter (toString · == k)
      return .ok (.str (← s.unitAt? i))

/-- Look up the property once; an inherited getter receives the original base. -/
abbrev getOrdinaryFromWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (a : Addr) (base : Val) (k : PropertyKey) : m Val := do
  match ← sync (lookupProp a k) with
  | none =>
    pure .undef
  | some (.data v ..) =>
    pure v
  | some (.accessor .undef ..) =>
    pure .undef
  | some (.accessor getter ..) =>
    call getter base []
  | some (.named key ..) =>
    return .str ((← sync getState).display.render key)

def PropertyKey.val : PropertyKey → Val
  | .str name => .str name
  | .wellKnownSymbol sym => .wellKnownSymbol sym
  | .symbol address => .symbol address
  | .registeredSymbol name => .registeredSymbol name

def checkProxyGetInvariant (found : Option Property) (result : Val) : Except Abort Bool :=
  match found with
  | some (.data value false _ false) => sameValue result value
  | some (.named _ false _ false) => .error (.unknown "unsupported Proxy get trap for a fixed name")
  | some (.accessor .undef _ _ false) => .ok (result == .undef)
  | _ => .ok true

/-- A trap cannot misreport a non-configurable property with a fixed value.
Read the descriptor after the trap has run. -/
def proxyCheckGet (target : Addr) (key : PropertyKey) (result : Val) : M W Val := do
  let object ← getObj target
  if object.integerView.isSome then
    unknown "unsupported Proxy get trap for an integer-indexed target"
  else
    let allowed ← lift (checkProxyGetInvariant (object.props.lookup key) result)
    if allowed then pure result else throwErr .type "Proxy get violates target property invariants"

/-- At the first proxy in a property walk, use the trap's handler as its
receiver and keep the original receiver when forwarding the property read. -/
abbrev getFromWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (a : Addr) (receiver : Val) (key : PropertyKey) : m Val := do
  match ← sync (inspectProxyLookup a key) with
  | none => getOrdinaryFromWith sync call a receiver key
  | some proxy =>
    let trap ← getOrdinaryFromWith sync call proxy.handler (.obj proxy.handler) (.str "get")
    match trap with
    | .null | .undef => getOrdinaryFromWith sync call proxy.target receiver key
    | _ =>
      let result ← call trap (.obj proxy.handler) [.obj proxy.target, key.val, receiver]
      sync (proxyCheckGet proxy.target key result)

/-- Forward an ordinary call when the handler has no apply trap. Other apply
handlers stay outside this model. Descriptor lookup never invokes an accessor
that the model cannot execute. -/
def proxyCallTarget (callee : Val) : M W Val := do
  match ← inspectProxy callee with
  | none => pure callee
  | some proxy =>
    if !proxy.callable then throwErr .type "not a function"
    else
      match ← lookupProp proxy.handler (.str "apply") with
      | none | some (.data .undef ..) | some (.data .null ..) |
        some (.accessor .undef ..) => pure (.obj proxy.target)
      | _ => unknown "unsupported Proxy apply trap"

/-- State-only instantiation of the shared read rule. -/
def getFrom (call : Call W) (a : Addr) (base : Val) (k : PropertyKey) : M W Val :=
  getFromWith (fun x => x) call a base k

/-- A member of a primitive prototype, or else what `Object.prototype` has. -/
abbrev protoPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (owner : String) (names : List String) (base : Val) :
    PropertyKey → m Val
  | .str k =>
    if names.contains k then pure (.host (IntrinsicName.prototypeMethod owner k))
    else getFromWith sync call objectProto base (.str k)
  | .wellKnownSymbol sym =>
    if sym == .iterator && owner == "String.prototype" then
      sync (unknown "String.prototype[Symbol.iterator] is a host method")
    else getFromWith sync call objectProto base (.wellKnownSymbol sym)
  | .symbol identity => getFromWith sync call objectProto base (.symbol identity)
  | .registeredSymbol key => getFromWith sync call objectProto base (.registeredSymbol key)

def protoProp (call : Call W) (owner : String) (names : List String) (base : Val)
    (key : PropertyKey) : M W Val :=
  protoPropWith (fun x => x) call owner names base key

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
  | .num n => pure (.prim (.num n))
  | .str x => pure (.prim (.str x))
  | .wellKnownSymbol sym => unknown s!"{sym.description} crosses the opaque host boundary"
  | .symbol _ => unknown "a fresh symbol crosses the opaque host boundary"
  | .registeredSymbol _ => unknown "a registered symbol crosses the opaque host boundary"

/-- The value the world names. -/
def fromW : WVal → M W Val
  | .prim p => pure p.val
  | .handle k => fun s =>
    match s.world.handed[k]? with
    | some a => .ok (.obj a) s
    | none => .unknown (.model "the world names an object it was not handed") s
  | .error kind msg => pure (.error kind msg)
  | .host name => pure (.host name)

/-- A direct observation takes precedence. Only a property read can fall
back to a represented value from the world. -/
def World.observeRef (w : World) (ref : HostRef) (state : w.σ) :
    Option ((HostValue ⊕ WVal) × w.σ) :=
  match w.hostRef ref state with
  | some (value, next) => some (.inl value, next)
  | none =>
    match ref with
    | .property owner key => (w.hostGetValue owner key state).map fun (value, next) => (.inr value, next)
    | _ => none

def readHostRef (ref : HostRef) : M W Val := fun s =>
  match W.observeRef ref s.world.state with
  | some (.inl value, state) => .ok value.val { s with world := { s.world with state } }
  | some (.inr value, state) => fromW value { s with world := { s.world with state } }
  | none => .unknown (.unansweredHostRef ref) s

/-- Addresses of the modeled realm constructors, keyed by observed identity. -/
def errorRealmConstructor? : String → Option {a : Addr // a.region = 0}
  | "%Error%" => some ⟨chromiumErrorConstructor, rfl⟩
  | "%DOMException%" => some ⟨domExceptionConstructor, rfl⟩
  | name => (NativeErrorKind.all.find? (·.identity == name)).map fun k => ⟨nativeErrorConstructor k, rfl⟩

def errorRealmAddr? : Val → Option Addr
  | .host name => (errorRealmConstructor? name).map Subtype.val
  | _ => none

theorem errorRealmAddr?_region {v a} (found : errorRealmAddr? v = some a) : a.region = 0 := by
  cases v <;> try cases found
  case host name =>
    obtain ⟨entry, _, rfl⟩ := Option.map_eq_some_iff.mp found
    exact entry.property

def IntegerViewKind.ofIntrinsicName? : String → Option IntegerViewKind
  | "%Uint8Array%" => some .uint8
  | "%Uint16Array%" => some .uint16
  | "%Int32Array%" => some .int32
  | "%Uint32Array%" => some .uint32
  | _ => none

def integerViewRealmAddr? : Val → Option Addr
  | .host name => (IntegerViewKind.ofIntrinsicName? name).map integerViewConstructor
  | _ => none

def modeledRealmAddr? (value : Val) : Option Addr :=
  (integerViewRealmAddr? value).orElse fun _ => errorRealmAddr? value

/-- Global bindings and host properties can both name the same realm object.
Raw observations are also used to check host premises and keep their original form. -/
def readObservedRef (ref : HostRef) : M W Val := do
  let value ← readHostRef ref
  return (integerViewRealmAddr? value).elim
    (if W.errorRealm.isSome then (errorRealmAddr? value).elim value .obj else value) .obj

/-- A world observation for `key in host`, available only for explicitly classified identities.
`in` tests presence through the prototype chain without reading a property value. -/
def observeHostIn (name key : String) : M W Val := fun s =>
  if W.hostInObject name then
    match W.hostIn name key s.world.state with
    | some (present, state) => .ok (.bool present) { s with world := { s.world with state } }
    | none => unknown s!"unsupported host in {key} in {name}" s
  else
    unknown s!"unclassified host in {key} in {name}" s

/-- Properties whose observation returns a host value directly. Reads of
modeled intrinsic prototypes validate the handle and return a heap object. -/
def observedHostProperty (owner key : String) : Bool :=
  owner == "window" || owner.startsWith "window." || (owner == IntrinsicName.array && key != "prototype") ||
    (owner == IntrinsicName.object &&
      (key == "defineProperties" || key == "defineProperty" || key == "freeze" || key == "getOwnPropertyDescriptors")) ||
    (owner == IntrinsicName.symbol && (key == "for" || key == "keyFor")) ||
    ((hostNamespaces.lookup (if owner == IntrinsicName.math then "Math" else owner)).getD []).contains key

/-- A well-known symbol read from the intrinsic `Symbol`. One in every realm needs no host
observation. The host answers whether its intrinsic has a newer one. -/
def symbolMember (k : String) : M W Val :=
  match WellKnownSymbol.ofMember? k with
  | some sym =>
    if sym.inEveryRealm then pure (.wellKnownSymbol sym)
    else do
      if (← readHostRef (.property IntrinsicName.symbol k)) == .host sym.description then
        pure (.wellKnownSymbol sym)
      else unknown s!"ambient {sym.description} has an unsupported identity"
  | none => unknown "a property of host value %Symbol%"

/-- Non-writable, non-configurable intrinsic data properties defined by
ECMAScript. Their values are fixed once the intrinsic identity is known. -/
def intrinsicConstant? (owner key : String) : Option HostValue :=
  match owner, key with
  | IntrinsicName.math, "PI" => some (.number 0x400921fb54442d18)
  | "Number", "EPSILON" => some (.number 0x3cb0000000000000)
  | "Number", "MAX_SAFE_INTEGER" => some (.number 0x433fffffffffffff)
  | "Number", "MIN_SAFE_INTEGER" => some (.number 0xc33fffffffffffff)
  | "Number", "MAX_VALUE" => some (.number 0x7fefffffffffffff)
  | "Number", "MIN_VALUE" => some (.number 0x0000000000000001)
  | "Number", "NaN" => some (.number Num.nan.toBits)
  | "Number", "NEGATIVE_INFINITY" => some (.number 0xfff0000000000000)
  | "Number", "POSITIVE_INFINITY" => some (.number 0x7ff0000000000000)
  | _, _ => none

/-- Check that a method observation still agrees with the modeled
Function.prototype after any heap writes. -/
def inheritedFunctionMethodIntact (key name : String) : M W Bool := do
  return match (← getObj functionProto).props.lookup (.str key) with
  | some (.data (.host current) ..) => current == name
  | _ => false

def readInheritedHostMethod (owner key : String) : M W Val := do
  let name := s!"Function.prototype.{key}"
  let observed ← readObservedRef (.property owner key)
  if observed == .host name then
    if ← inheritedFunctionMethodIntact key name then pure observed
    else unknown s!"cannot verify {owner}.{key} after Function.prototype.{key} changed"
  else pure observed

/-- Resolve a constructor's observed prototype to its heap object, which
participates in ordinary prototype reads and writes. -/
def readIntrinsicPrototype (constructor : String) (prototype : Addr) : M W Val := do
  let owner := IntrinsicName.ofPath constructor
  if (← readHostRef (.property owner "prototype")) == .host (IntrinsicName.ofPath s!"{constructor}.prototype") then
    pure (.obj prototype)
  else
    unknown s!"ambient {constructor}.prototype has an unsupported identity"

/-- A member of a global of the host: a function the world answers for, a well-known symbol,
an ECMAScript constant of an intrinsic (`intrinsicConstant?`), or else what the world observes. -/
def hostMember (name k : String) : M W Val :=
  if observedHostProperty name k then readObservedRef (.property name k)
  else
    if name == IntrinsicName.symbol then symbolMember k
    else
      match intrinsicConstant? name k with
      | some value => pure value.val
      | none =>
        if name == IntrinsicName.object && k == "prototype" then
          readIntrinsicPrototype "Object" objectProto
        else if name == IntrinsicName.array && k == "prototype" then
          readIntrinsicPrototype "Array" arrayProto
        else if name == "%Error%" && k == "prototype" then
          readIntrinsicPrototype "Error" errorProto
        else if (k == "apply" && (name == "%Object.assign%" || name == "%String.fromCharCode%")) ||
            (k == "bind" && name == IntrinsicName.objectSetPrototypeOf) then
          readInheritedHostMethod name k
        else readObservedRef (.property name k)

/-- `base[key]` in the caller's effect. Only the actual accessor invocation
can re-enter the evaluator; its result flows out with that effect intact. -/
abbrev getPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (base key : Val) : m Val := do
  match base with
  | .undef | .null =>
    sync (throwErr .type "cannot read properties of undefined or null")
  | .obj a =>
    getFromWith sync call a base (← sync (toKey key))
  | .str s =>
    let k ← sync (toKey key)
    match stringOwn s k with
    | some v =>
      sync (lift v)
    | none =>
      protoPropWith sync call "String.prototype" stringProtoNames base k
  | .num _ =>
    protoPropWith sync call "Number.prototype" numberProtoNames base (← sync (toKey key))
  | .bool _ =>
    protoPropWith sync call "Boolean.prototype" booleanProtoNames base (← sync (toKey key))
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    sync (unknown "a property of a symbol primitive")
  | .error .. =>
    sync (unknown "a property of an engine error")
  | .host name =>
    match ← sync (toKey key) with
    | .str k =>
      sync (hostMember name k)
    | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
      sync (unknown s!"a symbol property of host value {name}")

/-- State-only instantiation for existing callers. -/
def getProp (call : Call W) (base key : Val) : M W Val :=
  getPropWith (fun x => x) call base key

/-- The receiver's half of OrdinarySet once the lookup found no setter and no read-only property.
An own writable data property keeps its attributes; a missing one becomes a new own property. -/
def setOnReceiver (receiver : Val) (k : PropertyKey) (v : Val) : M W Unit := do
  match receiver with
  | .obj r =>
    match (← getObj r).props.lookup k with
    | some (.accessor ..) =>
      throwErr .type s!"cannot set property {k}, which is an accessor of the receiver"
    | some (.data _ false ..) | some (.named _ false ..) =>
      throwErr .type s!"cannot assign to read only property {k}"
    | some _ =>
      defineOwn r k { value := some v }
    | none =>
      defineOwn r k
        { value := some v, writable := some true, enumerable := some true,
          configurable := some true }
  | _ =>
    unknown "a property is set on a primitive receiver"

/-- Accept only the comparator form used by the pinned locale selector. Its
body is pure and always returns a nonzero result, so the engine's measured
permutation is needed to preserve that engine's behavior. -/
def sortComparatorKey (fn : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort requires a pure two-parameter string-key comparator"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.cond (.binary .gt (.get (.var a) (.str first)) (.get (.var b) (.str second)))
        (.num positive) (.unary .neg (.num negative)))]) _ _) := fn.code | throw refusal
  unless left != right && left == a && right == b && first == second && positive == 1 && negative == 1 do
    throw refusal
  let some property := first.toString? | throw refusal
  pure property

/-- Snapshot own string data keys only. Accessors, inherited indices, and
non-object values can run code or change the sort inputs. -/
def arraySortKey (array : Obj) (property : String) (index : Nat) : M W JSString := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let obj ← getObj address
    match obj.props.lookup (.str property) with
    | some (.data (.str key) ..) => pure key
    | _ => unknown "Array.sort requires each comparison key to be an own string data property"
  | _ => unknown "Array.sort requires a dense array of modeled objects in own data properties"

def checkArraySortOrder (observedKeys : List (List Nat)) (order : List Nat) (keys : List JSString) :
    Except Abort Unit := do
  let units := keys.map fun key => key.units.map UInt16.toNat
  unless units == observedKeys do
    throw (.unknown "Array.sort input keys differ from the host observation")
  unless units.Nodup do
    throw (.unknown "Array.sort comparison keys are repeated")
  let invalid := Abort.unknown "Array.sort observation is not an ascending UTF-16 permutation"
  let some output := order.mapM (keys[·]?) | throw invalid
  let ascending := (output.zip (output.drop 1)).all fun (left, right) => compare left right == .lt
  unless output.length == keys.length && ascending do throw invalid

def writeArraySortItem (receiver : Val) (snapshot : Obj) (source destination : Nat) : M W Unit :=
  match snapshot.props.lookup (.str (toString source)) with
  | some (.data value ..) => setOnReceiver receiver (.str (toString destination)) value
  | _ => unknown "Array.sort observation names a missing data property"

/-- Replay a witnessed order only after checking the exact comparator, dense
array, own string keys, and the native engine's ascending UTF-16 permutation.
Indexed writes run in order and use strict OrdinarySet semantics. -/
def replayArraySort (property : String) (observedKeys : List (List Nat)) (order : List Nat)
    (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array receiver"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (sortComparatorKey (← getObj compareFn))
  if key != property then
    unknown "Array.sort property differs from the host observation"
  else
    let snapshot ← getObj target
    let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
      "Array.sort requires an ordinary array length" snapshot)
    let keys ← indices.mapM (arraySortKey snapshot key)
    lift (checkArraySortOrder observedKeys order keys)
    let _ ← order.zipIdx.mapM fun (source, destination) => writeArraySortItem receiver snapshot source destination
    pure receiver

/-- A pure arithmetic comparator over own numeric tuple fields. -/
def numericTupleComparator (obj : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort needs a pure numeric tuple comparator or a deployment observation"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.binary .sub (.get (.var a) (.num first)) (.get (.var b) (.num second)))]) _ _) :=
    obj.code | throw refusal
  let index := first.toUInt64.toNat
  unless left != right && left == a && right == b && first == second &&
      first == Float.ofNat index && index < 4294967295 do throw refusal
  pure (toString index)

def arrayNumericSortKey (array : Obj) (property : String) (index : Nat) : M W Float := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let entry ← getObj address
    if entry.proxy.isSome then unknown "Array.sort requires ordinary tuples"
    else
      match entry.props.lookup (.str property) with
      | some (.data (.num key) ..) =>
        if key.isNaN || key.isInf then unknown "Array.sort requires finite numeric keys"
        else pure key
      | _ => unknown "Array.sort requires own numeric tuple keys"
  | _ => unknown "Array.sort requires dense modeled tuples"

def sortNumericTuples (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (numericTupleComparator (← getObj compareFn))
  let snapshot ← getObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arrayNumericSortKey snapshot key)
  let order := keys.zipIdx.mergeSort (fun (a, _) (b, _) => a <= b)
  let _ ← order.zipIdx.mapM fun ((_, source), destination) => writeArraySortItem receiver snapshot source destination
  pure receiver

/-- OrdinarySet in strict code: look `k` up from `a`. An inherited setter runs with `receiver`
as `this`; otherwise `receiver` gets the property. A plain assignment passes `a` itself. -/
def setFrom (call : Call W) (a : Addr) (receiver : Val) (k : PropertyKey) (v : Val) :
    M W Unit := do
  match ← lookupProp a k with
  | some (.accessor _ .undef ..) =>
    throwErr .type s!"cannot set property {k}, which has only a getter"
  | some (.accessor _ setter ..) =>
    discard (call setter receiver [v])
  | some (.data _ false ..) | some (.named _ false ..) =>
    throwErr .type s!"cannot assign to read only property {k}"
  | _ =>
    setOnReceiver receiver k v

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
    let callable := (← getObj addr).code.isSome
    match ← toW (.obj addr) with
    | .handle handle => discard (writeHostHandle owner key handle callable)
    | _ => unknown "a modeled object crosses the host property boundary without a handle"
  | value =>
    match value.primitive? with
    | some primitive => discard (writeHostProperty owner key primitive)
    | none => unknown "a nonprimitive value is written to a host property"

/-- `base[key] = v` in strict code. A setter runs with `base` as `this`. -/
def setProp (call : Call W) (base key v : Val) : M W Unit := do
  match base with
  | .undef | .null =>
    throwErr .type "cannot set properties of undefined or null"
  | .obj a =>
    let k ← toKey key
    let o ← getObj a
    match o.integerView, integerIndex k with
    | some view, some index =>
      let n ← lift (toNumber v)
      if let some i := index.filter (· < view.length) then
        discard (writeHostProperty view.backing (toString i) (.num n))
    | _, _ => setFrom call a base k v
  | .str s =>
    let k ← toKey key
    if (stringOwn s k).isSome then
      throwErr .type s!"cannot assign to read only property {k}"
    else
      unknown "a property is set on a primitive"
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    unknown "a property is set on a primitive"
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    match ← toKey key with
    | .str key => setHostProperty name key v
    | _ => unknown s!"a symbol property of host value {name} is written"

/-- `delete base[key]` in strict code. -/
def deleteProp (base key : Val) : M W Val := do
  match base with
  | .undef | .null =>
    throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    let o ← getObj a
    if o.integerView.isSome && (integerIndex k).isSome then
      unknown "deleting an integer-indexed property of a typed array"
    else match o.props.lookup k with
    | none =>
      pure (.bool true)
    | some p =>
      if p.configurable then
        writeObj a fun o => { o with props := o.props.filter (·.1 != k) }
        pure (.bool true)
      else
        throwErr .type s!"cannot delete property {k}"
  | .str s =>
    let k ← toKey key
    if (stringOwn s k).isSome then
      throwErr .type s!"cannot delete property {k}"
    else
      pure (.bool true)
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    unknown "a property of a primitive is deleted"
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    unknown s!"a property of host value {name}"

/-- `key in base`. -/
def hasProp (key base : Val) : M W Val := do
  match base with
  | .obj a =>
    pure (.bool (← lookupProp a (← toKey key)).isSome)
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    match ← toKey key with
    | .str k => observeHostIn name k
    | _ => unknown s!"a symbol property of host value {name}"
  | _ =>
    throwErr .type "cannot use 'in' to search in a primitive"

/-- `ToPropertyDescriptor`: the fields are read in the specified order, and reading one may run a getter. -/
def toDesc (call : Call W) (v : Val) : M W Desc := do
  let a ← requireObj "property description" v
  let field (k : String) : M W (Option Val) := do
    if (← lookupProp a k).isSome then
      some <$> getProp call v (.str k)
    else
      pure none
  let flag (k : String) : M W (Option Bool) := do
    match ← field k with
    | some x =>
      some <$> lift (toBoolean x W.hostObject)
    | none =>
      pure none
  let callable (k : String) : M W (Option Val) := do
    match ← field k with
    | some (.host name) =>
      unknown s!"host value {name} is inspected"
    | some .undef =>
      pure (some .undef)
    | some f =>
      if isCallable (← getState) f then
        pure (some f)
      else
        throwErr .type s!"{k}ter must be a function"
    | none =>
      pure none
  let enumerable ← flag "enumerable"
  let configurable ← flag "configurable"
  let value ← field "value"
  let writable ← flag "writable"
  let get ← callable "get"
  let set ← callable "set"
  if (get.isSome || set.isSome) && (value.isSome || writable.isSome) then
    throwErr .type "a property descriptor has both accessors and a value"
  else
    pure { value, writable, get, set, enumerable, configurable }

/-- How `console.log` writes a primitive. An object is written by the host. -/
def logArg : Val → Except Abort String
  | .num n => pure (if Num.isNegZero n then "-0" else Num.toString n)
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => .error (.unknown "console.log writes a symbol")
  | .obj _ | .error .. => .error (.unknown "console.log writes an object")
  | v => do
    match (← toStr v).toString? with
    | some text => pure text
    | none => .error (.unknown "console.log writes an isolated UTF-16 surrogate")

inductive PrototypeHit where
  | target | proxy

def prototypeHit (target current : Addr) (object : Obj) : Option PrototypeHit :=
  if object.proxy.isSome then some .proxy
  else if current == target then some .target
  else none

def walkPrototype (target : Addr) (parent : Option Addr) : M W Bool := fun s =>
  match parent.bind (findOnPrototype s (prototypeHit target) s.objectCount) with
  | some .proxy => unknown "unsupported Proxy prototype operation" s
  | some .target => .ok true s
  | none => .ok false s

/-- Test the prototype chain, starting at the instance's parent. -/
def chainContains (target : Addr) (parent : Option Addr) : M W Bool := do
  let _ ← getObj target
  walkPrototype target parent

def setModeledPrototype (target : Addr) (parent : Option Addr) : M W Val := do
  let object ← getObj target
  if object.proto == parent then
    pure (.obj target)
  else if object.frozen then
    throwErr .type "cannot change the prototype of a frozen object"
  else if ← walkPrototype target parent then
    throwErr .type "cyclic __proto__ value"
  else
    writeObj target fun o => { o with proto := parent }
    pure (.obj target)

/-- OrdinaryHasInstance, after the callable check. A primitive left operand
returns false before looking up the constructor's prototype. -/
def ordinaryInstance (call : Call W) (value ctor : Val) : M W Val := do
  match value with
  | .obj a =>
    let proto ← getProp call ctor (.str "prototype")
    let target ← requireObj "constructor prototype" proto
    let o ← getObj a
    return .bool (← chainContains target o.proto)
  | .error .. | .host _ =>
    unknown "instanceof on an unmodeled object"
  | _ =>
    pure (.bool false)

/-- InstanceofOperator reads @@hasInstance before testing callability. A
custom method receives the RHS as its receiver and the LHS as its argument. -/
def instanceOf (call : Call W) (value ctor : Val) : M W Val := do
  let _ ← requireObj "right-hand side of instanceof" ctor
  let method ← getProp call ctor (.wellKnownSymbol .hasInstance)
  if method == .host "Function.prototype[Symbol.hasInstance]" then
    if
        ←
          (do
              pure (isCallable (← getState) ctor) : M W Bool) then
      ordinaryInstance call value ctor
    else
      pure (.bool false)
  else if method == .null || method == .undef then
    if
        ←
          (do
              pure (isCallable (← getState) ctor) : M W Bool) then
      ordinaryInstance call value ctor
    else
      throwErr .type "right-hand side of instanceof is not callable"
  else
    let result ← call method ctor [value]
    return .bool (← lift (toBoolean result W.hostObject))

/-- A binding read may already settle `typeof`. Commit the state of that
read when it does; otherwise use the world's direct observation on the
original state. The two alternatives never execute two getter effects. -/
def World.observeBindingType (w : World) (name : String) (s : w.σ) : Option (HostResult × w.σ) :=
  (do
    let (value, next) ← w.hostRef (.binding name) s
    let t ← value.typeof? w.hostTypeof
    return (HostResult.ret (.str t), next)).orElse fun _ => w.globalTypeof name s

def observeGlobalTypeof (name : String) : M W Val := fun s =>
  match W.observeBindingType name s.world.state with
  | some (result, state) => fromWorld { s with world := { s.world with state } } result
  | none => unknown s!"unsupported host typeof {name}" s

/-- The generic flags getter performs observable property reads in ECMAScript order. -/
def regexpFlagOrder : List (String × String) :=
  [("hasIndices", "d"), ("global", "g"), ("ignoreCase", "i"), ("multiline", "m"), ("dotAll", "s"),
    ("unicode", "u"), ("unicodeSets", "v"), ("sticky", "y")]

def regexpFlags (call : Call W) (receiver : Val) : List (String × String) → M W JSString
  | [] => pure ""
  | (key, letter) :: rest => do
    let enabled ← lift (toBoolean (← getProp call receiver (.str key)) W.hostObject)
    let tail ← regexpFlags call receiver rest
    return if enabled then (letter : JSString) ++ tail else tail

/-- %RegExp.prototype% has no matcher slots. Its accessors have special results. -/
def regexpSlot (a : Addr) (data : Option RegExpData) (letter : Option Char) : M W Val :=
  match data, letter with
  | some rx, some c => pure (.bool (rx.flags.contains c))
  | some rx, none => pure (.str rx.pattern)
  | none, _ =>
    if a == regexpProto then pure (if letter.isNone then .str "(?:)" else .undef)
    else throwErr .type "RegExp getter called on an incompatible receiver"

def readRegExp (call : Call W) (getter : RegExpGetter) (receiver : Val) : M W Val := do
  let a ← requireObj "RegExp getter receiver" receiver
  match getter with
  | .source =>
    regexpSlot a (← getObj a).regexp none
  | .flag c =>
    regexpSlot a (← getObj a).regexp (some c)
  | .flags =>
    .str <$> regexpFlags call receiver regexpFlagOrder

/-- ECMAScript [[OwnPropertyKeys]] for objects represented by CoreJS. -/
def ownKeys : Val → M W (List PropertyKey)
  | .obj a => do
    pure (← getObj a).orderedOwnKeys
  | _ => unknown "the own keys of a value that is not an object of the program"

def ordinaryForIn (o : Obj) : Bool :=
  !o.array && o.code.isNone && o.regexp.isNone && o.integerView.isNone

/-- The own string keys in order, with enumerability retained for inherited shadowing. -/
structure ForInLevel where
  keys : List (String × Bool)
  revision : Nat

def startForInWatch (watch : Bool) (addr : Addr) (o : Obj) : M W Unit :=
  if watch && o.forInRevision.isNone then
    modifyObj addr fun o => { o with forInRevision := some 0 }
  else pure ()

def forInLevels (watch : Bool) : Nat → Addr → M W (List ForInLevel)
  | 0, _ => unknown "for-in prototype chain exceeds the supported depth"
  | n + 1, a => do
    let obj ← getObj a
    if !ordinaryForIn obj then
      unknown "for-in requires an ordinary object and prototype chain"
    else
      startForInWatch watch a obj
      let keys := if watch then
        (ownPropertyKeys obj.props).filterMap fun k => do
          let name ← k.string?
          let property ← obj.props.lookup k
          return (name, property.enumerable)
        else []
      let tail ← match obj.proto with
        | some parent => forInLevels watch n parent
        | none => pure []
      pure (⟨keys, obj.forInRevision.getD 0⟩ :: tail)

def enumerableNames (levels : List ForInLevel) : List String :=
  Id.run do
    let mut visited := []
    let mut names := []
    for level in levels do
      for (name, enumerable) in level.keys do
        unless visited.contains name do
          visited := name :: visited
          if enumerable then
            names := name :: names
    return names.reverse

/-- A private table for the generated loop. Its numeric entries and length are own data. -/
def forInKeyTable (levels : List ForInLevel) : Obj :=
  let names := enumerableNames levels
  { proto := none,
    props :=
      ("length", .data (.num (Float.ofNat names.length)) false false false) ::
        names.zipIdx.map
          (fun (name, index) => (toString index, .data (.str name) false false false)),
    forInSnapshot := levels.map (·.revision) }

def forInBaseLevels (watch : Bool) : Val → M W (List ForInLevel)
  | .undef | .null => pure []
  | .obj addr => forInLevels watch 32 addr
  | _ => unknown "for-in requires a modeled ordinary object"

def forInKeys (base : Val) : M W Val := do
  let levels ← forInBaseLevels true base
  .obj <$> alloc (forInKeyTable levels)

/-- A `for-in` snapshot is valid until an enumerated object changes its key shape or
prototype (ECMA-262, EnumerateObjectProperties). A loop body can run arbitrary code, but the next enumeration decision
stops after any such change, including a change the body subsequently reverses. -/
def checkForInKeys (base table : Val) : M W Val := do
  let table ← requireObj "for-in key table" table
  let saved := (← getObj table).forInSnapshot
  let levels ← forInBaseLevels false base
  if saved == levels.map (·.revision) then pure .undef
  else unknown "for-in enumeration changed before the next key"

/-- Each private name owns a fresh, unreachable null-prototype table. Keys encode
heap receiver identity; the associated descriptor distinguishes writable fields
from methods and accessors. An accessor holds `undefined` for a missing half.
JavaScript reflection only sees the receiver's public properties. -/
def privateSlot (call : Call W) (op : PrivateOp) (table receiver value setter : Val) : M W Val := do
  let table ← requireObj "private name table" table
  let key := PropertyKey.symbol (← requireObj "private member receiver" receiver)
  let present ← lookupProp table key
  match op, present with
  | .get, some (.data v ..) =>
    pure v
  | .get, some (.accessor .undef ..) =>
    throwErr .type "private accessor was defined without a getter"
  | .get, some (.accessor getter ..) =>
    call getter receiver []
  | .set, some (.data _ true ..) =>
    defineOwn table key { value := some value }
    pure value
  | .set, some (.data _ false ..) =>
    throwErr .type "cannot assign to a private method"
  | .set, some (.accessor _ .undef ..) =>
    throwErr .type "private accessor was defined without a setter"
  | .set, some (.accessor _ set ..) => do
    let _ ← call set receiver [value]
    pure value
  | .addField, none | .addMethod, none =>
    defineOwn table key { value := some value, writable := some (op == .addField) }
    pure value
  | .addAccessor, none =>
    defineOwn table key { get := some value, set := some setter }
    pure .undef
  | .addField, some _ | .addMethod, some _ | .addAccessor, some _ =>
    throwErr .type "duplicate private element"
  | .has, present =>
    pure (.bool present.isSome)
  | _, _ =>
    throwErr .type "receiver does not have this private element"

/-- The raw and cooked objects have Array.prototype, frozen own indices and frozen length.
The cooked object's non-enumerable raw property points to the separately frozen raw array. -/
def templateArrayObject (values : List Val) (raw : Option Val) : Obj :=
  let items :=
    values.zipIdx.map fun (v, i) => (PropertyKey.str (toString i), Property.data v false true false)
  let length :=
    (PropertyKey.str "length", Property.data (.num (Float.ofNat values.length)) false false false)
  let extra := raw.toList.map fun v => (PropertyKey.str "raw", Property.data v false false false)
  { proto := some arrayProto, array := true, frozen := true, props := items ++ [length] ++ extra }

/-- Array elisions increase length without defining the corresponding index. -/
def sparseArrayObject (holes : List Nat) (values : List Val) : Obj :=
  let items :=
    (values.zipIdx.filter fun (_, i) => !(holes.contains i)).map fun (v, i) =>
      (PropertyKey.str (toString i), Property.data v true true true)
  { proto := some arrayProto, array := true,
    props :=
      items ++
        [(PropertyKey.str "length",
            Property.data (.num (Float.ofNat values.length)) true false false)] }

/-- `FromPropertyDescriptor` creates writable, enumerable and configurable fields on a
fresh ordinary object. `shown` is the current name when the property is display-dependent. -/
def Property.descriptorObject (p : Property) (shown : Val) : Obj :=
  let fields := match p with
    | .data v writable .. => [("value", v), ("writable", .bool writable)]
    | .accessor getter setter .. => [("get", getter), ("set", setter)]
    | .named _ writable .. => [("value", shown), ("writable", .bool writable)]
  let fields := fields ++ [("enumerable", .bool p.enumerable), ("configurable", .bool p.configurable)]
  { proto := some objectProto, props := fields.map fun (k, v) => (.str k, .data v true true true) }

/-- Read the display-dependent value, if the property has one. -/
def Property.descriptorDisplay : Property → M W Val
  | .named key .. => do return .str ((← getState).display.render key)
  | _ => pure .undef

def fromPropertyDescriptor : Option Property → M W Val
  | none => pure .undef
  | some p => do
    let shown ← p.descriptorDisplay
    let addr ← alloc (p.descriptorObject shown)
    pure (.obj addr)

def readOwnProperty (a : Addr) (k : PropertyKey) : M W (Option Property) := do
  let o ← getObj a
  return (propertyAt (← getState) o k).join

def definePropertiesKeys (source : Val) : M W (List PropertyKey) :=
  match source with
  | .obj _ => ownKeys source
  | .str text => pure ((List.range text.length).map (fun i => .str (toString i)) ++ [.str "length"])
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure []
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

def definePropertiesOwnProperty (source : Val) (key : PropertyKey) : M W (Option Property) :=
  match source with
  | .obj a => readOwnProperty a key
  | .str text => do
    match stringOwn text key with
    | some value =>
      let value ← lift value
      pure (some (.data value false (key != .str "length") false))
    | none => pure none
  | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure none
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .error .. => unknown "engine error properties are inspected"
  | .host name => unknown s!"host value {name} is inspected"

def propertyKeyValue : PropertyKey → Val
  | .str name => .str name
  | .wellKnownSymbol sym => .wellKnownSymbol sym
  | .symbol identity => .symbol identity
  | .registeredSymbol key => .registeredSymbol key

/-- Collect every enumerable own property descriptor before changing the target.
The own-key list is a snapshot; each property's enumerability and value are read
when its key is reached. -/
def collectDefineProperties (call : Call W) (source : Val) : List PropertyKey → M W (List (PropertyKey × Desc))
  | [] => pure []
  | key :: rest => do
    match ← definePropertiesOwnProperty source key with
    | some own =>
      if own.enumerable then do
        let descriptor ← getProp call source (propertyKeyValue key)
        let descriptor ← toDesc call descriptor
        return (key, descriptor) :: (← collectDefineProperties call source rest)
      else
        collectDefineProperties call source rest
    | none => collectDefineProperties call source rest

def defineCollectedProperties (target : Addr) : List (PropertyKey × Desc) → M W Unit
  | [] => pure ()
  | (key, descriptor) :: rest => do
    defineOwn target key descriptor
    defineCollectedProperties target rest

/-- Object.defineProperties converts the full descriptor map before defining
any property. A later definition may throw after earlier definitions have stuck. -/
def objectDefineProperties (call : Call W) (args : List Val) : M W Val := do
  let target ← requireObj "Object.defineProperties target" (args.getD 0 .undef)
  let source := args.getD 1 .undef
  let keys ← definePropertiesKeys source
  let descriptors ← collectDefineProperties call source keys
  defineCollectedProperties target descriptors
  pure (args.getD 0 .undef)

/-- String boxing exposes UTF-16 code units and a non-enumerable length. -/
def readStringOwnProperty (s : JSString) (k : PropertyKey) : M W (Option Property) := do
  match stringOwn s k with
  | some v => return some (.data (← lift v) false (k != .str "length") false)
  | none => return none

/-- An own descriptor read consults no prototype and calls no getter. Host objects and
engine errors have no modeled property records. -/
def getOwnPropertyDescriptor (receiver key : Val) : M W Val := do
  match receiver with
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    fromPropertyDescriptor (← readOwnProperty a k)
  | .str s =>
    let k ← toKey key
    fromPropertyDescriptor (← readStringOwnProperty s k)
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ =>
    let _ ← toKey key
    pure .undef

def stringSplitLimit : Val → M W Nat
  | .undef => pure (2 ^ 32 - 1)
  | .num value => pure (Num.toUint32 value)
  | _ => unknown "String.prototype.split limit requires a Number or undefined"

/-- The host selects this primitive for the intrinsic method, with no own
String.prototype[Symbol.split]. The inherited lookup can still reach a getter
or a hook installed on the modeled Object.prototype. Read and call the hook
before inspecting the limit; the hook receives its original value. -/
def stringSplit (call : Call W) (receiver separator limit : Val) : M W Val := do
  match receiver, separator with
  | .str text, .str delim =>
    let method ← getProp call separator (.wellKnownSymbol .split)
    if method = .undef ∨ method = .null then
      let max ← stringSplitLimit limit
      let parts := ((text.split delim).take max).map Val.str
      .obj <$> alloc (sparseArrayObject [] parts)
    else
      call method separator [receiver, limit]
  | _, _ => unknown "String.prototype.split requires primitive string receiver and separator"

/-- IsConcatSpreadable reads the hook before falling back to the array brand.
The heap models ordinary objects. Opaque objects may be Proxies or have unmodeled prototypes. -/
def concatSpreadable (call : Call W) : Val → M W Val
  | .obj a => do
    let hook ← getProp call (.obj a) (.wellKnownSymbol .isConcatSpreadable)
    if hook == .undef then arrayIsArray (.obj a)
    else return .bool (← lift (toBoolean hook W.hostObject))
  | .host _ | .error .. => unknown "unrepresented object in Array.concat spreadability"
  | _ => pure (.bool false)

def prim (call : Call W) (p : Prim) (args : List Val) : M W Val := do
  let arg (i : Nat) : Val := args.getD i .undef
  match p with
  | .regExpGet getter =>
    readRegExp call getter (arg 0)
  | .valueTypeof => lift (unop (← getState) .typeof (arg 0))
  | .isConcatSpreadable => concatSpreadable call (arg 0)
  | .globalTypeof name =>
    observeGlobalTypeof name
  | .globalRef name =>
    readObservedRef (.binding name)
  | .importMeta key =>
    readHostRef (.importMeta key)
  | .wellKnownSymbol sym =>
    let value ← readHostRef (.property "Symbol" sym.member)
    if value == .host sym.description then
      pure (.wellKnownSymbol sym)
    else
      unknown s!"ambient {sym.description} has an unsupported identity"
  | .freshSymbol =>
    match ← readHostRef (.binding "Symbol") with
    | .host IntrinsicName.symbol =>
      match args with
      | [] | [.str _] => allocSymbol
      | _ =>
        unknown "unsupported Symbol description"
    | _ =>
      unknown "ambient Symbol has an unsupported identity"
  | .opaqueAmbientRef name =>
    unknown s!"ambient binding {name} is reached"
  | .opaqueConstructorRef name =>
    unknown s!"ambient constructor {name} is reached"
  | .opaqueAmbientMemberRef receiver member =>
    unknown s!"ambient member {receiver}.{member} is reached"
  | .instanceOf =>
    instanceOf call (arg 0) (arg 1)
  | .privateSlot op =>
    privateSlot call op (arg 0) (arg 1) (arg 2) (arg 3)
  | .callWithReceiver =>
    call (arg 0) (arg 1) (args.drop 2)
  | .stringSplit => stringSplit call (arg 0) (arg 1) (arg 2)
  | .checkArrayFrom =>
    let .host IntrinsicName.array ←
      readHostRef (.binding "Array") | unknown "Array.from requires the intrinsic Array constructor"
    let .host "%Array.from%" ←
      readHostRef
          (.property IntrinsicName.array "from") | unknown "Array.from requires the intrinsic method"
    pure .undef
  | .templateIterable =>
    let v := arg 0
    let .obj a := v | unknown "Array.from source needs a modeled iterable"
    let o ← getObj a
    if !(o.array && o.frozen) then
      unknown "Array.from source is not a template array"
    else
      match ← lookupProp a (.wellKnownSymbol .iterator) with
      | some (.data (.host "Array.prototype.values") ..) =>
        pure v
      | _ =>
        unknown "template Array.from requires the intrinsic array iterator"
  | .templateArray cooked =>
    let values := if cooked then args.drop 1 else args
    let raw := if cooked then args.head? else none
    return .obj (← alloc (templateArrayObject values raw))
  | .sortNumericTuples => sortNumericTuples (arg 0) (arg 1)
  | .replayArraySort property keys order => replayArraySort property keys order (arg 0) (arg 1)
  | .sparseArray holes =>
    .obj <$> alloc (sparseArrayObject holes args)
  | .mapValues => mapValues (arg 0)
  | .mapIteratorNext => mapIteratorNext (arg 0)
  | .allocatePromise => .obj <$> alloc pendingPromiseObject
  | .isPromise => do
    match arg 0 with
    | .obj promise => pure (.bool (← getObj promise).promise.isSome)
    | .host _ => unknown "Promise brand of opaque host value"
    | _ => pure (.bool false)
  | .settlePromise reject => do
    let .obj promise := arg 0 | unknown "settlement requires a modeled Promise"
    let value := arg 1
    let obj ← getObj promise
    match obj.promise with
    | some .pending =>
      if reject then
        modifyObj promise (fun o => { o with promise := some (.rejected value) })
        pure .undef
      else
        match value with
        | .obj _ | .host _ | .error .. => unknown "Promise resolution requires thenable semantics"
        | _ =>
          modifyObj promise (fun o => { o with promise := some (.fulfilled value) })
          pure .undef
    | some _ => pure .undef
    | none => unknown "settlement requires a modeled Promise"
  | .dynamicImport target => do
    -- EvaluateImportCall creates the Promise capability before HostLoadImportedModule.
    let promise ← alloc pendingPromiseObject
    let _ ← requestImport target
    pure (.obj promise)
  | .unresolvedImport importer specifier =>
    unknown (match importer with
      | some path => s!"unresolved dynamic import {specifier} from {path}"
      | none => s!"browser rejects bare dynamic import {specifier} with an empty import map")
  | .forInKeys =>
    forInKeys (arg 0)
  | .checkForInKeys =>
    checkForInKeys (arg 0) (arg 1)
  | .log =>
    match args with
    | .str format :: _ :: _ =>
      if format.units.contains '%'.toNat.toUInt16 then
        unknown "console.log with a format string"
      else
        pure ()
    | _ =>
      pure ()
    let line ← lift (args.mapM logArg)
    modifyState fun s => { s with out := s.out.push (" ".intercalate line) }
    pure .undef
  | .defineProperties => objectDefineProperties call args
  | .create => objectCreate args
  | .getPrototypeOf =>
    match arg 0 with
    | .undef | .null =>
      throwErr .type "cannot convert undefined or null to object"
    | .obj a =>
      do
        pure
            (match (← getObj a).proto with
            | some p => prototypeValue p
            | none => .null)
    | _ =>
      unknown "the prototype of a primitive or a host value"
  | .getOwnPropertyDescriptor => getOwnPropertyDescriptor (arg 0) (arg 1)
  | .setPrototypeOf =>
    do
      match arg 0 with
      | .undef | .null =>
        throwErr .type "Object.setPrototypeOf called on null or undefined"
      | _ =>
        pure ()
      let parent ←
        match arg 1 with
        | .null =>
          pure none
        | v =>
          some <$> requireObj "object prototype" v
      match arg 0 with
      | .obj a => setModeledPrototype a parent
      | .host name =>
        unknown s!"host value {name} is inspected"
      | .error .. =>
        unknown "an engine error is inspected"
      | v =>
        pure v
  | .defineProperty =>
    do
      let a ← requireObj "Object.defineProperty target" (arg 0)
      let k ← toKey (arg 1)
      defineOwn a k (← toDesc call (arg 2))
      pure (arg 0)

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

/-- Run `m` and give back whether it threw. -/
def attempt {α : Type} (m : M W α) : M W (Except Val α) := fun s =>
  match m s with
  | .ok a s' => .ok (.ok a) s'
  | .throw v s' => .ok (.error v) s'
  | .unknown why s' => .unknown why s'
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- The binding at position `i` of what the code was handed. A name that the program does not declare is the host's,
and the world holds it itself. -/
def opaqueCell (cells : List (Option Addr)) (i : Nat) : M W Addr :=
  match cells[i]? with
  | some (some a) => pure a
  | some none => unknown "the world asks for the binding of a name the program does not declare"
  | none => unknown "the world names a binding the code was not handed"

def readCell (a : Addr) : M W Val := do
  match (← getState).cellAt a with
  | some { value := some v, .. } =>
    pure v
  | _ =>
    throwErr .reference "cannot access a binding before initialization"

def writeCell (a : Addr) (v : Val) : M W Unit := do
  match (← getState).cellAt a with
  | some { value := some _, mutable := true } =>
    setCell a v
  | some { value := some _, mutable := false } =>
    throwErr .type "assignment to constant variable"
  | _ =>
    throwErr .reference "cannot access a binding before initialization"

/-- Copy own descriptions to result entries in the order of the key snapshot. -/
def ownDescriptorEntries (read : PropertyKey → M W (Option Property)) :
    List PropertyKey → M W (List (PropertyKey × Property))
  | [] => pure []
  | key :: rest => do
    match ← read key with
    | none => ownDescriptorEntries read rest
    | some property =>
      let descriptor ← fromPropertyDescriptor (some property)
      return (key, .data descriptor true true true) :: (← ownDescriptorEntries read rest)

/-- Read the descriptors of own properties, including the virtual properties of boxed strings. -/
def ownDescriptors : Val → M W (List (PropertyKey × Property))
  | receiver@(.obj a) => do
    ownDescriptorEntries (readOwnProperty a) (← ownKeys receiver)
  | .str s =>
    let keys := (List.range s.length).map (fun i => PropertyKey.str (toString i)) ++ [.str "length"]
    ownDescriptorEntries (readStringOwnProperty s) keys
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ => pure []

/-- Enumerate own descriptors without reading their values through getters or prototypes.
The result entries are data properties, even for the key `__proto__`. -/
def getOwnPropertyDescriptors (receiver : Val) : M W Val := do
  let props ← ownDescriptors receiver
  Val.obj <$> alloc { proto := some objectProto, props }

/-- Copy enumerable own properties in key order. A getter can delete or redefine later keys,
so each own descriptor is read when its turn arrives. -/
def copySpreadKeys (call : Call W) (target source : Addr) : List PropertyKey → M W Unit
  | [] => pure ()
  | key :: rest => do
    if (← readOwnProperty source key).any Property.enumerable then
      createData target key (← getFrom call source (.obj source) key)
    copySpreadKeys call target source rest

/-- CopyDataProperties for spread and static-key object rest. Filter the key snapshot before
reading any descriptors or getters. Symbols never equal an excluded string. -/
def copySpread (call : Call W) (target : Addr) (excluded : List Name) : Val → M W Unit
  | .obj source => do
    let keys ← ownKeys (.obj source)
    copySpreadKeys call target source (keys.filter fun k => !k.string?.any excluded.contains)
  | .undef | .null | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ => pure ()
  | .str s => do
    for (unit, i) in s.units.zipIdx.filter (fun item => !excluded.contains (toString item.2)) do
      createData target (toString i) (.str (JSString.ofUnits [unit]))
  | .host name => unknown s!"object spread inspects host value {name}"
  | .error .. => unknown "object spread inspects an engine error"

end CoreJS

end

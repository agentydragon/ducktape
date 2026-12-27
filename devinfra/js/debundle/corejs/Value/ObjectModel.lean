module

public import CoreJS.Value.IntrinsicName
public import CoreJS.Runtime.ECMAScript.RegExp.Pattern

@[expose] public section

/-! JavaScript values, objects, and property descriptors shared by realm construction and execution. -/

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
  | eval
  deriving DecidableEq, Repr

/-- The identity of a Symbol value (ECMA-262 § 6.1.5.1). A value and a property key share it. -/
inductive SymbolId where
  /-- A well-known symbol (§ 6.1.5.1, Table 1), shared by every realm. -/
  | wellKnown (sym : WellKnownSymbol)
  /-- The symbol the GlobalSymbolRegistry holds for `key` (§ 20.4.2.2 `Symbol.for`). The registry is one per agent,
  shared by every realm and module, and never drops an entry, so the key determines the symbol: `Symbol.for` reads
  and writes no state, and which unit registered a key first is not observable. -/
  | registered (key : JSString)
  /-- A symbol `Symbol()` made: an uninspectable identity reserved by the object allocator. -/
  | fresh (identity : Addr)
  deriving DecidableEq, Hashable, Repr

/-- Whether a program may use the symbol as a property key (`toKey`): a well-known symbol only if it is honored. -/
def SymbolId.keyable : SymbolId → Bool
  | .wellKnown sym => sym.honored
  | _ => true

def probeInspection := "a checker symbol is inspected"

inductive Val where
  | undef
  | null
  | bool (b : Bool)
  | bigint (n : Int)
  | num (n : Float)
  | str (s : JSString)
  | symbol (id : SymbolId)
  /-- A checker-only unknown binding value. JavaScript execution never creates
  this constructor; it is distinct from host identities so checker symbols
  cannot be mistaken for host lookups. -/
  | checkerSymbol (step : Nat) (binding : Addr)
  | obj (a : Addr)
  | error (kind : ErrorKind) (msg : String)
  | host (name : HostIdentity)
  deriving DecidableEq

/-- Whether a value is an engine-generated error diagnostic rather than a
JavaScript value thrown by the program. The diagnostic text is model-specific. -/
def Val.engineError : Val → Bool
  | .error .. => true
  | _ => false

inductive PropertyKey where
  | str (name : String)
  | symbol (id : SymbolId)
  deriving DecidableEq, Hashable, Repr

instance : Coe String PropertyKey :=
  ⟨.str⟩

@[simp]
theorem PropertyKey.str_beq (a b : String) : (PropertyKey.str a == .str b) = (a == b) := by
  rw [Bool.eq_iff_iff]
  simp only [beq_iff_eq, PropertyKey.str.injEq]

def PropertyKey.string? : PropertyKey → Option String
  | .str name => some name
  | .symbol _ => none

def PropertyKey.symbolValue? : PropertyKey → Option Val
  | .str _ => none
  | .symbol id => some (.symbol id)

instance : ToString PropertyKey where
  toString
    | .str name => name
    | .symbol (.wellKnown sym) => sym.description
    | .symbol (.fresh _) => "symbol"
    | .symbol (.registered key) => s!"Symbol.for({key.quote})"

inductive Property where
  | data (value : Val) (writable enumerable configurable : Bool)
  | accessor (get set : Val) (enumerable configurable : Bool)
  /-- A data property whose value is the display name of a module-scope binding, a string the state's
  presentation gives (`Display.render`). `SetFunctionName` makes one for a function or class named after the
  binding. The heap keeps the key, so only reading the value consults the presentation. -/
  | named (key : DisplayKey) (writable enumerable configurable : Bool)
  /-- A host-dependent own key, currently Error.stack. Neither its presence
  nor its descriptor is known. Stop before observing or changing either. -/
  | unobserved
  deriving DecidableEq

def Property.enumerable : Property → Bool
  | .data _ _ e _ | .accessor _ _ e _ | .named _ _ e _ => e
  | .unobserved => false

def Property.configurable : Property → Bool
  | .data _ _ _ c | .accessor _ _ _ c | .named _ _ _ c => c
  | .unobserved => false

/-- The own-property outcome of strict deletion. Keep unsupported integer
indices distinct from properties with unobserved descriptors. -/
inductive OwnDeleteDecision where
  | absent | unobserved | integerIndex | remove | reject
  deriving DecidableEq, Repr

def Property.ownDeleteDecision : Option Property → OwnDeleteDecision
  | none => .absent
  | some .unobserved => .unobserved
  | some property => if property.configurable then .remove else .reject

/-- A presentation: the display name of each renamed module-scope binding. Every other binding displays its
original spelling. A list, so that states stay comparable. -/
abbrev Display :=
  List (DisplayKey × String)

def Display.render (d : Display) (key : DisplayKey) : String :=
  (d.lookup key).getD key.spelling

/-- The `name` property `SetFunctionName` gives. -/
def DisplayName.property : DisplayName → Property
  | .binding key | .scoped _ (some key) => .named key false false true
  | .scoped cell none => .data (.str (bindingSpelling cell)) false false true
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

/-! ## The machine stack

What the frame-stack machine (`Machine/Basic.lean`) keeps of one function activation: its control and its frames. They
are plain data, so a suspended activation can live in the heap. -/

/-- How a statement ends, when it does not throw. -/
inductive Flow where
  | normal
  | ret (v : Val)
  | brk
  | cont
  | breakTo (label : Name)
  | continueTo (label : Name)

/-- What an assignment writes to. -/
inductive Ref where
  | name (x : Name)
  /-- A name that an `import` binds. -/
  | frozen (x : Name)
  | prop (base key : Val)
  /-- A super reference: the home object, its prototype when the reference was made (`none` for
  null), the receiver and the raw key. -/
  | superProp (home : Addr) (parent : Option Addr) (receiver key : Val)

/-- A position in a synchronous iteration. -/
inductive IteratorCursor where
  | array (source : Addr) (index : Nat)
  | string (remaining : List JSString)
  | object (receiver : Addr) (next : Val)

namespace Machine

/-- An evaluation context that waits for the control above it. -/
inductive Frame where
  -- expressions
  | objectDone (a : Addr)
  | arrayDone
  | baseClassMembers (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (members : List ClassMember)
      (c : Addr) (closed : Env)
  | derivedParent (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
      (ctor : Option (List Stmt × SuperCall × Func))
  | derivedMembers (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
      (ctor : Option (List Stmt × SuperCall × Func)) (c : Addr) (ctorEnv : Env)
  | getBase (env : Env) (k : Expr)
  | getKey (base : Val)
  | superGetKey (env : Env)
  | chainBase (env : Env) (steps : List (ChainStep Expr)) (superReceiver : Bool)
  | chainGet (env : Env) (steps : List (ChainStep Expr)) (value : Val)
  | chainCall (env : Env) (steps : List (ChainStep Expr)) (value receiver : Val)
  | hasKey (env : Env) (o : Expr)
  | hasBase (key : Val)
  | deleteBase (env : Env) (k : Expr)
  | deleteKey (base : Val)
  | assignSource (env : Env) (targets : List (Option Target))
  | assignStep (env : Env) (rest : List (Option Target)) (source : Val) (cursor : Option IteratorCursor)
  | assignRest (env : Env) (rest : List (Option Target)) (source : Val) (cursor : Option IteratorCursor)
  | assignTarget (env : Env) (rhs : Expr)
  | assignPut (env : Env) (r : Ref)
  | assignOpTarget (env : Env) (op : BinOp) (rhs : Expr)
  | assignOpRhs (env : Env) (r : Ref) (op : BinOp) (old : Val)
  | assignLogicalTarget (env : Env) (op : LogOp) (rhs : Expr)
  | updateTarget (env : Env) (inc pre : Bool)
  | callCallee (env : Env) (args : List Expr)
  | callArgs (callee this : Val)
  | methodBase (env : Env) (k : Expr) (args : List Expr)
  | methodKey (env : Env) (base : Val) (args : List Expr)
  | superCallKey (env : Env) (args : List Expr)
  | newCallee (env : Env) (args : List Expr)
  | newArgs (callee : Val)
  | primArgs (p : Prim)
  | unaryOperand (op : UnOp)
  | binaryLeft (env : Env) (op : BinOp) (b : Expr)
  | binaryRight (op : BinOp) (x : Val)
  | logicalLeft (env : Env) (op : LogOp) (b : Expr)
  | condTest (env : Env) (t e : Expr)
  | seqLeft (env : Env) (b : Expr)
  -- argument lists and targets
  | argHead (env : Env) (spread : Bool) (es : List Expr)
  | argTail (vs : List Val)
  | targetBase (env : Env) (k : Expr)
  | targetKey (base : Val)
  | targetSuperKey (env : Env)
  -- object literals, class bodies and fields
  | propsRest (env : Env) (a : Addr) (ps : List PropDef)
  | propKey (env : Env) (a : Addr) (p : PropDef)
  | propValue (a : Addr) (key : PropertyKey)
  | propSpread (a : Addr) (excluded : List Name)
  | propProto (a : Addr)
  | memberKey (env : Env) (proto c : Addr) (m : ClassMember) (ms : List ClassMember)
  | membersCons (field : Option (Bool × PropertyKey))
  | fieldValue (env : Env) (a : Addr) (k : PropertyKey) (init : Expr) (rest : List (PropertyKey × Expr))
  -- binding patterns
  | bindPropKey (env : Env) (kind : DeclKind) (field : BindingPattern) (rest : List (Expr × BindingPattern))
      (value : Val)
  | bindPropsRest (env : Env) (kind : DeclKind) (rest : List (Expr × BindingPattern)) (value : Val)
  /-- Catches a throw of an element's binding to close the iterator. -/
  | bindElemGuard (env : Env) (kind : DeclKind) (elements : List (Option BindingPattern))
      (cursor : Option IteratorCursor) (rest : Option BindingPattern)
  | bindDefault (env : Env) (kind : DeclKind) (pattern : BindingPattern)
  -- statements
  | exprStmt
  | declStmt (env : Env) (kind : DeclKind) (x : Name)
  | bindStmt (env : Env) (kind : DeclKind) (pattern : BindingPattern)
  | unitNormal
  | retStmt
  | iteTest (env : Env) (t e : Stmt)
  | loopInit (env : Env) (init : List Stmt) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopTest (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopBody (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopPostTest (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | loopUpdate (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  | breakScope
  | forOfSource (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt)
  | forOfBound (env : Env) (body : Stmt)
  /-- Catches a turn's completion and throw to close the iterator. -/
  | forOfTurn (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (cursor : IteratorCursor)
  | labelScope (label : Name)
  | labelContinue (label : Name)
  | throwStmt
  /-- Catches a throw of the protected statement. -/
  | catch (env : Env) (param : Option Name) (handler : Stmt)
  /-- Catches every completion of the protected statement to run the finalizer. -/
  | finally (env : Env) (finalizer : Stmt)
  | afterFinally (body : Except Val Flow)
  | stmtsRest (env : Env) (ss : List Stmt)

/-- What a finished control hands to the frame below it. -/
inductive Ret where
  | val (v : Val)
  | vals (vs : List Val)
  | ref (r : Ref)
  | unit
  | flow (f : Flow)
  | keys (ks : List (Bool × PropertyKey))
  /-- An `await` paused the activation (only on a machine that suspends): the awaited value, and the frames that
  wait for the value it resumes with. -/
  | paused (value : Val) (frames : List Frame)

/-- What the machine does next. -/
inductive Control where
  | expr (env : Env) (e : Expr)
  /-- An argument or element list, spreads expanded: `vals`. -/
  | args (env : Env) (es : List Expr)
  | target (env : Env) (t : Target)
  /-- The rest of an object literal's properties on the object at `a`: `unit`. -/
  | props (env : Env) (a : Addr) (ps : List PropDef)
  /-- The rest of a class body: the field keys, as `evalMembers`. -/
  | members (env : Env) (proto c : Addr) (ms : List ClassMember)
  /-- The rest of the fields to define on the object at `a`: `unit`. -/
  | fields (env : Env) (a : Addr) (fs : List (PropertyKey × Expr))
  /-- The rest of an optional chain, as `evalChain`. -/
  | chain (env : Env) (steps : List (ChainStep Expr)) (value receiver : Val) (shorted : Bool)
  | bind (env : Env) (kind : DeclKind) (pattern : BindingPattern) (value : Val)
  /-- The rest of an object pattern's properties, read from `value`. -/
  | bindProps (env : Env) (kind : DeclKind) (props : List (Expr × BindingPattern)) (value : Val)
  /-- Array assignment keeps the source as its expression result, even after exhaustion. -/
  | assignElems (env : Env) (targets : List (Option Target)) (source : Val) (cursor : Option IteratorCursor)
  /-- The rest of an array pattern's elements, then its rest element. -/
  | bindElems (env : Env) (kind : DeclKind) (elements : List (Option BindingPattern))
      (cursor : Option IteratorCursor) (rest : Option BindingPattern)
  /-- An array pattern's rest element, after its elements. -/
  | bindRest (env : Env) (kind : DeclKind) (cursor : Option IteratorCursor) (rest : Option BindingPattern)
  | stmt (env : Env) (s : Stmt)
  | stmts (env : Env) (ss : List Stmt)
  /-- A loop turn, as `loop`. -/
  | loop (env : Env) (fresh : List Name) (test update : Expr) (body : Stmt) (postTest : Bool)
  /-- The next turn of a `for … of` loop over `cursor`. -/
  | forOfNext (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (cursor : IteratorCursor)
  /-- One turn of a `for … of` loop on `value`: its scope, binding and body. -/
  | forOfTurn (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (value : Val)
  | ret (r : Ret)
  | raise (v : Val)

abbrev Config := Control × List Frame

end Machine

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
  | host (name : HostIdentity)
  /-- Part of the code the world runs with the supplied cells. The constructor capability is
  independent of changes to the function's public `prototype` property. -/
  | opaque (code part : Nat) (cells : List (Option Addr)) (constructor : Bool)
  /-- A handler of an `await` (Await, ECMA-262 § 27.7.5.3): resuming runs `rest` in `env`, the async function's
  scope, after putting the awaited value in `target` (or throwing it when `rejected`), and settles `promise`, the
  async function's promise. Only a job calls it. -/
  | awaitResume (rest : List Stmt) (env : Env) (target : AwaitTarget) (promise : Addr) (rejected : Bool)
  /-- A handler of an `await` on a machine that suspends: resuming runs `frames`, the paused activation of the async
  function whose promise is `promise`, on the awaited value (or throws it when `rejected`). Only a job calls it. -/
  | awaitContinuation (frames : List Machine.Frame) (promise : Addr) (rejected : Bool)

/-- A PromiseCapability Record (ECMA-262 § 27.2.1.1). -/
structure PromiseCapability where
  promise : Val
  resolve : Val
  reject : Val
  deriving DecidableEq

/-- The two PromiseReaction Records (§ 27.2.1.2) one PerformPromiseThen registers. It always appends one to
[[PromiseFulfillReactions]] and one to [[PromiseRejectReactions]] with the same capability, so one entry holds the
pair. A handler is `none` when it was not callable (an empty handler, which passes the argument through). -/
structure PromiseReaction where
  capability : Option PromiseCapability
  onFulfilled : Option Val
  onRejected : Option Val
  deriving DecidableEq

/-- [[PromiseState]] and [[PromiseResult]] (§ 27.2.6). A pending promise also holds its reactions, oldest first;
settling it turns them into jobs (TriggerPromiseReactions, § 27.2.1.8). [[PromiseIsHandled]] and
HostPromiseRejectionTracker are not modeled. -/
inductive PromiseSlot where
  | pending (reactions : List PromiseReaction)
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

def CollectionKind.all : List CollectionKind :=
  [.map, .set, .weakMap, .weakSet]

/-- A primitive value: what the program and the host hand each other. -/
inductive Primitive where
  | undef
  | null
  | bool (b : Bool)
  | bigint (n : Int)
  | num (n : Float)
  | str (s : JSString)
  deriving DecidableEq

/-- Shared Set and Map keys retain modeled heap identity without coercion. -/
inductive SetKey where
  | prim (value : Primitive)
  | obj (address : Addr)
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

def IntegerViewKind.intrinsicId : IntegerViewKind → IntrinsicId
  | .uint8 => .«%Uint8Array%»
  | .uint16 => .«%Uint16Array%»
  | .int32 => .«%Int32Array%»
  | .uint32 => .«%Uint32Array%»

def IntegerViewKind.prototypeIntrinsicId : IntegerViewKind → IntrinsicId
  | .uint8 => .«%Uint8Array.prototype%»
  | .uint16 => .«%Uint16Array.prototype%»
  | .int32 => .«%Int32Array.prototype%»
  | .uint32 => .«%Uint32Array.prototype%»

def IntegerViewKind.ofName? (name : String) : Option IntegerViewKind :=
  all.find? (·.name == name)

def IntegerViewKind.width : IntegerViewKind → Nat
  | .uint8 => 1
  | .uint16 => 2
  | .int32 | .uint32 => 4

/-- Integer storage stays in the world. The heap object owns its ordinary
properties and prototype independently of this backing store. -/
structure IntegerView where
  backing : HostIdentity
  length : Nat
  kind : IntegerViewKind
  deriving DecidableEq, Repr

structure ProxySlots where
  target : Addr
  handler : Addr
  callable : Bool
  deriving DecidableEq

/-- Private brand, preserved even when the iterator is exhausted or its
prototype is changed. Array and Map value iterators both retain a source
address and the next index. -/
inductive ValueIteratorBrand where
  | map | array
  deriving DecidableEq

structure MapValueCursor where
  brand : ValueIteratorBrand
  source : Option Addr
  index : Nat := 0
  deriving DecidableEq

/-- The [[GeneratorContext]] of a generator object suspended at its start (`Invocation.suspended`): the call
that made it. Its parameters are plain identifiers, so binding them can wait for the first resumption. -/
structure SuspendedStart where
  callee : Addr
  this : Val
  args : List Val
  deriving DecidableEq

/-- Which exotic behavior or internal slots an object has. One object has at most one; a function's `code` is
independent of it. -/
inductive ObjKind where
  | ordinary
  /-- CreateUnmappedArgumentsObject gives an ordinary object a [[ParameterMap]]
  slot whose value is undefined. Its presence survives changes to properties. -/
  | strictArguments
  /-- An array with its indexed properties and length stored in `props`. -/
  | array
  | integerView (view : IntegerView)
  | regexp (data : RegExpData)
  /-- [[SetData]]. -/
  | set (entries : List SetKey)
  /-- Ordered [[MapData]] entries; both keys and values may retain heap objects. -/
  | map (entries : List (SetKey × Val))
  /-- WeakSet members. Weak keys are identity tests, never edges in `Obj.nodes`: no operation can retrieve a key
  from this slot. Addresses are not recycled. -/
  | weakSet (members : List Addr)
  | mapValueCursor (cursor : MapValueCursor)
  | proxy (slots : ProxySlots)
  /-- A generator object suspended at its start. -/
  | generator (start : SuspendedStart)
  /-- [[PromiseState]], [[PromiseResult]] and the pending reactions. -/
  | promise (slot : PromiseSlot)
  /-- [[BooleanData]], [[NumberData]] or [[StringData]] of a wrapper object. A String wrapper also keeps its
  `"length"` and index properties in `props`. -/
  | primitiveWrapper (data : Primitive)
  deriving DecidableEq

structure Obj where
  proto : Option Addr
  props : List (PropertyKey × Property)
  code : Option Code := none
  kind : ObjKind := .ordinary
  /-- [[Extensible]]. Whether the object is sealed or frozen follows from this and its descriptors
  (`Obj.testIntegrity`). -/
  extensible : Bool := true
  /-- Once enumerated, record changes to the prototype, own keys or their enumerability. -/
  forInRevision : Option Nat := none
  /-- Revisions attached to a private `for-in` key table, in prototype-chain order. -/
  forInSnapshot : List Nat := []

@[simp] def ObjKind.strictArguments? : ObjKind → Bool
  | .strictArguments => true
  | _ => false

@[simp] def ObjKind.array? : ObjKind → Bool
  | .array => true
  | _ => false

@[simp] def ObjKind.integerView? : ObjKind → Option IntegerView
  | .integerView view => some view
  | _ => none

@[simp] def ObjKind.regexp? : ObjKind → Option RegExpData
  | .regexp data => some data
  | _ => none

@[simp] def ObjKind.setData? : ObjKind → Option (List SetKey)
  | .set entries => some entries
  | _ => none

@[simp] def ObjKind.weakSetData? : ObjKind → Option (List Addr)
  | .weakSet members => some members
  | _ => none

@[simp] def ObjKind.mapData? : ObjKind → Option (List (SetKey × Val))
  | .map entries => some entries
  | _ => none

@[simp] def ObjKind.mapValueCursor? : ObjKind → Option MapValueCursor
  | .mapValueCursor cursor => some cursor
  | _ => none

@[simp] def ObjKind.proxy? : ObjKind → Option ProxySlots
  | .proxy slots => some slots
  | _ => none

@[simp] def ObjKind.generator? : ObjKind → Option SuspendedStart
  | .generator start => some start
  | _ => none

@[simp] def ObjKind.promise? : ObjKind → Option PromiseSlot
  | .promise slot => some slot
  | _ => none

/-! Slot views of `Obj.kind`. They are reducible, so a structure update that keeps `kind` keeps them by `rfl`. -/

abbrev Obj.strictArguments (o : Obj) : Bool := o.kind.strictArguments?
abbrev Obj.array (o : Obj) : Bool := o.kind.array?
abbrev Obj.integerView (o : Obj) : Option IntegerView := o.kind.integerView?
abbrev Obj.regexp (o : Obj) : Option RegExpData := o.kind.regexp?
abbrev Obj.setData (o : Obj) : Option (List SetKey) := o.kind.setData?
abbrev Obj.weakSetData (o : Obj) : Option (List Addr) := o.kind.weakSetData?
abbrev Obj.mapData (o : Obj) : Option (List (SetKey × Val)) := o.kind.mapData?
abbrev Obj.mapValueCursor (o : Obj) : Option MapValueCursor := o.kind.mapValueCursor?
abbrev Obj.proxy (o : Obj) : Option ProxySlots := o.kind.proxy?
abbrev Obj.generator (o : Obj) : Option SuspendedStart := o.kind.generator?
abbrev Obj.promise (o : Obj) : Option PromiseSlot := o.kind.promise?

/-- ECMAScript's [[Call]]-based callable test for an allocated object. A
proxy's callability is fixed by its slots; ordinary callable objects carry code. -/
def Obj.isCallable (o : Obj) : Bool := o.proxy.map (·.callable) |>.getD o.code.isSome

inductive IntegrityLevel where
  | sealed
  | frozen
  deriving DecidableEq

/-- The per-property condition of TestIntegrityLevel (§7.3.16). -/
def Property.meets : IntegrityLevel → Property → Bool
  | .sealed, p => !p.configurable
  | .frozen, .data _ writable _ configurable | .frozen, .named _ writable _ configurable => !writable && !configurable
  | .frozen, .accessor _ _ _ configurable => !configurable
  | .frozen, .unobserved => false

def Obj.hasUnobserved (o : Obj) : Bool :=
  o.props.any fun (_, p) => p matches .unobserved

/-- TestIntegrityLevel (§7.3.16) for an object whose own properties are all in `props`. The elements of an
integer view are not, so callers handle a nonempty view first. -/
def Obj.testIntegrity (level : IntegrityLevel) (o : Obj) : Bool :=
  !o.extensible && o.props.all fun (_, p) => p.meets level

/-- Replace the cursor of a Map value iterator. Any other object is unchanged. -/
def Obj.withMapValueCursor (cursor : MapValueCursor) (o : Obj) : Obj :=
  match o.kind with
  | .mapValueCursor _ => { o with kind := .mapValueCursor cursor }
  | _ => o

@[simp] theorem Obj.withMapValueCursor_proto (c : MapValueCursor) (o : Obj) :
    (o.withMapValueCursor c).proto = o.proto := by
  unfold Obj.withMapValueCursor; split <;> rfl

@[simp] theorem Obj.withMapValueCursor_props (c : MapValueCursor) (o : Obj) :
    (o.withMapValueCursor c).props = o.props := by
  unfold Obj.withMapValueCursor; split <;> rfl

@[simp] theorem Obj.withMapValueCursor_integerView (c : MapValueCursor) (o : Obj) :
    (o.withMapValueCursor c).integerView = o.integerView := by
  unfold Obj.withMapValueCursor; split <;> simp_all

@[simp] theorem Obj.withMapValueCursor_proxy (c : MapValueCursor) (o : Obj) :
    (o.withMapValueCursor c).proxy = o.proxy := by
  unfold Obj.withMapValueCursor; split <;> simp_all

/-- Update the slot of an object that is already a Promise; any other object is left alone. -/
def Obj.mapPromise (f : PromiseSlot → PromiseSlot) (o : Obj) : Obj :=
  match o.kind with
  | .promise slot => { o with kind := .promise (f slot) }
  | _ => o

@[simp] theorem Obj.mapPromise_proto (f : PromiseSlot → PromiseSlot) (o : Obj) :
    (o.mapPromise f).proto = o.proto := by
  unfold Obj.mapPromise; split <;> rfl

@[simp] theorem Obj.mapPromise_props (f : PromiseSlot → PromiseSlot) (o : Obj) :
    (o.mapPromise f).props = o.props := by
  unfold Obj.mapPromise; split <;> rfl

@[simp] theorem Obj.mapPromise_integerView (f : PromiseSlot → PromiseSlot) (o : Obj) :
    (o.mapPromise f).integerView = o.integerView := by
  unfold Obj.mapPromise; split <;> simp_all

@[simp] theorem Obj.mapPromise_proxy (f : PromiseSlot → PromiseSlot) (o : Obj) :
    (o.mapPromise f).proxy = o.proxy := by
  unfold Obj.mapPromise; split <;> simp_all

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

@[simp] theorem Obj.withWrite_kind (f : Obj → Obj) (o : Obj) : (o.withWrite f).kind = (f o).kind := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_array (f : Obj → Obj) (o : Obj) : (o.withWrite f).array = (f o).array := by
  unfold Obj.withWrite
  split <;> rfl

@[simp] theorem Obj.withWrite_extensible (f : Obj → Obj) (o : Obj) :
    (o.withWrite f).extensible = (f o).extensible := by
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
  | .bigint n => .bigint n
  | .num n => .num n
  | .str s => .str s

def SetKey.val : SetKey → Val
  | .prim p => p.val
  | .obj a => .obj a

def Val.primitive? : Val → Option Primitive
  | .undef => some .undef
  | .null => some .null
  | .bool b => some (.bool b)
  | .bigint n => some (.bigint n)
  | .num n => some (.num n)
  | .str s => some (.str s)
  | .symbol _ | .checkerSymbol _ _ | .obj _ | .error .. | .host _ => none

/-- A writable, non-enumerable, configurable property initialized with this intrinsic identity,
for example [Array.prototype.constructor](https://tc39.es/ecma262/#sec-array.prototype.constructor). -/
def intrinsicLink (key : String) (identity : HostIdentity) : PropertyKey × Property :=
  (.str key, .data (.host identity) true false true)

def stringTag (name : String) : PropertyKey × Property :=
  (.symbol (.wellKnown .toStringTag), .data (.str name) false false true)

def fixedProperty (key : PropertyKey) (value : Val) : PropertyKey × Property :=
  (key, .data value false false false)

def constructorLink (addr : Addr) : PropertyKey × Property :=
  ("constructor", .data (.obj addr) true false true)

def nativeFunctionProperties (name : String) (length : Nat) : List (PropertyKey × Property) :=
  [("length", .data (.num (Float.ofNat length)) false false true),
   ("name", .data (.str name) false false true)]

end CoreJS

end

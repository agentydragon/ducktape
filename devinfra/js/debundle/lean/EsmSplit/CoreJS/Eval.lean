module

public import EsmSplit.CoreJS.AsyncPrefix
public import EsmSplit.CoreJS.Iterator
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error.Calls
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.ModuleOrder
public import Std.Data.HashMap.Lemmas

@[expose] public section

/-!
# CoreJS: the interpreter

Total functions, by recursion on a bound `fuel` on the depth of the evaluation: every rule spends one unit on each
part it evaluates. A program that needs more ends in `Res.fuel`.

A scope's bindings are made when the scope is entered (a block, a function body; for a module, when the program is linked): `var` names start as
`undefined`, `let`, `const` and class names start uninitialized, and function declarations are made right away. A
declaration statement then only gives its binding a value.
-/

namespace CoreJS

variable {W : World}

/-- A symbol is a valid ToPrimitive result. An opaque host value may
lack even a known type; never turn that uncertainty into a TypeError. -/
def primitiveResult (result : Val) (onObject : M W Val) : M W Val :=
  match result with
  | .obj _ | .error .. => onObject
  | .host _ => unknown "unsupported host conversion result"
  | _ => pure result

def conversionFailure : M W Val :=
  throwErr .type "cannot convert object to primitive value"

/-- One step of [OrdinaryToPrimitive](https://tc39.es/ecma262/#sec-ordinarytoprimitive).
The continuation performs its own lookup in the state left by this step.
The original Object.prototype.valueOf returns this object unchanged. -/
def ordinaryPrimitiveStep (call : Call W) (a : Addr) (name : String) (next : M W Val) : M W Val := do
  let method ← getOrdinaryFromWith (fun x => x) call a (.obj a) (.str name)
  match method with
  | .obj f =>
    if (← getNonProxyObj f).code.isSome then
      primitiveResult (← call method (.obj a) []) next
    else next
  | .host id =>
    if id == IntrinsicName.prototypeMethod "Object.prototype" "valueOf" then next
    else unknown "unsupported host conversion method"
  | _ => next

/-- [ToPrimitive](https://tc39.es/ecma262/#sec-toprimitive) with no preferred
type. An exotic method gets "default"; only a missing method selects the
number order. Do not fall back after an exotic method returns an object. -/
def defaultPrimitive (call : Call W) (v : Val) : M W Val :=
  match v with
  | .obj a => do
    let hook ← getOrdinaryFromWith (fun x => x) call a v (.symbol (.wellKnown .toPrimitive))
    match hook with
    | .undef | .null =>
      ordinaryPrimitiveStep call a "valueOf" (ordinaryPrimitiveStep call a "toString" conversionFailure)
    | .host _ => unknown "unsupported host @@toPrimitive"
    | _ => primitiveResult (← call hook v [.str "default"]) conversionFailure
  | .error .. | .host _ => unknown "unsupported conversion receiver"
  | _ => pure v

def objectAddition (op : BinOp) (x y : Val) : Bool :=
  ((x matches .obj _) || (y matches .obj _)) && op == .add

/-- ApplyStringOrNumericBinaryOperator converts both values, left first,
only after both operand expressions have run. -/
def applyBinary (call : Call W) (op : BinOp) (x y : Val) : M W Val := do
  if objectAddition op x y then
    let left ← defaultPrimitive call x
    let right ← defaultPrimitive call y
    lift (binop op left right W.hostObject)
  else lift (binop op x y W.hostObject)
/-- The value of a completed ordinary function body. -/
def Flow.functionResult : Flow → M W Val
  | .ret v => pure v
  | _ => pure .undef

def getRef (call : Call W) (env : Env) : Ref → M W Val
  | .name x | .frozen x => readVar env x
  | .prop base key => getProp call base key
  | .superProp _ parent receiver key => do
    match parent with
    | some parent => getFrom call parent receiver (← toKey key)
    | none => throwErr .type "cannot read properties of null super base"

/-- The specification fixes a super reference's base before the right-hand side runs; V8 reads
it again when it writes. Refuse a right-hand side that changed it, where the two disagree. -/
def putRef (call : Call W) (env : Env) : Ref → Val → M W Unit
  | .name x, v => writeVar env x v
  | .frozen _, _ => throwErr .type "assignment to constant variable"
  | .prop base key, v => setProp call base key v
  | .superProp home parent receiver key, v => do
    if (← getNonProxyObj home).proto != parent then
      unknown "the right-hand side changed the super base"
    else
      match parent with
      | some parent => setFromWith call parent receiver (← toKey key) v
      | none => throwErr .type "cannot set properties of null super base"

/-- The scope the body of a function or a class sees: with a binding for its own name, if it has one (`self`). -/
def selfScope (env : Env) (self : Bool) (name : Name) : M W Env :=
  if self then declare env [(name, { value := none, mutable := false })] else pure env

/-- That binding gets its value once the function or class exists. -/
def initSelf (env : Env) (self : Bool) (name : Name) (v : Val) : M W Unit :=
  if self then initVar env name v else pure ()

/-- A generator has a fresh prototype with no own constructor. An ordinary constructor's prototype
has an own property pointing back to the function. -/
def addPrototype (a : Addr) (kind : FuncKind := .normal) : M W Unit := do
  let p ←
    alloc
        { proto := some kind.instanceProto,
          props :=
            if kind == .normal then [("constructor", .data (.obj a) true false true)] else [] }
  initializeObj a fun o =>
      { o with
        props :=
          o.props ++ [(PropertyKey.str "prototype", Property.data (.obj p) true false false)] }

/-- A function object for `f`, closed over the bindings of `env` that its code can mean. -/
def makeFunc (env : Env) (f : Func) (displayName : DisplayName := f.display) : M W Val := do
  let env ← selfScope env f.self f.name
  let closed := env.capture f.closes
  let closed := if f.kind == .normal then { closed with home := none } else closed
  let a ←
    alloc
        { proto := some f.intrinsicProto, code := some (.closure f closed []),
          props :=
            [("length", .data (.num (Float.ofNat f.length)) false false true),
              ("name", displayName.property)] }
  (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure ())
  initSelf env f.self f.name (.obj a)
  pure (.obj a)

/-- Class methods use the evaluated property key for SetFunctionName. The
visible name and the closure's lexical name are independent. -/
def makeClassMethod (env : Env) (home : Addr) (key : PropertyKey) (affix : String) (f : Func) :
    M W Val :=
  match key with
  | .str name => makeFunc { env with home := some home } f (.fixed (affix ++ name))
  | .symbol (.wellKnown sym) =>
    makeFunc { env with home := some home } f (.fixed (affix ++ s!"[{sym.description}]"))
  | .symbol (.fresh _) | .symbol (.registered _) => unknown "computed class method needs an unmodeled symbol description"

/-- A function whose body is part `part` of the opaque code `code`, closed over `cells`. -/
def makeOpaque (code part : Nat) (cells : List (Option Addr)) (name : DisplayName) (length : Nat)
    (constructor : Bool) (proto : Addr := functionProto) : M W Val := do
  let a ←
    alloc
        { proto := some proto, code := some (.opaque code part cells constructor),
          props :=
            [("length", .data (.num (Float.ofNat length)) false false true),
              ("name", name.property)] }
  (if constructor then addPrototype a else pure ())
  pure (.obj a)

/-- An opaque generator declaration's function object. Like a concrete
generator (`makeFunc`), it is not a constructor and has its own `prototype`,
from which the world's generator objects inherit. -/
def makeOpaqueGenerator (code part : Nat) (cells : List (Option Addr)) (name : DisplayName) (length : Nat)
    (async : Bool) : M W Val := do
  let a ←
    alloc
        { proto := some (if async then asyncGeneratorFunctionProto else generatorFunctionProto),
          code := some (.opaque code part cells false),
          props :=
            [("length", .data (.num (Float.ofNat length)) false false true),
              ("name", name.property)] }
  addPrototype a (if async then .asyncGenerator else .generator)
  pure (.obj a)

/-- GeneratorStart (ECMA-262 § 27.5.3.1) for `Invocation.suspended`: the generator object inherits from the
callee's current `prototype` (OrdinaryCreateFromConstructor, § 10.1.13). A generator function's `prototype` is
a nonconfigurable data property, so reading it runs no code. When it holds no object, JavaScript falls back to
%GeneratorPrototype%; the model stops there. -/
def startGenerator (callee : Addr) (this : Val) (args : List Val) : M W Val := do
  let f ← getNonProxyObj callee
  match f.props.lookup (.str "prototype") with
  | some (.data (.obj proto) ..) =>
    pure (.obj (← alloc { proto := some proto, props := [], kind := .generator ⟨callee, this, args⟩ }))
  | _ => unknown "a generator function's prototype is not a modeled object"

/-- Whether `this` is a program generator object, which `%GeneratorPrototype%.next`, `return` and `throw`
would resume. -/
def State.programGenerator (s : State W) : Val → Bool
  | .obj a => (s.objAt a).any (·.generator.isSome)
  | _ => false

/-- Ordinary call expressions keep callee and argument evaluation in order. -/
abbrev directExprCall {m : Type → Type} [Monad m] (call : Val → Val → List Val → m Val)
    (callee : m Val) (args : m (List Val)) : m Val := do
  call (← callee) .undef (← args)

/-- A host callback hands the value back only after the inner call returns. -/
abbrev requestCall {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (f this : WVal) (args : List WVal) : m Told := do
  let result ← call (← sync (fromW f)) (← sync (fromW this)) (← sync (args.mapM fromW))
  pure (.value (← sync (toW result)))

/-- Evaluate receiver and key before reading the property in the caller's effect. -/
abbrev readProperty {m : Type → Type} [Monad m] (read : Val → Val → m Val) (receiver key : m Val) :
    m Val := do
  read (← receiver) (← key)

abbrev requestGet {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (read : Val → Val → m Val) (receiver key : WVal) : m Told := do
  let value ← read (← sync (fromW receiver)) (← sync (fromW key))
  pure (.value (← sync (toW value)))

/-- What a request of the world does, given what a call and `new` do. -/
def perform (call : Call W) (construct : Val → List Val → M W Val) (code : Nat)
    (cells : List (Option Addr)) : Request → M W Told
  | .readVar i => do
    pure (.value (← toW (← readCell (← opaqueCell cells i))))
  | .writeVar i v => do
    writeCell (← opaqueCell cells i) (← fromW v)
    pure (.value (.prim .undef))
  | .initVar i v => do
    setCell (← opaqueCell cells i) (← fromW v)
    pure (.value (.prim .undef))
  | .get o k => requestGet (fun run => run) (getProp call) o k
  | .set o k v => do
    setProp call (← fromW o) (← fromW k) (← fromW v)
    pure (.value (.prim .undef))
  | .delete o k => do
    pure (.value (← toW (← deleteProp (← fromW o) (← fromW k))))
  | .has k o => do
    pure (.value (← toW (← hasProp (← fromW k) (← fromW o))))
  | .keys o => do
    let keys ← ownKeys (← fromW o)
    let some names :=
      keys.mapM PropertyKey.string? | unknown "symbol property keys cross the opaque host boundary"
    pure (.keys names)
  | .stringKeys o => do
    let keys ← ownKeys (← fromW o)
    pure (.keys (keys.filterMap PropertyKey.string?))
  | .numericArray o => do
    pure (.numbers (← readNumericArray (← fromW o)))
  | .setEntry receiver index => do
    let entries ← readSet (← fromW receiver)
    match entries[index]? with
    | some key => pure (.setEntry (some (← toW key.val)))
    | none => pure (.setEntry none)
  | .call f this args => requestCall (fun run => run) call f this args
  | .construct f args => do
    pure (.value (← toW (← construct (← fromW f) (← args.mapM fromW))))
  | .newObject proto => do
    let parent ←
      match proto with
      | none =>
        pure (some objectProto)
      | some p =>
        some <$> requireObj "object prototype" (← fromW p)
    pure (.value (← toW (.obj (← alloc { proto := parent, props := [] }))))
  | .newError kind message => do
    let addr ← Error.allocate kind message
    pure (.value (← toW (.obj addr)))
  | .newIntegerView name backing length target => do
    let some kind := IntegerViewKind.ofName? name
      | unknown "unknown typed array constructor"
    if (← fromW target) != .obj (integerViewConstructor kind) then
      unknown "unsupported typed array new target"
    let addr ← alloc {
      proto := some (integerViewProto kind), props := [],
      kind := .integerView { backing, length, kind } }
    pure (.value (← toW (.obj addr)))
  | .newFunction part name length constructor => do
    pure (.value (← toW (← makeOpaque code part cells (.fixed name) length constructor)))
  | .prim (.privateSlot _) _ => unknown "private element operations require lexical access"
  | .prim .integerViewGlobals _ => unknown "global object record requires identifier resolution"
  | .prim p args => do
    pure (.value (← toW (← prim call p (← args.mapM fromW))))
  | .done _ | .throw _ | .unknown _ => unknown "model: an ending is not a request"

/-- How the world is told what a request ended with. -/
def toldOf : Except Val Told → M W Told
  | .ok told => pure told
  | .error v => do
    pure (.threw (← toW v))

/-- A request continuation sees normal replies and caught throws. Unknown,
fuel, and sealed-write results bypass it unchanged. -/
theorem M.attempt_bind_apply (m : M W α) (resume : Except Val α → M W β) (state : State W) :
    ((attempt m) >>= resume) state =
      match m state with
      | .ok value next => resume (.ok value) next
      | .throw value next => resume (.error value) next
      | .unknown why next => .unknown why next
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  rw [M.bind_apply]
  cases h : m state <;> simp [attempt, h]

/-- The bindings an opaque statement is handed, in the order of `opaqueNames`. -/
def opaqueCells (env : Env) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) : List (Option Addr) :=
  (opaqueNames decls funs free).map fun x => env.vars.lookup x

/-- What an opaque statement that only makes functions does: its `k`-th declaration gets a new function, part
`part + k` of the code, as a declaration with that function as its initializer would. -/
def initClosures (code : Nat) (cells : List (Option Addr)) (env : Env) :
    List (Name × DeclKind) → List (String × Nat × Bool) → Nat → M W Unit
  | [], [], _ => pure ()
  | (x, kind) :: decls, (name, length, constructor) :: fns, part => do
    let v ← makeOpaque code part cells (.fixed name) length constructor
    (if kind == .var then writeVar env x v else initVar env x v)
    initClosures code cells env decls fns (part + 1)
  | _, _, _ => unknown "model: an opaque statement has as many functions as declarations"

/-- Enter the scope of a statement list: its lexical names, and its function declarations with their values. -/
def enterBlock (env : Env) (ss : List Stmt) : M W Env := do
  let env ← declare env ((lexDecls ss).map fun (x, mutable) => (x, { value := none, mutable }))
  (funDecls ss).forM fun f => do
      initVar env f.name (← makeFunc env f)
  pure env

/-- The descriptors of a freshly allocated dense array, in element order. -/
def arrayObject (vs : List Val) : Obj :=
  let items :=
    vs.zipIdx.map fun (v, i) => (PropertyKey.str (toString i), Property.data v true true true)
  { proto := some arrayProto, kind := .array,
    props :=
      items ++
        [(PropertyKey.str "length",
            Property.data (.num (Float.ofNat vs.length)) true false false)] }

def fixedParameterBindings (names : List Name) (args : List Val) : List (Name × Binding) :=
  names.zipIdx.map fun (x, i) => (x, { value := some (args.getD i .undef), mutable := true })

/-- Rest packs the arguments after the fixed prefix into a fresh dense array.
Packing performs no iterator lookup and does not read the ambient Array binding. -/
def parameterBindings (f : Func) (args : List Val) : M W (List (Name × Binding)) :=
  match f with
  | .withRest _ _ _ fixed rest _ _ => do
    let packed ← alloc (arrayObject (args.drop fixed.length))
    return fixedParameterBindings fixed args ++
        [(rest, { value := some (.obj packed), mutable := true })]
  | _ => pure (fixedParameterBindings f.params args)

def newTargetBindings (f : Func) (newTarget : Val) : List (Name × Binding) :=
  if !f.kind.isArrow && (freeStmts f.body).contains newTargetName then
    [(newTargetName, { value := some newTarget, mutable := false })]
  else []

/-- CreateUnmappedArgumentsObject for strict ECMAScript code. Indexed data
properties and length are independent of the formal parameter bindings. -/
def strictArgumentsObject (vs : List Val) : Obj :=
  let indices :=
    vs.zipIdx.map fun (v, i) => (PropertyKey.str (toString i), Property.data v true true true)
  let poison := Val.host IntrinsicName.throwTypeError
  { proto := some objectProto, kind := .strictArguments,
    props :=
      indices ++
        [(PropertyKey.str "length", Property.data (.num (Float.ofNat vs.length)) true false true),
          (PropertyKey.str "callee", Property.accessor poison poison false false),
          (PropertyKey.symbol (.wellKnown .iterator),
            Property.data (.host "Array.prototype.values") true false true)] }

/-- Arrow functions resolve arguments through the environment captured at creation. -/
def strictArgumentsBindings (f : Func) (vs : List Val) : M W (List (Name × Binding)) := do
  if !f.kind.isArrow && (freeStmts f.body).contains "arguments" then
    let a ← alloc (strictArgumentsObject vs)
    return [("arguments", { value := some (.obj a), mutable := true })]
  return []

/-- Enter a function body: the parameters, the `var` names, then the scope of the body. An arrow keeps the `this` it closed over. -/
def enterFunction (f : Func) (closed : Env) (this : Val) (args : List Val)
    (newTarget : Val := .undef) : M W Env := do
  let implicitArgs ← strictArgumentsBindings f args
  let params ← parameterBindings f args
  let vars :=
    ((varNamesOf f.body).eraseDups.filter (!f.params.contains ·)).map fun x =>
      (x, { value := some .undef, mutable := true : Binding })
  let env ←
    declare { closed with this := if f.kind.isArrow then closed.this else this }
        (((params ++ vars) ++ implicitArgs) ++ newTargetBindings f newTarget)
  enterBlock env f.body

/-- The bindings of `names` as they are in `s`. -/
def boundCells (s : State W) (env : Env) (names : List Name) : List (Name × Binding) :=
  names.filterMap fun x => do
    let b ← s.cellAt (← env.vars.lookup x)
    pure (x, b)

/-- A copy of the innermost bindings of `names`: each turn of a `for` loop has its own (`CreatePerIterationEnvironment`). -/
def copyBindings (env : Env) (names : List Name) : M W Env := do
  let s ← getState
  declare env (boundCells s env names)

/-- Constructor capability, without reading the user-visible `prototype` property. -/
def isConstructor (v : Val) : M W Bool := do
  match v with
  | .obj a =>
    match (← getNonProxyObj a).code with
    | some .derived | some (.derivedFields ..) | some (.derivedBody ..) =>
      pure true
    | some (.closure f _ _) =>
      pure (f.kind == .normal || f.kind == .classCtor)
    | some (.host name) =>
      if name == "Function.prototype" then
        pure false
      else if name == IntrinsicName.object || (errorRealmConstructor? name).isSome then
        pure true
      else
        unknown "host constructor capability"
    | some (.opaque _ _ _ constructor) =>
      pure constructor
    | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
      pure false
  | .host name =>
    if name == IntrinsicName.object || name == DOMException.identity || name == Error.identity then pure true
    else unknown "host constructor capability"
  | _ =>
    pure false

/-- Resolve the constructor's own prototype-chain link. -/
def finishClassParents (base : Val) (parent : Option Addr) : M W (Addr × Option Addr) :=
  match base with
  | .obj a => pure (a, parent)
  | .host name =>
    if name == IntrinsicName.object then pure (objectConstructorLink, parent)
    else if name == DOMException.identity then pure (domExceptionConstructorLink, parent)
    else if name == Error.identity then pure (errorConstructorLink, parent)
    else unknown "host superclass"
  | _ => unknown "host superclass"

/-- Resolve non-null heritage through constructor capability and the prototype property. -/
def classParentsNonNull (call : Call W) (base : Val) : M W (Addr × Option Addr) := do
  if !(← isConstructor base) then
    throwErr .type "superclass is not a constructor"
  else
    do
      let p ← getProp call base (.str "prototype")
      let pp ←
        match p with
        | .null =>
          pure none
        | .obj a =>
          pure (some a)
        | .host _ =>
          unknown "host superclass prototype"
        | _ =>
          throwErr .type "superclass prototype is not an object or null"
      finishClassParents base pp

/-- Heritage checks and the two prototype links, before allocating the class. -/
def classParents (call : Call W) : Val → M W (Addr × Option Addr)
  | .null => pure (functionProto, none)
  | base => classParentsNonNull call base

def derivedCtorCode (env : Env) (ctor : Option (List Stmt × SuperCall × Func))
    (fields : List (PropertyKey × Expr)) : Code × Nat :=
  let closed := env.capture (derivedCtorFree ctor ++ fields.flatMap (·.2.free))
  match ctor, fields with
  | none, [] => (.derived, 0)
  | none, _ => (.derivedFields closed fields, 0)
  | some (before, args, body), _ => (.derivedBody before args body closed fields, body.length)

/-- Only constructors with pre-super receiver captures allocate this extra cell. -/
def capturesDerivedReceiver (before : List Stmt) (args : SuperCall) : Bool :=
  (freeStmts before ++ freeSuperArgs args).contains derivedReceiverName

def initCapturedReceiver (env : Env) (receiver : Val) (captured : Bool) : M W Unit :=
  if captured then initVar env derivedReceiverName receiver else pure ()

/-- The two parts share parameters and declarations. Scope entry reserves the
captured receiver cell in its dead zone, so a superclass cannot read it via an
arrow before returning. The synthetic declaration is never executed. -/
def derivedScope (before : List Stmt) (args : SuperCall) (body : Func) (captured : Bool) : Func :=
  -- super arguments share the constructor activation with both statement lists.
  let implicitUses := [newTargetName, "arguments"].filter (freeSuperArgs args).contains
  let statements := before ++ body.body ++ implicitUses.map (fun name => .expr (.var name))
  let statements :=
    if captured then .decl .let_ derivedReceiverName .undef :: statements else statements
  match body with
  | .withRest name _ _ fixed rest _ _ => .withRest name .classCtor false fixed rest statements
  | _ => .mk body.display .classCtor false body.params statements

/-- Build the class after evaluating and checking its heritage. -/
def finishDerived
    (runMembers : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
    (parents : Addr × Option Addr) (ctor : Option (List Stmt × SuperCall × Func) := none)
    (initStatic : Addr → List (Bool × PropertyKey) → M W Unit := fun _ _ => pure ()) : M W Val := do
  let proto ← alloc { proto := parents.2, props := [] }
  let ctorEnv := { env with home := some proto }
  let (code, arity) := derivedCtorCode ctorEnv ctor []
  let c ←
    alloc
        { proto := some parents.1, code := some code,
          props :=
            [("length", .data (.num (Float.ofNat arity)) false false true),
              ("name", name.property),
              ("prototype", .data (.obj proto) false false false)] }
  initializeObj proto fun o => { o with props := [("constructor", .data (.obj c) true false true)] }
  let keys ← runMembers env proto c members
  let fields :=
    (keys.zip (fieldInits members)).filterMap fun ((static, k), init) =>
      if static then none else some (k, init)
  (if fields.isEmpty then pure ()
      else modifyObj c fun o => { o with code := some (derivedCtorCode ctorEnv ctor fields).1 }) >>=
      fun _ => do
      initSelf env self name.spelling (.obj c)
      initStatic c keys
      pure (.obj c)

/-- Check and invoke the superclass selected before evaluating the super arguments.
The caller retains the original new target through every superclass dispatch. -/
def constructParent (construct : Val → List Val → M W Val) (parent : Option Addr)
    (args : List Val) : M W Val := do
  match parent with
  | none =>
    throwErr .type "superclass is not a constructor"
  | some parent =>
    if ← isConstructor (.obj parent) then
      construct (.obj parent) args
    else
      throwErr .type "superclass is not a constructor"

/-- Initialize derived fields on the superclass's result, which may be a replacement object. -/
def initDerivedFields (runFields : Env → Addr → List (PropertyKey × Expr) → M W Unit) (closed : Env)
    (receiver : Val) (fields : List (PropertyKey × Expr)) : M W Unit :=
  if fields.isEmpty then pure ()
  else
    match receiver with
    | .obj a => runFields { closed with this := receiver } a fields
    | _ => unknown "derived fields require a modeled superclass result object"

/-- A newly entered strict constructor has a fresh unmapped arguments object with dense own
indices, length and the intrinsic array-values iterator. Only its iterator's next method is
a mutable external lookup. Leave a changed descriptor to general iterator semantics. -/
def forwardFreshArguments (args : List Val) : M W (List Val) := do
  match (← getNonProxyObj arrayIteratorProto).props.lookup (.str "next") with
  | some (.data (.obj address) ..) =>
    if address == arrayIteratorNextAddr then pure args
    else unknown "arguments spread uses a modified array iterator"
  | _ =>
    unknown "arguments spread uses a modified array iterator"

def evalSuperArguments (evalArgs : List Expr → M W (List Val)) (env : Env) (received : List Val) :
    SuperCall → M W (List Val)
  | .forward => forwardFreshArguments received
  | .explicit args => evalArgs args
  | .conditional choice yes no => do
    match ← readVar env choice with
    | .bool true =>
      evalArgs yes
    | .bool false =>
      evalArgs no
    | _ =>
      unknown "invalid conditional super choice"

/-- Start at the home object's current prototype. Any accessor uses the receiver retained by the reference. -/
def getSuperProp (call : Call W) (home : Option Addr) (receiver key : Val) : M W Val := do
  let some home := home | unknown "super property requires a home object"
  let key ← toKey key
  let obj ← getNonProxyObj home
  match obj.proto with
  | some parent =>
    getFrom call parent receiver key
  | none =>
    throwErr .type "cannot read properties of null super base"

/-- Pair each field with its evaluated key. Blocks and fields share one source-order
sequence. A block runs as a private arrow to give it its own var scope and inherit
the class receiver and home object. No field key is consumed for a block. -/
def staticInitializers :
    List ClassMember → List (Bool × PropertyKey) → List (Option PropertyKey × Expr)
  | [], _ => []
  | .field static _ init :: ms, (_, key) :: ks =>
    (if static then [(some key, init)] else []) ++ staticInitializers ms ks
  | .field .. :: ms, [] => staticInitializers ms []
  | .staticBlock body :: ms, keys => (none, .call (.func body) []) :: staticInitializers ms keys
  | _ :: ms, keys => staticInitializers ms keys

def evalStaticInitializers (eval : Expr → M W Val) (target : Addr) :
    List (Option PropertyKey × Expr) → M W Unit
  | [] => pure ()
  | (key, init) :: rest =>
    eval init >>= fun value =>
      (match key with
        | some key => createData target key value
        | none => pure ()) >>=
        fun _ => evalStaticInitializers eval target rest

/-- Each element takes at most one step. Once the iterator is done, later
elements receive undefined and a binding throw cannot close it. -/
def bindArrayElements (call : Call W) (bindField : BindingPattern → Val → M W Unit) :
    List (Option BindingPattern) → Option IteratorCursor → M W (Option IteratorCursor)
  | [], cursor => pure cursor
  | pattern :: rest, cursor => do
    let result ← cursor.elim (pure none) (fun cursor => iteratorStep call cursor pattern.isSome)
    let value := (result.map Prod.fst).getD .undef
    let next := result.map Prod.snd
    let bound ← attempt (pattern.elim (pure ()) (fun p => bindField p value))
    match bound with
    | .ok _ =>
      bindArrayElements call bindField rest next
    | .error e =>
      match next with
      | none =>
        throwVal e
      | some cursor =>
        iteratorClose call cursor (.error e)

def bindArrayPattern (call : Call W) (fuel : Nat) (bindField : BindingPattern → Val → M W Unit)
    (elements : List (Option BindingPattern)) (rest : Option BindingPattern) (value : Val) :
    M W Unit := do
  let cursor ← getIterator call value
  let next ← bindArrayElements call bindField elements (some cursor)
  match rest with
  | none =>
    match next with
    | none =>
      pure ()
    | some cursor =>
      iteratorClose call cursor (.ok ())
  | some p =>
    let values ← next.elim (pure []) (collectIterator call fuel)
    bindField p (.obj (← alloc (arrayObject values)))

/-- A failed iterator step propagates directly. A break, return, or throw from
the loop body or its binding closes the iterator. -/
def loopIterator (call : Call W) (iteration : Val → M W Flow) : Nat → IteratorCursor → M W Flow
  | 0, _ => outOfFuel
  | n + 1, cursor => do
    let some (value, next) ← iteratorStep call cursor | pure .normal
    match ← attempt (iteration value) with
    | .ok .normal | .ok .cont =>
      loopIterator call iteration n next
    | .ok .brk =>
      iteratorClose call next (.ok .normal)
    | .ok (.ret v) =>
      iteratorClose call next (.ok (.ret v))
    | .ok (.breakTo label) =>
      iteratorClose call next (.ok (.breakTo label))
    | .ok (.continueTo label) =>
      iteratorClose call next (.ok (.continueTo label))
    | .error e =>
      iteratorClose call next (.error e)

/-- The opaque code whose parts are the functions the world makes while it runs a host call (`Told.host`). The world
tells them apart from the program's opaque code of the same number by the parts it chooses, or by the callee. -/
def hostCode : Nat := 0

/-- A call of a host value: the world's step for a call `hostCall` answers, else a conversation in which the world is
handed the receiver and the arguments. -/
abbrev hostInvoke {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (opaqueBody : Nat → List (Option Addr) → Told → m Val) (name : String) (this : Val) (args : List Val) : m Val :=
  if name == Object.getOwnPropertyDescriptorsHandle then
    sync (getOwnPropertyDescriptors (args.headD .undef))
  else if name == Object.hasOwnHandle then
    sync (objectHasOwn (args.headD .undef) (args[1]?.getD .undef))
  else if let some op := CollectionCall.local? name this args then
    sync (op.run this args)
  else do
    let state ← sync getState
    if state.programGenerator this && IntrinsicName.resumesGenerator name then
      sync (unknown "resuming a generator requires suspension semantics")
    else if hostAnswers state name this args then sync (hostCall name this args)
    else
      opaqueBody hostCode [] (.host name (← sync (toW this)) (← sync (args.mapM toW)) false)

/-- An explicit Error realm exposes its intrinsic constructor as a heap object.
Preserve that exact identity on the return trip to native construction; an
arbitrary handed object cannot be distinguished from it by handle number. -/
def hostNewTarget (snapshot : Option ErrorRealmSnapshot) (name : String) (target : Val) : Val :=
  if snapshot.isSome &&
      ((name == Error.identity && target == .obj (snapshotConstructor snapshot chromiumErrorConstructor)) ||
       NativeErrorKind.all.any (fun k => name == k.identity &&
        target == .obj (snapshotConstructor snapshot (nativeErrorConstructor k)))) then
    .host name
  else target

/-- `new` of the host value `name`: a conversation in which the world is handed the new target as `this`, and the
arguments. -/
abbrev hostNew (opaqueBody : Nat → List (Option Addr) → Told → M W Val) (name : String) (newTarget : Val)
    (args : List Val) : M W Val := do
  hostConstructed name (← opaqueBody hostCode [] (.host name
    (← toW (hostNewTarget W.errorRealm name newTarget)) (← args.mapM toW) true))

/-- The dispatch table for a resolved call. Capability checks, object lookup
and host conversions are the same in each observation of the evaluator.
The callbacks supply execution at the caller's already decremented fuel. -/
def dispatchCallWithDeferred {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (localBody : Func → Env → Val → List Val → m Val)
    (deferred : Func → Env → Val → List Val → String → m Val)
    (opaqueBody : Nat → List (Option Addr) → Told → m Val) (callee this : Val) (args : List Val) :
    m Val := do
  let callee ← sync (proxyCallTarget callee)
  match callee with
  | .obj a => do
    match (← sync (getNonProxyObj a)).code with
    | some .derived | some (.derivedFields ..) | some (.derivedBody ..) =>
      sync (throwErr .type "class constructor cannot be invoked without 'new'")
    | some (.closure f closed _) =>
      if f.kind == .classCtor then
        sync (throwErr .type "class constructor cannot be invoked without 'new'")
      else
        match f.opaqueBody with
        | some (_, _, _, .refused reason) =>
          deferred f closed this args reason
        | some (_, _, _, .suspended) =>
          sync (startGenerator a this args)
        | some (code, part, free, .world) =>
          opaqueBody code (free.map (closed.vars.lookup ·))
              (.run code part (← sync (toW callee))
                (← sync (toW (if f.kind.isArrow then closed.this else this)))
                (← sync (args.mapM toW)) false)
        | none =>
          localBody f closed this args
    | some (.host name) =>
      hostInvoke sync opaqueBody name this args
    | some (.opaque code part cells _) =>
      opaqueBody code cells
          (.run code part (← sync (toW callee)) (← sync (toW this)) (← sync (args.mapM toW)) false)
    | some (.awaitResume ..) | some (.awaitContinuation ..) =>
      sync (unknown "resuming an async function runs only as a job")
    | none =>
      sync (throwErr .type "not a function")
  | .host name => hostInvoke sync opaqueBody name this args
  | _ => sync (throwErr .type "not a function")

/-- The ordinary evaluator keeps the existing refusal for deferred closures. -/
abbrev dispatchCall {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (localBody : Func → Env → Val → List Val → m Val)
    (opaqueBody : Nat → List (Option Addr) → Told → m Val) (callee this : Val) (args : List Val) :
    m Val :=
  dispatchCallWithDeferred sync localBody
    (fun f _ _ _ reason => sync (unknown s!"deferred function {f.name}: {reason}")) opaqueBody
    callee this args

/-- The synchronous entry actions hand their resulting effect to the body;
its completion returns to the caller without projecting the effect. -/
abbrev ordinaryCallBody {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (body : Env → List Stmt → m Flow) (f : Func) (closed : Env) (this : Val) (args : List Val) :
    m Val := do
  let env ← sync (enterFunction f closed this args)
  sync (Flow.functionResult (← body env f.body))

/-- Only normal statement completion advances to the remaining statements. -/
abbrev continueBody {m : Type → Type} [Monad m] (first rest : m Flow) : m Flow := do
  match ← first with
  | .normal =>
    rest
  | jump =>
    pure jump

/-- A cleanup sees the effects left by the body, and its own jump wins. -/
abbrev finishFinally {m : Type → Type} [Monad m] (cleanup : m Flow) (throw : Val → m Flow)
    (body : Except Val Flow) : m Flow := do
  match ← cleanup with
  | .normal =>
    match body with
    | .ok flow =>
      pure flow
    | .error reason =>
      throw reason
  | jump =>
    pure jump

/-- One modeled conversation step. A language exception is reported to the
world; a model refusal or exhausted fuel is handled by the effect itself. -/
abbrev conversationStep {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (attemptRequest : m Told → m (Except Val Told)) (request : Request → m Told)
    (next : Told → m Val) (told : Told) : m Val := do
  match ← sync (talk told) with
  | .done v =>
    sync (fromW v)
  | .throw v =>
    do
      sync (throwVal (← sync (fromW v)))
  | .unknown why =>
    sync (worldUnknown why)
  | req =>
    let answer ← attemptRequest (request req)
    next (← sync (toldOf answer))

/-- The first `await` statement of `stmts` (`Prim.await`): the statements before it, its target, the name holding
the awaited value, and the statements after it. -/
def splitAwait : List Stmt → Option (List Stmt × AwaitTarget × Name × List Stmt)
  | [] => none
  | .expr (.prim (.await target) [.var x]) :: rest => some ([], target, x, rest)
  | stmt :: rest => (splitAwait rest).map fun (before, target, x, after) => (stmt :: before, target, x, after)

/-- `promise` is an intrinsic Promise whose `constructor` lookup reaches the intrinsic `Promise` (§ 27.2.4.7.1
PromiseResolve's `SameValue(xConstructor, C)` check). -/
def standardPromise (o proto : Obj) : Bool :=
  o.promise.isSome && o.proto == some promiseProto && (o.props.lookup (.str "constructor")).isNone &&
    match proto.props.lookup (.str "constructor") with
    | some (.data (.host name) ..) => name == Promise.identity
    | _ => false

/-- PromiseResolve(%Promise%, value) (ECMA-262 § 27.2.4.7.1) for an `await`. A primitive gets a new fulfilled
promise. An intrinsic promise whose `constructor` is %Promise%, read as a data property of
%Promise.prototype%, is itself. Any other object would read `then` and may queue a job, so the model stops. -/
def awaitedPromise (value : Val) : M W Addr := do
  match value with
  | .obj a =>
    if standardPromise (← getNonProxyObj a) (← getNonProxyObj promiseProto) then pure a
    else unknown "await of an object other than an intrinsic Promise requires thenable semantics"
  | .host _ | .error .. => unknown "await of an opaque value requires thenable semantics"
  | _ => alloc { proto := some promiseProto, props := [], kind := .promise (.fulfilled value) }

/-- A handler that resumes `rest` in `env` once the awaited promise settles. -/
def awaitHandler (rest : List Stmt) (env : Env) (target : AwaitTarget) (promise : Addr) (rejected : Bool) : Obj :=
  { proto := some functionProto, props := [], code := some (.awaitResume rest env target promise rejected) }

/-- Await (§ 27.7.5.3) at the top level of an async function body: the awaited promise gets two handlers, which
resume `rest` in `env` once a job runs them. -/
def awaitValue (promise : Addr) (env : Env) (target : AwaitTarget) (rest : List Stmt) (value : Val) : M W Unit := do
  let awaited ← awaitedPromise value
  let onFulfilled ← alloc (awaitHandler rest env target promise false)
  let onRejected ← alloc (awaitHandler rest env target promise true)
  performPromiseThen awaited
    { capability := none, onFulfilled := some (.obj onFulfilled), onRejected := some (.obj onRejected) }

/-- Run an async function's body, whose promise is `promise`, up to its first `await` statement. `none`: it
suspended there. -/
def runAsyncBody (body : Env → List Stmt → M W Flow) (promise : Addr) (env : Env) (stmts : List Stmt) :
    M W (Option Val) :=
  match splitAwait stmts with
  | none => do pure (some (← Flow.functionResult (← body env stmts)))
  | some (before, target, operand, rest) => do
    match ← body env before with
    | .normal =>
      awaitValue promise env target rest (← readVar env operand)
      pure none
    | flow => pure (some (← Flow.functionResult flow))

/-- Enter and run a local closure. An async body runs to its first `await`; its completion settles the Promise
using the synchronous prefix rules. A deferred body never reaches here. -/
def runLocalCall (body : Env → List Stmt → M W Flow) (f : Func) (closed : Env) (this : Val)
    (args : List Val) : M W Val :=
  if f.kind.isAsync then
    AsyncPrefix.invokeBody promiseProto fun promise => do
      runAsyncBody body promise (← enterFunction f closed this args) f.body
  else ordinaryCallBody (m := M W) (fun run => run) body f closed this args

/-- Class construction after the inner lexical name has been allocated. -/
@[inline] abbrev buildBaseClass (eval : Env → Expr → M W Val)
    (install : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) : M W Val := do
  let proto ← alloc { proto := some objectProto, props := [] }
  let closed := { env with home := some proto }.capture (ctor.free ++ freeMembers members)
  let c ←
    alloc
        { proto := some functionProto, code := some (.closure ctor closed []),
          props :=
            [("length", .data (.num (Float.ofNat ctor.length)) false false true),
              ("name", name.property),
              ("prototype", .data (.obj proto) false false false)] }
  initializeObj proto fun o => { o with props := [("constructor", .data (.obj c) true false true)] }
  -- methods and accessors in order; then the class has its name; then the static fields in order
  let keys ← install env proto c members
  let fields := keys.zip (fieldInits members)
  let perInstance :=
    fields.filterMap fun ((static, k), init) => if static then none else some (k, init)
  modifyObj c fun o => { o with code := some (.closure ctor closed perInstance) }
  initSelf env self name.spelling (.obj c)
  evalStaticInitializers
      (eval
        { env with
          this := .obj c, home := some c })
      c (staticInitializers members keys)
  pure (.obj c)


/-- A property step gets the value of the reference and retains its base for EvaluateCall.
A call produces a value with no receiver. After a nullish guard, the next parenthesis
boundary resumes evaluation with the value undefined and no receiver. -/
def evalChain (eval : Expr → M W Val) (args : List Expr → M W (List Val)) (call : Call W) :
    List (ChainStep Expr) → Val → Val → Bool → M W Val
  | [], value, _, _ => pure value
  | .boundary :: tail, value, receiver, _ => evalChain eval args call tail value receiver false
  | _ :: tail, value, receiver, true => evalChain eval args call tail value receiver true
  | .guard :: tail, value, receiver, false => do
    if ← lift (shortCircuits .nullish value W.hostObject) then
      evalChain eval args call tail value receiver false
    else
      evalChain eval args call tail .undef .undef true
  | .get key :: tail, value, _, false => do
    let property ← getProp call value (← eval key)
    evalChain eval args call tail property value false
  | .call argv :: tail, value, receiver, false => do
    let result ← call value receiver (← args argv)
    evalChain eval args call tail result .undef false

mutual
def evalExpr : Nat → Env → Expr → M W Val
  | 0, _, _ => outOfFuel
  | n + 1, env, e =>
    match e with
    | .undef => pure .undef
    | .null => pure .null
    | .bool b => pure (.bool b)
    | .num x => pure (.num x)
    | .str s => pure (.str s)
    | .regexp data => .obj <$> alloc (regexpObject data)
    | .var x => readVar env x
    | .host name => pure (.host name)
    | .this => pure env.this
    | .func f => makeFunc env f
    | .obj props => do
      let a ← alloc { proto := some objectProto, props := [] }
      evalProps n env a props
      pure (.obj a)
    | .arr elems => do
      let vs ← evalArgs n env elems
      let a ← alloc (arrayObject vs)
      pure (.obj a)
    | .spreadArg _ => unknown "spread outside an element or argument list"
    | .cls name self ctor members => do
      let env ← selfScope env self name.spelling
      buildBaseClass (evalExpr n) (evalMembers n) env name self ctor members
    | .derived name self parent members ctor => do
      let env ← selfScope env self name.spelling
      let base ← evalExpr n env parent
      let parents ← classParents (callFn n) base
      finishDerived (evalMembers n) env name self members parents ctor fun c keys =>
          evalStaticInitializers
            (evalExpr n
              { env with
                this := .obj c, home := some c })
            c (staticInitializers members keys)
    | .get o k => readProperty (getProp (callFn n)) (evalExpr n env o) (evalExpr n env k)
    | .getSuper k => do
      getSuperProp (callFn n) env.home env.this (← evalExpr n env k)
    | .chain base steps superReceiver => do
      let value ← evalExpr n env base
      evalChain (evalExpr n env) (evalArgs n env) (callFn n) steps value
        (if superReceiver then env.this else .undef) false
    | .hasProp k o => do
      let key ← evalExpr n env k
      let base ← evalExpr n env o
      hasProp key base
    | .delete o k => do
      let base ← evalExpr n env o
      let key ← evalExpr n env k
      deleteProp base key
    | .assign t rhs => do
      let r ← evalTarget n env t
      let v ← evalExpr n env rhs
      -- A property reference carries its raw key. PutValue checks the base and
      -- converts the key after the RHS has finished.
      putRef (callFn n) env r v
      pure v
    | .assignOp t op rhs => do
      let r ← evalTarget n env t
      let old ← getRef (callFn n) env r
      let v ← applyBinary (callFn n) op old (← evalExpr n env rhs)
      putRef (callFn n) env r v
      pure v
    | .assignLogical t op rhs => do
      let r ← evalTarget n env t
      let old ← getRef (callFn n) env r
      if ← lift (shortCircuits op old W.hostObject) then
        pure old
      else
        let v ← evalExpr n env rhs
        putRef (callFn n) env r v
        pure v
    | .update t inc pre => do
      let r ← evalTarget n env t
      match ← getRef (callFn n) env r with
      | .bigint old =>
        let new := if inc then old + 1 else old - 1
        putRef (callFn n) env r (.bigint new)
        pure (.bigint (if pre then new else old))
      | value =>
        let old ← lift (toNumber value)
        let new := if inc then old + 1.0 else old - 1.0
        putRef (callFn n) env r (.num new)
        pure (.num (if pre then new else old))
    | .call f args => directExprCall (callFn n) (evalExpr n env f) (evalArgs n env args)
    | .callMethod o k args => do
      let base ← evalExpr n env o
      let key ← evalExpr n env k
      let callee ← getProp (callFn n) base key
      callFn n callee base (← evalArgs n env args)
    | .callSuper k args => do
      let callee ← getSuperProp (callFn n) env.home env.this (← evalExpr n env k)
      callFn n callee env.this (← evalArgs n env args)
    | .new f args => do
      let callee ← evalExpr n env f
      constructTarget n callee callee (← evalArgs n env args)
    | .prim p args => do
      prim (callFn n) p (← evalArgs n env args)
    | .unary .typeof (.var x) =>
      -- `typeof` of a name that does not resolve is "undefined"; in the dead zone it throws like any read
      if (env.vars.lookup x).isNone then pure (.str "undefined")
      else do
        let v ← readVar env x
        lift (unop (← getState) .typeof v)
    | .unary op a => do
      let v ← evalExpr n env a
      lift (unop (← getState) op v)
    | .binary op a b => do
      let x ← evalExpr n env a
      applyBinary (callFn n) op x (← evalExpr n env b)
    | .logical op a b => do
      let x ← evalExpr n env a
      if ← lift (shortCircuits op x W.hostObject) then
        pure x
      else
        evalExpr n env b
    | .cond c t e => do
      if ← lift (toBoolean (← evalExpr n env c) W.hostObject) then
        evalExpr n env t
      else
        evalExpr n env e
    | .seq a b => do
      let _ ← evalExpr n env a
      evalExpr n env b
def evalArgs : Nat → Env → List Expr → M W (List Val)
  | 0, _, _ => outOfFuel
  | _ + 1, _, [] => pure []
  | n + 1, env, e :: es => do
    let (spread, operand) := e.argument
    let v ← evalExpr n env operand
    let values ←
      if spread then
        iteratorValues n (callFn n) v
      else
        pure [v]
    return values ++ (← evalArgs n env es)
def evalTarget : Nat → Env → Target → M W Ref
  | 0, _, _ => outOfFuel
  | _ + 1, _, .var x => pure (.name x)
  | _ + 1, _, .frozen x => pure (.frozen x)
  | n + 1, env, .member o k => do
    let base ← evalExpr n env o
    pure (.prop base (← evalExpr n env k))
  | n + 1, env, .superMember k => do
    -- MakeSuperPropertyReference reads the home object's prototype after the key expression
    -- and before the right-hand side. PutValue converts the key.
    let key ← evalExpr n env k
    let some home := env.home | unknown "super property requires a home object"
    pure (.superProp home (← getNonProxyObj home).proto env.this key)
/-- The properties of an object literal, in order, on the new object at `a`. -/
def evalProps : Nat → Env → Addr → List PropDef → M W Unit
  | 0, _, _, _ => outOfFuel
  | _ + 1, _, _, [] => pure ()
  | n + 1, env, a, p :: ps => do
    match p with
    | .init k v =>
      let key ← toKey (← evalExpr n env k)
      createData a key (← evalExpr n env v)
    | .method k f =>
      let key ← toKey (← evalExpr n env k)
      createData a key (← makeClassMethod env a key "" f)
    | .getter k f =>
      let key ← toKey (← evalExpr n env k)
      defineOwn a key
          { get := some (← makeClassMethod env a key "get " f), enumerable := some true,
            configurable := some true }
    | .setter k f =>
      let key ← toKey (← evalExpr n env k)
      defineOwn a key
          { set := some (← makeClassMethod env a key "set " f), enumerable := some true,
            configurable := some true }
    | .spread source excluded =>
      copySpread (callFn n) a excluded (← evalExpr n env source)
    | .proto v =>
      match ← evalExpr n env v with
      | .obj parent =>
        initializeObj a fun o => { o with proto := some parent }
      | .null =>
        initializeObj a fun o => { o with proto := none }
      | .host name =>
        unknown s!"host value {name} is inspected"
      | _ =>
        pure ()
    evalProps n env a ps
/-- The members of a class body: methods and accessors are defined now. Of each field, in order, its key is returned
and whether it is static; its initializer is in the text (`fieldInits`). -/
def evalMembers : Nat → Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey))
  | 0, _, _, _, _ => outOfFuel
  | _ + 1, _, _, _, [] => pure []
  | n + 1, env, proto, c, m :: ms => do
    let home (static : Bool) : Addr := if static then c else proto
    let field ←
      match m with
      | .method static k f =>
        do
          let key ← toKey (← evalExpr n env k)
          defineOwn (home static) key
              { value := some (← makeClassMethod env (home static) key "" f), writable := some true,
                enumerable := some false, configurable := some true }
          pure none
      | .getter static k f =>
        do
          let key ← toKey (← evalExpr n env k)
          defineOwn (home static) key
              { get := some (← makeClassMethod env (home static) key "get " f),
                enumerable := some false, configurable := some true }
          pure none
      | .setter static k f =>
        do
          let key ← toKey (← evalExpr n env k)
          defineOwn (home static) key
              { set := some (← makeClassMethod env (home static) key "set " f),
                enumerable := some false, configurable := some true }
          pure none
      | .field static k _ =>
        do
          pure (some (static, ← toKey (← evalExpr n env k)))
      | .staticBlock _ =>
        pure none
    pure (field.toList ++ (← evalMembers n env proto c ms))
/-- Fields, in order, on the object at `a`: each initializer runs in `env`, whose `this` is that object. -/
def evalFields : Nat → Env → Addr → List (PropertyKey × Expr) → M W Unit
  | 0, _, _, _ => outOfFuel
  | _ + 1, _, _, [] => pure ()
  | n + 1, env, a, (k, init) :: rest => do
    let value ← evalExpr n env init
    unless init.installsPrivate do
      createData a k value
    evalFields n env a rest
def callFn : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, .host IntrinsicName.reflectSet, _, args =>
    reflectedSetWith (fun run => run) (callFn n) args
  | n + 1, .host IntrinsicName.reflectGet, _, args =>
    reflectedGetWith (fun run => run) (callFn n) args
  -- Descriptor operations consume PropertyKeys inside the engine. Keep
  -- symbols intact and let descriptor getters use the smaller call fuel.
  | n + 1, .host Object.definePropertyHandle, _, args =>
    prim (callFn n) .defineProperty args
  | n + 1, .host IntrinsicName.objectGetOwnPropertyDescriptor, _, args =>
    prim (callFn n) .getOwnPropertyDescriptor args
  | n + 1, .host Object.definePropertiesHandle, _, args =>
    prim (callFn n) .defineProperties args
  | n + 1, .host name, this, args =>
    withArgumentsTag (callFn n) (.host name) this <|
      withKeyReflection (callFn n) (.host name) (args.headD .undef)
        (dispatchCall (fun run => run) (runLocalCall (execStmts n)) (converse n) (.host name) this args)
  | n + 1, callee, this, args =>
    dispatchCall (fun run => run) (runLocalCall (execStmts n)) (converse n) callee this args

/-- Select the prototype for a base-constructor receiver using
[`GetPrototypeFromConstructor`](https://tc39.es/ecma262/#sec-getprototypefromconstructor):
read the new target's `prototype`, use it when it is an object, and otherwise
use the realm's `%Object.prototype%`.

CoreJS stores a modeled object's prototype as an `Addr`. A host identity has
no corresponding address or modeled prototype chain, so it is not safe to
take the primitive fallback for one: for example, `F.prototype = Array`
makes instances inherit from the host `Array` constructor. We stop when the
property is an opaque host or engine-error value. The remaining `Val` cases
are known non-objects and therefore take `%Object.prototype%`. The property
read remains the ordinary `getProp`, so getters and prototype lookup keep
their observable effects; this helper only classifies the observed value. -/
def constructorProto : Val → M W Addr
  | .obj p => pure p
  | .host name => unknown s!"opaque constructor prototype {name} is inspected"
  | .error _ _ => unknown "engine error is an opaque constructor prototype"
  | _ => pure objectProto

/-- Allocate the `this` value for an ordinary base constructor after
`GetPrototypeFromConstructor` has selected its parent. -/
def constructorReceiver (prototype : Val) : M W Addr := do
  let parent ← constructorProto prototype
  alloc { proto := some parent, props := [] }

/-- Apply the ordinary base-constructor return rule from the ECMAScript
function [`[[Construct]]`](https://tc39.es/ecma262/#sec-ecmascript-function-objects-construct-argumentslist-newtarget)
algorithm: an object completion replaces the allocated receiver; a primitive
completion returns that receiver. CoreJS's `.error` is its object-like modeled
error completion and is preserved, matching the closure path. A host identity
is also an object when `World.hostObject` classifies it. Without that
observation its type is unresolved, so CoreJS stops instead of treating it as
a primitive and silently substituting `this`. -/
def baseConstructorResult (receiver result : Val) : M W Val :=
  match result with
  | .obj _ | .error .. => pure result
  | .host name =>
    if (W.hostObject name).isSome then pure result
    else unknown s!"host value {name} is inspected"
  | _ => pure receiver

/-- Default derived constructors preserve the original new target through the superclass chain. -/
def constructTarget : Nat → Val → Val → List Val → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, newTarget, callee, args =>
    match callee with
    | .obj a => do
      match (← getNonProxyObj a).code with
      | some .derived =>
        constructParent (constructTarget n newTarget) (← getNonProxyObj a).proto args
      | some (.derivedFields closed fields) =>
        do
          let receiver ← constructParent (constructTarget n newTarget) (← getNonProxyObj a).proto args
          initDerivedFields (evalFields n) closed receiver fields
          pure receiver
      | some (.derivedBody before superArgs body closed fields) =>
        do
          let captured := capturesDerivedReceiver before superArgs
          let env ←
            enterFunction (derivedScope before superArgs body captured) closed .undef args newTarget
          match ← execStmts n env before with
          | .normal =>
            do
              let parent := (← getNonProxyObj a).proto
              let argv ← evalSuperArguments (evalArgs n env) env args superArgs
              -- ECMA-262 selects the superclass before evaluating arguments. V8 can select it after.
              if (← getNonProxyObj a).proto != parent then
                unknown "superclass changed while evaluating super arguments"
              else
                do
                  let receiver ← constructParent (constructTarget n newTarget) parent argv
                  initCapturedReceiver env receiver captured
                  initDerivedFields (evalFields n) closed receiver fields
                  match ← execStmts n { env with this := receiver } body.body with
                  | .ret (.obj r) =>
                    pure (.obj r)
                  | .ret (.error k msg) =>
                    pure (.error k msg)
                  | .ret (.host name) =>
                    unknown s!"host value {name} is inspected"
                  | .ret .undef | .normal =>
                    pure receiver
                  | .ret _ =>
                    throwErr .type "derived constructor returned a non-object"
                  | _ =>
                    unknown "invalid derived constructor control flow"
          | _ =>
            unknown "invalid derived constructor control flow before super"
      | some (.closure f closed fields) =>
        if f.kind != .normal && f.kind != .classCtor then
          throwErr .type "not a constructor"
        else
          do
            let proto ← getProp (callFn n) newTarget (.str "prototype")
            let this ← constructorReceiver proto
            evalFields n { closed with this := .obj this } this fields
            let result ←
              match f.opaqueBody with
              | some (_, _, _, .refused reason) =>
                unknown s!"deferred function {f.name}: {reason}"
              | some (_, _, _, .suspended) =>
                unknown "model: a generator is not a constructor"
              | some (code, part, free, .world) =>
                converse n code (free.map (closed.vars.lookup ·))
                    (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
              | none =>
                let env ← enterFunction f closed (.obj this) args newTarget
                match ← execStmts n env f.body with
                | .ret value =>
                  pure value
                | _ =>
                  pure .undef
            baseConstructorResult (.obj this) result
      | some (.opaque _ _ _ false) =>
        throwErr .type "not a constructor"
      | some (.opaque code part cells true) =>
        do
          let proto ← getProp (callFn n) newTarget (.str "prototype")
          let this ← constructorReceiver proto
          let result ←
            converse n code cells
              (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
          baseConstructorResult (.obj this) result
      | some (.host name) =>
        hostNew (converse n) name newTarget args
      | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
        throwErr .type "not a constructor"
    | .host name => constructHost (hostNew (converse n) name newTarget args) name newTarget args
    | _ => throwErr .type "not a constructor"
def bindPattern : Nat → Env → DeclKind → BindingPattern → Val → M W Unit
  | 0, _, _, _, _ => outOfFuel
  | _ + 1, env, kind, .name x, value =>
    if kind == .var then writeVar env x value else initVar env x value
  | n + 1, env, kind, .object props, value =>
    -- RequireObjectCoercible runs before even the first computed key, including
    -- when the pattern has no properties.
    match value with
    | .undef | .null => throwErr .type "cannot destructure undefined or null"
    | _ =>
      props.forM fun (key, field) => do
        let key ← evalExpr n env key
        let v ← getProp (callFn n) value key
        bindPattern n env kind field v
  | n + 1, env, kind, .array elements rest, value =>
    bindArrayPattern (callFn n) n (bindPattern n env kind) elements rest value
  | n + 1, env, kind, .defaultValue target init, value => do
    let v ←
      if let .undef := value then
        evalExpr n env init
      else
        pure value
    bindPattern n env kind target v
def execStmt : Nat → Env → Stmt → M W Flow
  | 0, _, _ => outOfFuel
  | n + 1, env, s =>
    match s with
    | .expr e => do
      let _ ← evalExpr n env e
      pure .normal
    | .decl .var x e => do
      writeVar env x (← evalExpr n env e)
      pure .normal
    | .decl _ x e => do
      initVar env x (← evalExpr n env e)
      pure .normal
    | .bind kind pattern e => do
      bindPattern n env kind pattern (← evalExpr n env e)
      pure .normal
    | .varDecl _ | .funDecl _ => pure .normal
    | .ret e => .ret <$> evalExpr n env e
    | .ite c t e => do
      if ← lift (toBoolean (← evalExpr n env c) W.hostObject) then
        execStmt n env t
      else
        execStmt n env e
    | .block ss => do
      execStmts n (← enterBlock env ss) ss
    | .loop init test update body postTest => do
      let env ← enterBlock env init
      let _ ← execStmts n env init
      let fresh := (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none
      loop n (← copyBindings env fresh) fresh test update body postTest
    | .breakScope body => do
      match ← execStmt n env body with
      | .brk =>
        pure .normal
      | result =>
        pure result
    | .forOf kind pattern source body => do
      let declarations := [Stmt.bind kind pattern .undef]
      -- Lexical head names already shadow outer names while the iterable is evaluated.
      let sourceEnv ← enterBlock env declarations
      let cursor ← getIterator (callFn n) (← evalExpr n sourceEnv source)
      loopIterator (callFn n)
          (fun value => do
            let iterationEnv ← enterBlock env declarations
            bindPattern n iterationEnv kind pattern value
            execStmt n iterationEnv body)
          n cursor
    | .brk => pure .brk
    | .cont => pure .cont
    | .breakTo label => pure (.breakTo label)
    | .continueTo label => pure (.continueTo label)
    | .labelScope label body => do
      match ← execStmt n env body with
      | .breakTo target => if label == target then pure .normal else pure (.breakTo target)
      | result => pure result
    | .labelContinue label body => do
      match ← execStmt n env body with
      | .continueTo target => if label == target then pure .cont else pure (.continueTo target)
      | result => pure result
    | .throw e => do
      throwVal (← evalExpr n env e)
    | .tryCatch body param handler => fun s =>
      match execStmt n env body s with
      | .throw v s =>
        (do
            let env ←
              match param with
              | some x =>
                declare env [(x, { value := some v, mutable := true })]
              | none =>
                pure env
            execStmt n env handler)
          s
      | r => r
    | .tryFinally body finalizer => fun s =>
      -- the finalizer runs after a normal end, a jump or a throw; if it jumps or throws itself, that wins
      match execStmt n env body s with
      | .ok flow s => finishFinally (execStmt n env finalizer) throwVal (.ok flow) s
      | .throw v s => finishFinally (execStmt n env finalizer) throwVal (.error v) s
      | r => r
    | .opaque code decls funs free .world => do
      let _ ←
        converse n code (opaqueCells env decls funs free)
            (.run code 0 (.prim .undef) (← toW env.this) [] false)
      pure .normal
    | .opaque code decls funs free (.closures fns) => do
      initClosures code (opaqueCells env decls funs free) env decls fns (funs.length + 1)
      pure .normal
def execStmts : Nat → Env → List Stmt → M W Flow
  | 0, _, _ => outOfFuel
  | _ + 1, _, [] => pure .normal
  | n + 1, env, s :: ss => continueBody (execStmt n env s) (execStmts n env ss)
/-- A conversation with the world about the opaque code `code`, which was handed `cells`: each request of the world
is carried out with the smaller bound, until the world ends the code. -/
def converse : Nat → Nat → List (Option Addr) → Told → M W Val
  | 0, _, _, _ => outOfFuel
  | n + 1, code, cells, told =>
    conversationStep (fun run => run) attempt
      (perform (callFn n) (fun callee args => constructTarget n callee callee args) code cells)
      (converse n code cells) told
/-- Test the condition at its designated phase. At the other phase, proceed
without evaluating it or changing state. -/
def loopCondition (evaluate : Bool) (test : M W Val) : M W Bool :=
  if evaluate then test >>= fun v => lift (toBoolean v W.hostObject) else pure true
/-- A loop turn uses the same sub-fuel for its body and condition. A post-test
loop reaches its test only after a normal body or an unlabeled continue.
`fresh` holds the per-iteration `let` bindings of a `for` loop. -/
def loop : Nat → Env → List Name → Expr → Expr → Stmt → Bool → M W Flow
  | 0, _, _, _, _, _, _ => outOfFuel
  | n + 1, env, fresh, test, update, body, postTest => do
    if !(← loopCondition (!postTest) (evalExpr n env test)) then
      pure .normal
    else
      match ← execStmt n env body with
      | .brk =>
        pure .normal
      | .ret v =>
        pure (.ret v)
      | .breakTo target =>
        pure (.breakTo target)
      | .continueTo target =>
        pure (.continueTo target)
      | _ =>
        do
          if !(← loopCondition postTest (evalExpr n env test)) then
            return .normal
          let env ← copyBindings env fresh
          let _ ← evalExpr n env update
          loop n env fresh test update body postTest
end

/-! ## Stable interfaces for abrupt statement completion -/

/-- `tryCatch` is the evaluator bind of `attempt` and its thrown-value response.
Unknown, fuel, and sealed-write outcomes stay outside that reply. -/
theorem execStmt_tryCatch (n : Nat) (env : Env) (body : Stmt) (param : Option Name)
    (handler : Stmt) :
    execStmt (n + 1) env (.tryCatch body param handler) =
      ((attempt (execStmt n env body) : M W (Except Val Flow)) >>= (fun result =>
        match result with
        | .ok flow => pure flow
        | .error value => do
          let caught ←
            match param with
            | some name => declare env [(name, { value := some value, mutable := true })]
            | none => pure env
          execStmt n caught handler)) := by
  funext state
  cases h : execStmt n env body state <;> simp [execStmt, attempt, h, M.bind_apply]
  all_goals rfl

/-- `tryFinally` uses the same evaluator completion interface as other
abrupt-result handlers: a normal finalizer preserves the body's completion;
a jump or throw from it takes precedence. -/
theorem execStmt_tryFinally (n : Nat) (env : Env) (body finalizer : Stmt) :
    execStmt (n + 1) env (.tryFinally body finalizer) =
      (attempt (execStmt n env body) : M W (Except Val Flow)) >>=
        finishFinally (execStmt n env finalizer) (fun value => (throwVal value : M W Flow)) := by
  funext state
  cases h : execStmt n env body state <;>
    simp [execStmt, attempt, finishFinally, h, M.bind_apply]

/-- A conditional evaluates its test once. Both truthiness and the chosen branch see
the state left by the test. Any abrupt result of the test or branch propagates. -/
theorem evalExpr_cond (n : Nat) (env : Env) (test yes no : Expr) (s : State W) :
    evalExpr (n + 1) env (.cond test yes no) s =
      match evalExpr n env test s with
      | .ok v s' =>
        (do
            let b ← lift (toBoolean v W.hostObject)
            evalExpr n env (if b then yes else no))
          s'
      | .throw v s' => .throw v s'
      | .unknown why s' => .unknown why s'
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  rw [evalExpr]
  cases h : evalExpr n env test s with
  | ok v s' =>
    cases ht : toBoolean v W.hostObject with
    | ok b => cases b <;> simp [bind, h, ht, lift, pure]
    | error err => cases err <;> simp [bind, h, ht, lift, throwErr, throwVal, unknown]
  | _ => simp [bind, h]

/-- A skipped chain executes no keys or arguments up to its enclosing boundary. -/
theorem evalChain_skipped (eval : Expr → M W Val) (args : List Expr → M W (List Val)) (call : Call W)
    (steps : List (ChainStep Expr)) (unbroken : .boundary ∉ steps) :
    evalChain eval args call steps .undef .undef true = pure .undef := by
  induction steps with
  | nil => rfl
  | cons step tail ih =>
    cases step <;> simp_all [evalChain]

theorem evalExpr_chain_skip (n : Nat) (env : Env) (o : Expr) (tail : List (ChainStep Expr))
    {s post : State W} {base : Val} (receiver : evalExpr n env o s = .ok base post)
    (skips : shortCircuits .nullish base W.hostObject = .ok false) (unbroken : .boundary ∉ tail) :
    evalExpr (n + 1) env (.chain o (.guard :: tail)) s = .ok .undef post := by
  simp [evalExpr, evalChain, bind, pure, receiver, skips, lift, evalChain_skipped _ _ _ tail unbroken]

/-- A throwing getter retains its state and suppresses every continuation, including
those outside the guarded region. -/
theorem evalExpr_chain_get_throw (n : Nat) (env : Env) (o k : Expr) (tail : List (ChainStep Expr))
    {s ready keyed stopped : State W} {base key why : Val}
    (receiver : evalExpr n env o s = .ok base ready)
    (continues : shortCircuits .nullish base W.hostObject = .ok true)
    (evalKey : evalExpr n env k ready = .ok key keyed)
    (getter : getProp (callFn n) base key keyed = .throw why stopped) :
    evalExpr (n + 1) env (.chain o (.guard :: .get k :: tail)) s = .throw why stopped := by
  simp [evalExpr, evalChain, bind, pure, receiver, continues, lift, evalKey, getter]

def construct (n : Nat) (callee : Val) (args : List Val) : M W Val :=
  constructTarget n callee callee args

/-! ## Explicit global environment

These operations are deliberately independent of lowering and host profiles. A caller supplies a
complete ordinary global object and a declarative record; an exotic or partially known global object
cannot be represented by silently leaving properties out. -/

/-- Name resolution yields a reference, before evaluating an assignment's right-hand side. -/
inductive GlobalReference where
  | declarative (cell : Addr)
  | object (object : Addr)
  | unresolvable

/-- Lexical bindings passed in `env` shadow the global declarative and object records. -/
def resolveGlobal (env : Env) (global : GlobalEnv) (name : Name) : M W GlobalReference := do
  match env.vars.lookup name <|> global.declarative.lookup name with
  | some a =>
    pure (.declarative a)
  | none =>
    let _ ← getNonProxyObj global.object
    if (← lookupProp global.object (.str name)).isSome then
      pure (.object global.object)
    else
      pure .unresolvable

/-- Read a resolved reference. A deleted object binding becomes unresolvable. -/
def readGlobal (call : Call W) (name : Name) : GlobalReference → M W Val
  | .declarative a => readVar ⟨[(name, a)], .undef, none⟩ name
  | .object a => do
    if (← lookupProp a (.str name)).isNone then
      throwErr .reference s!"{name} is not defined"
    else
      getFrom call a (.obj a) (.str name)
  | .unresolvable => throwErr .reference s!"{name} is not defined"

/-- `typeof` suppresses only an unresolvable reference, not a TDZ or getter failure. -/
def typeofGlobal (call : Call W) (name : Name) (ref : GlobalReference) : M W Val := do
  match ref with
  | .unresolvable =>
    pure (.str "undefined")
  | _ =>
    let value ← readGlobal call name ref
    pure (.str (← lift (typeOf (← getState) value)))

/-- Strict assignment checks the binding again after evaluating the right-hand side. -/
def writeGlobal (call : Call W) (name : Name) (ref : GlobalReference) (v : Val) : M W Unit := do
  match ref with
  | .declarative a =>
    writeVar ⟨[(name, a)], .undef, none⟩ name v
  | .object a =>
    if (← lookupProp a (.str name)).isNone then
      throwErr .reference s!"{name} is not defined"
    else
      setProp call (.obj a) (.str name) v
  | .unresolvable =>
    throwErr .reference s!"{name} is not defined"

/-- Non-strict deletion of an environment binding; strict unqualified deletion is a syntax error. -/
def deleteGlobal (name : Name) : GlobalReference → M W Bool
  | .unresolvable => pure true
  | .declarative _ => pure false
  | .object a => do
    match (← getNonProxyObj a).props.lookup (.str name) with
    | none =>
      pure true
    | some p =>
      if p.configurable then
        writeObj a fun o => { o with props := o.props.filter (·.1 != .str name) }
        pure true
      else
        pure false

/-! ## Programs

**Regions.** The statement with identity `i` owns region `i + 1`: its bindings and, for a function declaration, its
function are made there when the program is linked, and what it allocates when it runs goes there too. Region 0 holds
the host's objects. So where a statement allocates depends on its identity and on nothing else: not on its module, and
not on what ran before it.

**Linking** makes every binding of every loaded module, then the scope of each module, then the declared functions,
before any statement runs. It visits the statements of all modules in the order of their identities. No program code
runs while a program is linked, so the order cannot be observed; this one does not depend on how the statements are
divided into modules.

**Evaluation** follows the specification for modules without a top-level `await`: depth-first over the `import`s in
source order, a module after the modules it imports, a module that was entered already skipped (that is how a cycle
ends). The order does not depend on what the modules do, so it is computed first (`Program.evalOrder`).

**Cycles.** This is ECMA-262's InnerModuleLinking and InnerModuleEvaluation on a cyclic graph too. Every binding exists
and every function declaration has its value before any module of a cycle runs; an import names the exporter's cell
itself, so it reads whatever that cell holds when it runs. `let`, `const` and `class` bindings stay uninitialized
until their statement runs, and reading one earlier throws. The specification's strongly connected component
bookkeeping (`[[DFSAncestorIndex]]`, `[[CycleRoot]]`) only records which modules share an error or wait for an
asynchronous one. A throw ends the run here, and the frontends refuse a top-level `await`.
-/

/-- `display`: the presentation, how binding-derived names read. -/
def initialState (W : World) (regions : Nat) (display : Display) : State W where
  heap := #[builtins] ++ Array.replicate regions #[]
  cells := Array.replicate (regions + 1) #[]
  region := 0
  out := #[]
  world := { state := W.init, handed := #[] }
  display

def Program.find (P : Program) (name : String) : Option Module :=
  P.modules.find? (·.name == name)

def Program.visit (P : Program) :
    Nat → String → List String × List String → List String × List String :=
  EsmSplit.visitImports fun m => ((P.find m).map fun md => md.imports.map (·.source)).getD []

/-- The order in which the modules run. -/
def Program.evalOrder (P : Program) : List String :=
  (P.visit (P.modules.length + 1) P.entry ([], [])).2

/-- The modules the entry reaches, in the order they run. -/
def Program.loaded (P : Program) : List Module :=
  P.evalOrder.filterMap P.find

/-- The top-level statements of the loaded modules, each with its identity, in the order of the identities. -/
def Program.tops (P : Program) : List (Nat × Stmt) :=
  (P.loaded.flatMap (·.body)).mergeSort fun a b => decide (a.1 ≤ b.1)

/-- One more than the largest identity: the regions a run needs besides region 0. -/
def Program.regions (P : Program) : Nat :=
  (P.modules.flatMap fun m => m.body.map (·.1 + 1)).foldl max 0

/-- Run `m` in the region of the statement with identity `id`. A run that does not end well stays there. -/
def inRegion {α : Type} (id : Nat) (m : M W α) : M W α := do
  modifyState fun s => { s with region := id + 1 }
  let a ← m
  modifyState fun s => { s with region := 0 }
  pure a

/-- The bindings a top-level statement declares: its `var` names start as `undefined`, the others uninitialized. -/
def Stmt.bindings (s : Stmt) : List (Name × Binding) :=
  match s with
  | .opaque _ decls funs _ _ =>
    (decls.map fun (x, kind) =>
        (x, { value := if kind == .var then some .undef else none, mutable := kind != .const })) ++
      funs.map fun (x, _) => (x, { value := none, mutable := true })
  | s =>
    ((varNamesOf [s]).eraseDups.map fun x => (x, { value := some .undef, mutable := true })) ++
      (lexDecls [s]).map fun (x, mutable) => (x, { value := none, mutable })

/-- The bindings of each statement, made in its region: its identity with its names and where they are. -/
def declareTops : List (Nat × Stmt) → M W (List (Nat × List (Name × Addr)))
  | [] => pure []
  | (id, s) :: rest => do
    let frame ← inRegion id (newCells s.bindings)
    let frames ← declareTops rest
    pure ((id, frame) :: frames)

/-- The names a module declares itself, given the bindings of every statement. A name that two statements declare
(`var`) means the first one's binding. -/
def Module.scope (frames : List (Nat × List (Name × Addr))) (m : Module) : List (Name × Addr) :=
  m.body.flatMap fun (id, _) => (frames.lookup id).getD []

/-- Index the first frame for each ID, as in List.lookup (including on duplicate IDs). -/
def frameIndex (frames : List (Nat × List (Name × Addr))) :=
  frames.foldr (fun (id, frame) (m : Std.HashMap Nat (List (Name × Addr))) => m.insert id frame) {}

private theorem frameIndex_lookup (frames : List (Nat × List (Name × Addr))) (id : Nat) :
    (frameIndex frames)[id]? = frames.lookup id := by
  induction frames with
  | nil => simp [frameIndex]
  | cons p rest ih =>
    obtain ⟨key, frame⟩ := p
    change
      ((frameIndex rest).insert key frame)[id]? =
        (match id == key with
        | true => some frame
        | false => rest.lookup id)
    rw [Std.HashMap.getElem?_insert]
    by_cases h : key = id
    · subst id; simp
    · rw [beq_eq_false_iff_ne.mpr h, beq_eq_false_iff_ne.mpr (Ne.symm h)]
      exact ih

def Module.indexedScope (frames : List (Nat × List (Name × Addr))) (m : Module) :
    List (Name × Addr) :=
  let index := frameIndex frames
  m.body.flatMap fun (id, _) => (index[id]?).getD []

@[csimp]
theorem Module.scope_eq_indexedScope : @Module.scope = @Module.indexedScope := by
  funext frames m
  simp only [Module.scope, Module.indexedScope, frameIndex_lookup]

def Program.resolveImportCell (P : Program) (frames : List (Nat × List (Name × Addr))) :
    Nat → String → Name → Except Abort Addr
  | 0, _, _ => .error (.error .syntax "cyclic re-export of an imported binding")
  | fuel + 1, source, name => do
    let some m :=
      P.find source | throw (.unknown "model: an import of a module that is not in the program")
    let some x :=
      m.exports.lookup name | throw (.error .syntax s!"the module {source} does not export {name}")
    if let some a := (m.scope frames).lookup x then
      return a
    let request :=
      m.imports.findSome? fun i =>
        (i.names.find? (fun (_, localName) => localName == x)).map fun (publicName, _) =>
          (i.source, publicName)
    let some (provider, publicName) :=
      request | throw (.error .syntax s!"the export {name} of {source} is unbound")
    P.resolveImportCell frames fuel provider publicName

/-- Named imports and local export lists alias the original declaration's cell. A resolution
can visit each (module, public name) at most once before repeating the same request forever.
The number of export entries bounds those visits, with one extra step to report a missing
export or module after the last entry. -/
def Program.importCell (P : Program) (frames : List (Nat × List (Name × Addr))) (source : String)
    (name : Name) : Except Abort Addr :=
  P.resolveImportCell frames ((P.modules.map (·.exports.length)).sum + 1) source name

theorem Program.importCell_local {P : Program} {frames : List (Nat × List (Name × Addr))}
    {source : String} {name x : Name} {m : Module} {a : Addr} (hmod : P.find source = some m)
    (hexp : m.exports.lookup name = some x) (hcell : (m.scope frames).lookup x = some a) :
    P.importCell frames source name = .ok a := by
  simp only [Program.importCell, Program.resolveImportCell, hmod, hexp, hcell]
  rfl

def Program.importCells (P : Program) (frames : List (Nat × List (Name × Addr))) (source : String) :
    List (Name × Name) → Except Abort (List (Name × Addr))
  | [] => pure []
  | (name, x) :: rest => do
    let a ← P.importCell frames source name
    pure ((x, a) :: (← P.importCells frames source rest))

/-- The bindings a module's `import`s give it, under their local names. -/
def Program.imported (P : Program) (frames : List (Nat × List (Name × Addr))) :
    List Import → Except Abort (List (Name × Addr))
  | [] => pure []
  | i :: rest => do
    let cells ←
      if (P.find i.source).isSome then
        P.importCells frames i.source i.names
      else
        .error (.unknown "model: an import of a module that is not in the program")
    pure (cells ++ (← P.imported frames rest))

/-- The scope of each module: what it declares and what it imports. `this` is `undefined` in a module. -/
def Program.scopes (P : Program) (frames : List (Nat × List (Name × Addr))) :
    List Module → Except Abort (List (Module × Env))
  | [] => pure []
  | m :: rest => do
    let imported ← P.imported frames m.imports
    pure ((m, { vars := m.scope frames ++ imported, this := .undef }) :: (← P.scopes frames rest))

/-! The compiled linker indexes the frames once per link, instead of once per module scope and
resolved import (`Module.scope_eq_indexedScope` alone rebuilds the index on every call). -/

def Module.scopeIn (index : Std.HashMap Nat (List (Name × Addr))) (m : Module) :
    List (Name × Addr) :=
  m.body.flatMap fun (id, _) => (index[id]?).getD []

private theorem Module.scope_eq_scopeIn (frames : List (Nat × List (Name × Addr))) (m : Module) :
    m.scope frames = m.scopeIn (frameIndex frames) := by
  simp only [Module.scope, Module.scopeIn, frameIndex_lookup]

def Program.resolveImportCellIn (P : Program) (index : Std.HashMap Nat (List (Name × Addr))) :
    Nat → String → Name → Except Abort Addr
  | 0, _, _ => .error (.error .syntax "cyclic re-export of an imported binding")
  | fuel + 1, source, name => do
    let some m :=
      P.find source | throw (.unknown "model: an import of a module that is not in the program")
    let some x :=
      m.exports.lookup name | throw (.error .syntax s!"the module {source} does not export {name}")
    if let some a := (m.scopeIn index).lookup x then
      return a
    let request :=
      m.imports.findSome? fun i =>
        (i.names.find? (fun (_, localName) => localName == x)).map fun (publicName, _) =>
          (i.source, publicName)
    let some (provider, publicName) :=
      request | throw (.error .syntax s!"the export {name} of {source} is unbound")
    P.resolveImportCellIn index fuel provider publicName

private theorem Program.resolveImportCell_eq_in (P : Program) (frames : List (Nat × List (Name × Addr))) :
    ∀ fuel source name,
      P.resolveImportCell frames fuel source name = P.resolveImportCellIn (frameIndex frames) fuel source name
  | 0, _, _ => rfl
  | fuel + 1, source, name => by
    simp only [Program.resolveImportCell, Program.resolveImportCellIn, Module.scope_eq_scopeIn,
      Program.resolveImportCell_eq_in P frames fuel] <;> rfl

def Program.importCellsIn (P : Program) (index : Std.HashMap Nat (List (Name × Addr)))
    (fuel : Nat) (source : String) : List (Name × Name) → Except Abort (List (Name × Addr))
  | [] => pure []
  | (name, x) :: rest => do
    let a ← P.resolveImportCellIn index fuel source name
    pure ((x, a) :: (← P.importCellsIn index fuel source rest))

def Program.importedIn (P : Program) (index : Std.HashMap Nat (List (Name × Addr))) (fuel : Nat) :
    List Import → Except Abort (List (Name × Addr))
  | [] => pure []
  | i :: rest => do
    let cells ←
      if (P.find i.source).isSome then
        P.importCellsIn index fuel i.source i.names
      else
        .error (.unknown "model: an import of a module that is not in the program")
    pure (cells ++ (← P.importedIn index fuel rest))

def Program.scopesIn (P : Program) (index : Std.HashMap Nat (List (Name × Addr))) (fuel : Nat) :
    List Module → Except Abort (List (Module × Env))
  | [] => pure []
  | m :: rest => do
    let imported ← P.importedIn index fuel m.imports
    pure ((m, { vars := m.scopeIn index ++ imported, this := .undef }) :: (← P.scopesIn index fuel rest))

/-- `Program.scopes` with the frame index and the `importCell` fuel computed once. -/
def Program.indexedScopes (P : Program) (frames : List (Nat × List (Name × Addr))) (ms : List Module) :
    Except Abort (List (Module × Env)) :=
  P.scopesIn (frameIndex frames) ((P.modules.map (·.exports.length)).sum + 1) ms

private theorem Program.importCells_eq_in (P : Program) (frames : List (Nat × List (Name × Addr)))
    (source : String) :
    ∀ names, P.importCells frames source names =
      P.importCellsIn (frameIndex frames) ((P.modules.map (·.exports.length)).sum + 1) source names
  | [] => rfl
  | (name, x) :: rest => by
    simp only [Program.importCells, Program.importCellsIn, Program.importCell,
      Program.resolveImportCell_eq_in, Program.importCells_eq_in P frames source rest] <;> rfl

private theorem Program.imported_eq_in (P : Program) (frames : List (Nat × List (Name × Addr))) :
    ∀ imports, P.imported frames imports =
      P.importedIn (frameIndex frames) ((P.modules.map (·.exports.length)).sum + 1) imports
  | [] => rfl
  | i :: rest => by
    simp only [Program.imported, Program.importedIn, Program.importCells_eq_in,
      Program.imported_eq_in P frames rest] <;> rfl

private theorem Program.scopes_eq_in (P : Program) (frames : List (Nat × List (Name × Addr))) :
    ∀ ms, P.scopes frames ms = P.indexedScopes frames ms
  | [] => by simp only [Program.scopes, Program.indexedScopes, Program.scopesIn]
  | m :: rest => by
    simp only [Program.scopes, Program.indexedScopes, Program.scopesIn, Program.imported_eq_in,
      Module.scope_eq_scopeIn, Program.scopes_eq_in P frames rest] <;> rfl

@[csimp]
theorem Program.scopes_eq_indexedScopes : @Program.scopes = @Program.indexedScopes := by
  funext P frames ms
  exact P.scopes_eq_in frames ms

/-- A top-level statement paired with its original identity and linked module scope. -/
abbrev LinkedUnit :=
  Nat × Stmt × Env

abbrev LinkedUnit.id (u : LinkedUnit) : Nat :=
  u.1

abbrev LinkedUnit.stmt (u : LinkedUnit) : Stmt :=
  u.2.1

abbrev LinkedUnit.env (u : LinkedUnit) : Env :=
  u.2.2

/-- The statements of linked modules, each with its identity and the scope of its module, in the order they run:
module after module, and the statements of a module in order. -/
def unitsOf (linked : List (Module × Env)) : List LinkedUnit :=
  linked.flatMap fun (m, env) => m.body.map fun (id, s) => (id, s, env)

/-- Index the first cell for each name, including repeated declarations. -/
def bindingMap (vars : List (Name × Addr)) : Std.HashMap Name Addr :=
  vars.foldr (fun b m => m.insert b.1 b.2) {}

theorem bindingMap_lookup (vars : List (Name × Addr)) (x : Name) :
    (bindingMap vars)[x]? = vars.lookup x := by
  induction vars with
  | nil => simp [bindingMap]
  | cons b rest ih =>
    simp only [bindingMap, List.foldr_cons] at ih ⊢
    rw [Std.HashMap.getElem?_insert, ih]
    by_cases h : x = b.1
    · subst h; simp [List.lookup]
    · have : (x == b.fst) = false := beq_false_of_ne h
      simp [List.lookup, this, Ne.symm h]

/-- `List.lookup` on a scope's bindings through a hash map. Every unit of a
module has the module's scope, often tens of thousands of bindings. -/
structure ScopeIndex where
  vars : List (Name × Addr)
  map : Std.HashMap Name Addr
  exact : ∀ x, map[x]? = vars.lookup x

/-- Reuse the previous unit's index for the same bindings, which consecutive
units of one module share as one object, so the comparison is by pointer. -/
def ScopeIndex.of (vars : List (Name × Addr)) :
    Option ScopeIndex → {i : ScopeIndex // i.vars = vars}
  | some i =>
    match withPtrEqDecEq withPtrEq (fun _ _ _ _ => rfl) i.vars vars (fun _ => inferInstance) with
    | isTrue h => ⟨{ i with vars, exact := h ▸ i.exact }, rfl⟩
    | isFalse _ => ⟨⟨vars, bindingMap vars, bindingMap_lookup vars⟩, rfl⟩
  | none => ⟨⟨vars, bindingMap vars, bindingMap_lookup vars⟩, rfl⟩

/-- `initVar` at a binding already looked up. -/
def initAt (a : Option Addr) (v : Val) : M W Unit :=
  match a with
  | some a => setCell a v
  | none => unknown "model: a declaration outside its scope"

theorem initVar_eq (env : Env) (x : Name) (v : Val) :
    initVar (W := W) env x v = initAt (env.vars.lookup x) v :=
  rfl

/-- The functions an opaque statement declares get their values: function `k` is part `k` of its code. -/
def initOpaqueWith (code : Nat) (cells : List (Option Addr)) (setBinding : Name → Val → M W Unit) :
    List OpaqueHoist → Nat → M W Unit
  | [], _ => pure ()
  | (x, length, kind) :: rest, part => do
    let v ←
      match kind with
      | .ordinary constructor =>
        makeOpaque code part cells (.fixed x) length constructor
      | .asyncFn =>
        makeOpaque code part cells (.fixed x) length false asyncFunctionProto
      | .generator async =>
        makeOpaqueGenerator code part cells (.fixed x) length async
    setBinding x v
    initOpaqueWith code cells setBinding rest (part + 1)

def initOpaque (code : Nat) (cells : List (Option Addr)) (env : Env) :
    List OpaqueHoist → Nat → M W Unit :=
  initOpaqueWith code cells (initVar env)

/-- A declared function gets its value, in the region of its declaration and the scope of its module. -/
def initFunction : LinkedUnit → M W Unit
  | (id, .funDecl f, env) =>
    inRegion id
      (do
        initVar env f.name (← makeFunc env f))
  | (_, .opaque _ _ [] _ _, _) => pure ()
  | (id, .opaque code decls funs free _, env) =>
    inRegion id (initOpaque code (opaqueCells env decls funs free) env funs 1)
  | _ => pure ()

/-- Share one name index between capture lookup and function initialization for an opaque provider. -/
def initFunctionIndexed : LinkedUnit → M W Unit
  | (id, .funDecl f, env) =>
    inRegion id (do initVar env f.name (← makeFunc env f))
  | (_, .opaque _ _ [] _ _, _) => pure ()
  | (id, .opaque code decls funs free _, env) =>
    let index := bindingMap env.vars
    let cells := (opaqueNames decls funs free).map fun x => index[x]?
    let setBinding (x : Name) (v : Val) :=
      match index[x]? with
      | some a => setCell a v
      | none => unknown "model: a declaration outside its scope"
    inRegion id (initOpaqueWith code cells setBinding funs 1)
  | _ => pure ()

@[csimp]
theorem initFunction_eq_indexed : @initFunction = @initFunctionIndexed := by
  funext W u
  obtain ⟨id, stmt, env⟩ := u
  cases stmt <;> try rfl
  rename_i code decls funs free _
  cases funs with
  | nil => rfl
  | cons f rest =>
    simp only [initFunction, initFunctionIndexed, initOpaque, opaqueCells, bindingMap_lookup]
    rfl

def initFunctions : List LinkedUnit → M W Unit
  | [] => pure ()
  | u :: rest => do
    initFunction u
    initFunctions rest

/-- `Env.capture` with the scope's bindings looked up through `index`. -/
def ScopeIndex.capture (index : ScopeIndex) (env : Env) (names : List Name) : Env where
  vars := names.eraseDups.filterMap fun x => (index.map[x]?).map (x, ·)
  this := env.this
  home := env.home

theorem ScopeIndex.capture_eq {index : ScopeIndex} {env : Env} (h : index.vars = env.vars)
    (names : List Name) : index.capture env names = env.capture names := by
  simp only [ScopeIndex.capture, Env.capture, index.exact, h]

/-- `makeFunc` with the scope's bindings looked up through `index`. A function
with a self binding declares a new frame first, so it takes `makeFunc`. -/
def makeFuncIndexed (index : ScopeIndex) (env : Env) (f : Func) : M W Val :=
  if f.self then makeFunc env f else do
  let closed := index.capture env f.closes
  let closed := if f.kind == .normal then { closed with home := none } else closed
  let a ←
    alloc
        { proto := some f.intrinsicProto, code := some (.closure f closed []),
          props :=
            [("length", .data (.num (Float.ofNat f.length)) false false true),
              ("name", f.display.property)] }
  (if f.kind.hasOwnPrototype then addPrototype a f.kind else pure ())
  (pure () : M W Unit)
  pure (.obj a)

theorem makeFuncIndexed_eq {index : ScopeIndex} {env : Env} (h : index.vars = env.vars) (f : Func) :
    makeFuncIndexed (W := W) index env f = makeFunc env f := by
  unfold makeFuncIndexed
  split
  · rfl
  · rename_i self
    rw [index.capture_eq h]
    simp only [makeFunc, selfScope, initSelf, self, Bool.false_eq_true, ↓reduceIte]
    rfl

/-- `initFunction` with the unit's scope looked up through `index`. -/
def initFunctionIndexedBy (index : ScopeIndex) : LinkedUnit → M W Unit
  | (id, .funDecl f, env) =>
    inRegion id (do initAt (index.map[f.name]?) (← makeFuncIndexed index env f))
  | (_, .opaque _ _ [] _ _, _) => pure ()
  | (id, .opaque code decls funs free _, _) =>
    inRegion id (initOpaqueWith code ((opaqueNames decls funs free).map fun x => index.map[x]?)
      (fun x v => initAt (index.map[x]?) v) funs 1)
  | _ => pure ()

theorem initFunctionIndexedBy_eq {index : ScopeIndex} {u : LinkedUnit} (h : index.vars = u.env.vars) :
    initFunctionIndexedBy (W := W) index u = initFunction u := by
  obtain ⟨id, stmt, env⟩ := u
  simp only [LinkedUnit.env] at h
  cases stmt <;> try rfl
  · rename_i f
    simp only [initFunctionIndexedBy, initFunction, makeFuncIndexed_eq h, index.exact, h, initVar_eq]
  · rename_i code decls funs free _
    cases funs with
    | nil => rfl
    | cons f rest =>
      have setBinding : (fun x v => initAt (W := W) (env.vars.lookup x) v) = initVar env := rfl
      simp only [initFunctionIndexedBy, initFunction, initOpaque, opaqueCells, index.exact, h,
        setBinding]

/-- `initFunctions`, sharing one index of a scope between consecutive units that have it. -/
def initFunctionsIndexed (us : List LinkedUnit) : M W Unit :=
  go none us
where
  go (prev : Option ScopeIndex) : List LinkedUnit → M W Unit
    | [] => pure ()
    | u :: rest => do
      let ⟨index, _⟩ := ScopeIndex.of u.env.vars prev
      initFunctionIndexedBy index u
      go (some index) rest

private theorem initFunctionsIndexed_go (prev : Option ScopeIndex) :
    ∀ us : List LinkedUnit, initFunctionsIndexed.go (W := W) prev us = initFunctions us
  | [] => rfl
  | u :: rest => by
    simp only [initFunctionsIndexed.go, initFunctions,
      initFunctionIndexedBy_eq (ScopeIndex.of u.env.vars prev).2, initFunctionsIndexed_go]

@[csimp] theorem initFunctions_eq_indexed : @initFunctions = @initFunctionsIndexed := by
  funext W us
  exact (initFunctionsIndexed_go none us).symm

def strictlyAscending : List Nat → Bool
  | a :: b :: rest => a < b && strictlyAscending (b :: rest)
  | _ => true

private theorem pairwise_of_strictlyAscending :
    ∀ {l : List Nat}, strictlyAscending l = true → l.Pairwise (· < ·)
  | [], _ | [_], _ => by simp
  | a :: b :: rest, h => by
    simp only [strictlyAscending, Bool.and_eq_true, decide_eq_true_eq] at h
    have tail := pairwise_of_strictlyAscending h.2
    refine List.pairwise_cons.mpr ⟨fun c mem => ?_, tail⟩
    rcases List.mem_cons.mp mem with rfl | mem
    · exact h.1
    · exact Nat.lt_trans h.1 (List.rel_of_pairwise_cons tail mem)

private theorem strictlyAscending_of_pairwise :
    ∀ {l : List Nat}, l.Pairwise (fun a b => decide (a ≤ b) = true) → l.Nodup →
      strictlyAscending l = true
  | [], _, _ | [_], _, _ => by simp [strictlyAscending]
  | a :: b :: rest, sorted, nodup => by
    have le : a ≤ b := by simpa using List.rel_of_pairwise_cons sorted List.mem_cons_self
    have ne : a ≠ b := List.rel_of_pairwise_cons nodup List.mem_cons_self
    simp only [strictlyAscending, Bool.and_eq_true, decide_eq_true_eq]
    exact ⟨Nat.lt_of_le_of_ne le ne,
      strictlyAscending_of_pairwise sorted.of_cons (List.nodup_cons.mp nodup).2⟩

/-- `List.Nodup` in O(n log n): sort, then compare neighbours. Statement
identities span a whole graph, where the quadratic default dominates linking. -/
def nodupDecidable (l : List Nat) : Decidable l.Nodup :=
  decidable_of_iff (strictlyAscending (l.mergeSort fun a b => decide (a ≤ b)) = true) <| by
    have perm := List.mergeSort_perm l fun a b => decide (a ≤ b)
    constructor
    · intro h
      exact perm.nodup_iff.mp ((pairwise_of_strictlyAscending h).imp Nat.ne_of_lt)
    · intro h
      exact strictlyAscending_of_pairwise
        (List.pairwise_mergeSort (fun _ _ _ ab bc => by simp at ab bc ⊢; omega)
          (fun a b => by simp; omega) l)
        (perm.nodup_iff.mpr h)

/-- Is every identity in use once? The bindings of a statement are looked up by it. -/
def checkIdentities (tops : List (Nat × Stmt)) : M W Unit :=
  haveI := nodupDecidable (tops.map (·.1))
  if (tops.map (·.1)).Nodup then pure () else unknown "model: two statements have one identity"

/-- Install scopes after declarations have cells but before hoisted functions capture them. -/
def linkUsingScopes (P : Program)
    (scopes : List (Nat × List (Name × Addr)) → M W (List (Module × Env)))
    (declare : List (Nat × Stmt) → M W (List (Nat × List (Name × Addr))) := declareTops) :
    M W (List (Module × Env)) := do
  let tops := P.tops
  checkIdentities tops
  let frames ← declare tops
  let linked ← scopes frames
  initFunctions ((unitsOf linked).mergeSort fun a b => decide (a.id ≤ b.id))
  pure linked

/-- Link the program: the loaded modules with their scopes, in the order they run. -/
def link (P : Program) : M W (List (Module × Env)) :=
  linkUsingScopes P fun frames => lift (P.scopes frames P.loaded)

/-- Run a top-level statement in its region. -/
def runUnit (fuel : Nat) (env : Env) (id : Nat) (s : Stmt) : M W Flow :=
  inRegion id (execStmt fuel env s)

/-- Run the statements in order, each in the scope of its module. Each has `fuel` for itself. -/
def runUnits (fuel : Nat) : List LinkedUnit → M W Unit
  | [] => pure ()
  | (id, s, env) :: rest => do
    let _ ← runUnit fuel env id s
    runUnits fuel rest

/-- Run `P` in world `W` under presentation `display`. -/
def runProgram (W : World) (display : Display) (fuel : Nat) (P : Program) : Res W Unit :=
  (do
      runUnits fuel (unitsOf (← link P)))
    (initialState W P.regions display)

end CoreJS

end

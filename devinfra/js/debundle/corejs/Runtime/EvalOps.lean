module

public import CoreJS.Runtime.Dispatch

@[expose] public section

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
    if id == (.intrinsic .«%Object.prototype.valueOf%») then next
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

/-- BigInt division or remainder by zero and negative exponents allocate
RangeError; unsigned right shift and mixed BigInt/Number arithmetic allocate
TypeError. Only the Node snapshot carries
verified message text; other snapshots keep it unobserved. -/
def binaryUsesRealm (op : BinOp) (left right : Val) : Bool :=
  match op, left, right with
  | .div, .bigint _, .bigint 0 | .mod, .bigint _, .bigint 0 => true
  | .exp, .bigint _, .bigint exponent => exponent < 0
  | .ushr, .bigint _, .bigint _ => true
  | op, .bigint _, .num _ | op, .num _, .bigint _ => !op.comparison
  | _, _, _ => false

def liftBinaryResult (op : BinOp) (left right : Val) (result : Except Abort Val) : M W Val :=
  if binaryUsesRealm op left right then
    match result with
    | .error (.error .range message) =>
      match W.errorRealm with
      | some .node =>
        -- The pinned Node snapshot reports this literal for a negative exponent.
        if op == .exp then Error.raiseNative .range "undefined must be positive"
        else Error.raiseNative .range "Division by zero"
      | _ => Error.raiseNative .range (.unobserved message)
    | .error (.error .type message) =>
      match W.errorRealm with
      | some .node =>
        match left, right with
        | .bigint _, .bigint _ => Error.raiseNative .type "BigInts have no unsigned right shift, use >> instead"
        | _, _ => Error.raiseNative .type "Cannot mix BigInt and other types, use explicit conversions"
      | _ => Error.raiseNative .type (.unobserved message)
    | _ => lift result
  else lift result

/-- ApplyStringOrNumericBinaryOperator converts both values, left first,
only after both operand expressions have run. -/
def applyBinary (call : Call W) (op : BinOp) (x y : Val) : M W Val := do
  if objectAddition op x y then
    let left ← defaultPrimitive call x
    let right ← defaultPrimitive call y
    liftBinaryResult op left right (binop op left right W.hostObject)
  else liftBinaryResult op x y (binop op x y W.hostObject)
/-- The value of a completed ordinary function body. -/
def Flow.functionResult : Flow → M W Val
  | .ret v => pure v
  | _ => pure .undef

/-- [MakeSuperPropertyReference](https://tc39.es/ecma262/#sec-makesuperpropertyreference)
for a write target. Read the home object's prototype after evaluating
the key expression and before evaluating the right-hand side. GetValue
and PutValue convert the saved key and pass the original receiver. -/
def makeSuperRef (home : Option Addr) (receiver key : Val) : M W Ref := do
  let some home := home | unknown "super property requires a home object"
  pure (.superProp home (← getNonProxyObj home).proto receiver key)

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

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) for ordinary CoreJS
calls. The caller has resolved the function and `this` before ArgumentListEvaluation.
Dispatch checks callability and performs Call. Tail call preparation is not modeled. -/
abbrev evaluateCall {m : Type → Type} [Monad m] (call : Val → Val → List Val → m Val)
    (func thisValue : Val) (args : m (List Val)) : m Val := do
  call func thisValue (← args)

/-- A direct call has no property receiver. -/
abbrev directExprCall {m : Type → Type} [Monad m] (call : Val → Val → List Val → m Val)
    (callee : m Val) (args : m (List Val)) : m Val := do
  evaluateCall call (← callee) .undef args

/-- For an ordinary property reference, GetThisValue is the original base,
even if evaluating the key, getter or arguments changes the binding. -/
abbrev evaluateMethodCall (call : Call W) (receiver key : M W Val) (args : M W (List Val)) : M W Val := do
  let base ← receiver
  let property ← key
  let func ← getProp call base property
  evaluateCall call func base args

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

end CoreJS

end

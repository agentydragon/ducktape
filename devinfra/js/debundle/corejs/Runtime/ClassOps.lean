module

public import CoreJS.Runtime.EvalOps

@[expose] public section

namespace CoreJS

variable {W : World}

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
      if name == "%Function.prototype%" then
        pure false
      else if name == IntrinsicName.object || (errorRealmConstructor? name).isSome ||
          name == CollectionKind.map.identity || name == CollectionKind.set.identity then
        pure true
      else
        unknown "host constructor capability"
    | some (.opaque _ _ _ constructor) =>
      pure constructor
    | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
      pure false
  | .probe _ => unknown "a checker symbol is inspected"
  | .host name =>
    -- [ClassDefinitionEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-classdefinitionevaluation)
    -- checks the evaluated identity, before reading its prototype. These
    -- intrinsic constructors also work through aliases.
    if name == IntrinsicName.object || name == DOMException.identity || name == Error.identity ||
        name == CollectionKind.map.identity || name == CollectionKind.set.identity then pure true
    else unknown "host constructor capability"
  | _ =>
    pure false

/-- Resolve the constructor's own prototype-chain link. -/
def finishClassParents (base : Val) (parent : Option Addr) : M W (Addr × Option Addr) :=
  match base with
  | .obj a => pure (a, parent)
  | .probe _ => unknown "a checker symbol is inspected"
  | .host name =>
    if name == IntrinsicName.object then pure (objectConstructorLink, parent)
    else if name == DOMException.identity then pure (domExceptionConstructorLink, parent)
    else if name == Error.identity then pure (errorConstructorLink, parent)
    else if name == CollectionKind.map.identity then pure (mapConstructorLink, parent)
    else if name == CollectionKind.set.identity then pure (setConstructorLink, parent)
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

/-- Publish the constructor after the member keys are known. The caller supplies the static initializers. -/
@[inline] abbrev finishDerivedMembers (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
    (ctor : Option (List Stmt × SuperCall × Func)) (c : Addr) (ctorEnv : Env)
    (keys : List (Bool × PropertyKey)) (initStatic : M W Unit) : M W Val := do
  let fields :=
    (keys.zip (fieldInits members)).filterMap fun ((static, k), init) =>
      if static then none else some (k, init)
  (if fields.isEmpty then pure ()
      else modifyObj c fun o => { o with code := some (derivedCtorCode ctorEnv ctor fields).1 }) >>=
      fun _ => do
      initSelf env self name.spelling (.obj c)
      initStatic
      pure (.obj c)

namespace Machine

/-- `finishDerived` up to its members. -/
def derivedClassStart (env : Env) (name : DisplayName) (parents : Addr × Option Addr)
    (ctor : Option (List Stmt × SuperCall × Func)) : M W (Addr × Addr × Env) := do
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
  pure (proto, c, ctorEnv)

end Machine

/-- Build the class after evaluating and checking its heritage. -/
def finishDerived
    (runMembers : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (env : Env) (name : DisplayName) (self : Bool) (members : List ClassMember)
    (parents : Addr × Option Addr) (ctor : Option (List Stmt × SuperCall × Func) := none)
    (initStatic : Addr → List (Bool × PropertyKey) → M W Unit := fun _ _ => pure ()) : M W Val := do
  let (proto, c, ctorEnv) ← Machine.derivedClassStart env name parents ctor
  let keys ← runMembers env proto c members
  finishDerivedMembers env name self members ctor c ctorEnv keys (initStatic c keys)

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
  checkArrayIteratorNext "arguments spread uses a modified array iterator"
  pure args

def evalSuperArguments (evalArgs : List Expr → M W (List Val)) (env : Env) (received : List Val) :
    SuperCall → M W (List Val)
  | .forward => forwardFreshArguments received
  | .explicit args => evalArgs args
  | .conditional choice yes no => do
    match ← readVar env choice with
    | .bool true =>
      evalSuperArguments evalArgs env received yes
    | .bool false =>
      evalSuperArguments evalArgs env received no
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
  | .probe _ => unknown "a checker symbol is inspected"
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
  | .probe _ => unknown "a checker symbol is inspected"
  | .host name =>
    if (W.hostObject name).isSome then pure result
    else unknown s!"host value {name} is inspected"
  | _ => pure receiver

namespace Machine

/-- `buildBaseClass` up to its members: the prototype and the class, and the class's scope. -/
def baseClassStart (env : Env) (name : DisplayName) (ctor : Func) (members : List ClassMember) :
    M W (Addr × Addr × Env) := do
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
  pure (proto, c, closed)

/-- `buildBaseClass` after its members, whose field keys are `keys`. -/
def baseClassFinish (eval : Env → Expr → M W Val) (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) (c : Addr) (closed : Env) (keys : List (Bool × PropertyKey)) : M W Val := do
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

/-- `finishDerived` after its members, with the static initializers of `evalExpr`'s `derived` rule. -/
def derivedClassFinish (eval : Env → Expr → M W Val) (env : Env) (name : DisplayName) (self : Bool)
    (members : List ClassMember) (ctor : Option (List Stmt × SuperCall × Func)) (c : Addr) (ctorEnv : Env)
    (keys : List (Bool × PropertyKey)) : M W Val :=
  finishDerivedMembers env name self members ctor c ctorEnv keys
    (evalStaticInitializers (eval { env with this := .obj c, home := some c }) c (staticInitializers members keys))

end Machine

/-- Class construction after the inner lexical name has been allocated. -/
@[inline] abbrev buildBaseClass (eval : Env → Expr → M W Val)
    (install : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey)))
    (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (members : List ClassMember) : M W Val := do
  let (proto, c, closed) ← Machine.baseClassStart env name ctor members
  let keys ← install env proto c members
  Machine.baseClassFinish eval env name self ctor members c closed keys

end CoreJS

end

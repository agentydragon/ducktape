module

public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.PrimitiveLiteral
public import EsmSplit.CoreJS.Transformation.Initializer.TotalInitializerShape

@[expose] public section

/-! Structural witnesses for checked allocations. Each constructor retains
the expression and the premises that its locality and completion proofs use. -/

namespace CoreJS

def iteratorExpr : Expr :=
  .get (.prim (.globalRef "Symbol") []) (.str "iterator")

inductive MethodKey (static : Bool) : Expr → PropertyKey → Prop where
  | literal {text : JSString} {name : String} : text.toString? = some name →
      (static = true → name ≠ "prototype") → MethodKey static (.str text) (.str name)
  | iterator : MethodKey static iteratorExpr (.symbol (.wellKnown .iterator))

def methodKey? (static : Bool) : (e : Expr) → Option ((key : PropertyKey) ×' MethodKey static e key)
  | .str text => do
    match h : text.toString? with
    | none => none
    | some name =>
      if allowed : static = true → name ≠ "prototype" then
        some ⟨.str name, .literal h allowed⟩
      else none
  | .get (.prim (.globalRef "Symbol") []) (.str key) =>
    if h : key = "iterator" then
      some ⟨.symbol (.wellKnown .iterator), by rw [h]; exact MethodKey.iterator⟩
    else none
  | _ => none

def validMembers : List ClassMember → Bool
  | [] => true
  | .method s k _ :: ms | .getter s k _ :: ms | .setter s k _ :: ms =>
    (methodKey? s k).isSome && validMembers ms
  | _ :: _ => false

namespace CollectionKind

def newExpr (k : CollectionKind) : Expr :=
  .new (.prim (.globalRef k.global) []) []

end CollectionKind

namespace HostPromise

/-- The collection constructor that `promises` keep as the value of the ambient `binding`. -/
def collection? (promises : List HostPromise) (binding : String) :
    Option ((k : CollectionKind) ×' (binding = k.global ∧ unreplacedCollection k ∈ closure promises)) :=
  CollectionKind.all.findSome? fun k =>
    if h : binding = k.global ∧ unreplacedCollection k ∈ closure promises then some ⟨k, h⟩ else none

/-- The collection kind `e` constructs, if `e` is `new X()` for a collection
constructor whose binding `promises` keep unreplaced. -/
def newCollection? (promises : List HostPromise) : (e : Expr) →
    Option ((k : CollectionKind) ×' (e = k.newExpr ∧ unreplacedCollection k ∈ closure promises))
  | .new (.prim (.globalRef b) []) [] => do
    let ⟨k, same, mem⟩ ← collection? promises b
    return ⟨k, by rw [same]; rfl, mem⟩
  | _ => none

end HostPromise

namespace FreshPropertyWrite

def literal : Expr := .obj [.proto .null]

def expression (key value : JSString) : Expr :=
  .assign (.member literal (.str key)) (.str value)

end FreshPropertyWrite

namespace FreshEnum

open FreshPropertyWrite (literal)

def body (param : Name) (key value : JSString) : Expr :=
  .seq (.assign (.member (.var param) (.str key)) (.str value)) (.var param)

def arrow (name : DisplayName) (param : Name) (key value : JSString) : Func :=
  .mk name .arrow false [param] [.ret (body param key value)]

/-- A proof-only sequence consumes the same depth as a short-circuiting
self-read. Its first operand has no effects. -/
def argument (padded : Bool) : Expr :=
  if padded then .seq .undef literal else literal

def expression (padded : Bool) (fname : DisplayName) (param : Name) (key value : JSString) : Expr :=
  .call (.func (arrow fname param key value)) [argument padded]

def paddedArgument? : (e : Expr) → Option ((padded : Bool) ×' e = argument padded)
  | .obj [.proto .null] => some ⟨false, rfl⟩
  | .seq .undef (.obj [.proto .null]) => some ⟨true, rfl⟩
  | _ => none

end FreshEnum

namespace FreezeInitializer

def expression (ps : List PropDef) : Expr :=
  .callMethod (.prim (.globalRef "Object") []) (.str "freeze") [.obj ps]

end FreezeInitializer

/-- The non-recursive data values allowed inside a closed record. -/
inductive InitialData (ps : List HostPromise) : Expr → Prop where
  | literal {e} (hit : e.literalValue?.isSome) : InitialData ps e
  | collection {k} (mem : HostPromise.unreplacedCollection k ∈ HostPromise.closure ps) :
      InitialData ps k.newExpr

def initialData? (ps : List HostPromise) (e : Expr) : Option (PLift (InitialData ps e)) := do
  if lit : e.literalValue?.isSome then return ⟨.literal lit⟩
  let ⟨_, eq, mem⟩ ← HostPromise.newCollection? ps e
  return ⟨eq.symm ▸ .collection mem⟩

namespace RecordInitializer

inductive Fields (promises : List HostPromise) : List PropDef → List String → Prop where
  | nil : Fields promises [] []
  | cons {text name value props names} : text.toString? = some name →
      InitialData promises value → Fields promises props names →
      Fields promises (.init (.str text) value :: props) (name :: names)

def fields? {promises : List HostPromise} :
    (props : List PropDef) → Option ((names : List String) ×' Fields promises props names)
  | [] => some ⟨[], .nil⟩
  | .init (.str text) value :: props =>
    match decoded : text.toString? with
    | some name => do
      let ⟨valueProof⟩ ← initialData? promises value
      let ⟨names, rest⟩ ← fields? props
      return ⟨name :: names, .cons decoded valueProof rest⟩
    | none => none
  | _ => none

end RecordInitializer

/-- The original expression and every premise needed by its allocating
initializer rule, including key decoding and the selected host binding. -/
inductive AllocationShape (ps : List HostPromise) : Expr → Prop where
  | symbol (text : JSString) (mem : HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure ps) :
      AllocationShape ps (.call (.prim (.globalRef "Symbol") []) [.str text])
  | freeze {props} (mem : HostPromise.intrinsic .objectFreeze ∈ HostPromise.closure ps)
      (total : (Expr.obj props).total = true) (alloc : (Expr.obj props).allocOnly = true)
      (reads : (Expr.obj props).readsNow = []) (keys : (Expr.obj props).keyReads = []) :
      AllocationShape ps (FreezeInitializer.expression props)
  | enumInit {key decoded} (padded : Bool) (fn : DisplayName) (p : Name) (value : JSString)
      (valid : key.toString? = some decoded) : AllocationShape ps (FreshEnum.expression padded fn p key value)
  | write {key decoded} (value : JSString) (valid : key.toString? = some decoded) :
      AllocationShape ps (FreshPropertyWrite.expression key value)
  | cls {name self ctor ms} (valid : validMembers ms = true)
      (mem : HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure ps) :
      AllocationShape ps (.cls name self ctor ms)
  | record {props names} (fields : RecordInitializer.Fields ps props names) (distinct : names.Nodup) :
      AllocationShape ps (.obj props)
  | collection {k} (mem : HostPromise.unreplacedCollection k ∈ HostPromise.closure ps) :
      AllocationShape ps k.newExpr

def allocationShape? (ps : List HostPromise) (e : Expr) : Option (PLift (AllocationShape ps e)) :=
  match e with
  | .call (.prim (.globalRef "Symbol") []) [.str text] =>
    if mem : HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then some ⟨.symbol text mem⟩ else none
  | .callMethod (.prim (.globalRef global) []) (.str key) [.obj props] =>
    if h : global = "Object" ∧ key = "freeze" ∧ .intrinsic .objectFreeze ∈ HostPromise.closure ps ∧
        (Expr.obj props).total = true ∧ (Expr.obj props).allocOnly = true ∧
        (Expr.obj props).readsNow = [] ∧ (Expr.obj props).keyReads = [] then
      some ⟨by obtain ⟨rfl, rfl, mem, total, alloc, reads, keys⟩ := h; exact .freeze mem total alloc reads keys⟩
    else none
  | .call (.func (.mk fn .arrow false [p]
      [.ret (.seq (.assign (.member (.var target) (.str key)) (.str value)) (.var result))])) [arg] => do
    let ⟨padded, argEq⟩ ← FreshEnum.paddedArgument? arg
    if same : target = p ∧ result = p then
      let ⟨_, valid⟩ ← key.toString?.attach
      return ⟨by obtain ⟨rfl, rfl⟩ := same; subst arg; exact .enumInit padded fn _ value valid⟩
    else none
  | .assign (.member (.obj [.proto .null]) (.str key)) (.str value) => do
    let ⟨_, valid⟩ ← key.toString?.attach
    return ⟨.write value valid⟩
  | .cls _ _ _ ms =>
    if h : validMembers ms = true ∧ HostPromise.intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then
      some ⟨.cls h.1 h.2⟩ else none
  | .obj props => do
    let ⟨names, fields⟩ ← RecordInitializer.fields? (promises := ps) props
    if nd : names.Nodup then return ⟨.record fields nd⟩ else none
  | other => do
    let ⟨_, eq, mem⟩ ← HostPromise.newCollection? ps other
    return ⟨eq.symm ▸ .collection mem⟩

end CoreJS

end

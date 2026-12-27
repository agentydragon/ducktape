module

public import CoreJS.Value.IntrinsicName
public import CoreJS.Value.JSString
public import ESTree.ModuleRequest

@[expose] public section

/-!
# CoreJS: the syntax of a core fragment of JavaScript

Strict-mode module code: closures, objects with prototypes and accessors, base and derived classes, exceptions.
[`FromESTree.lean`](../Lowering/FromESTree.lean) produces these trees from the annotated ESTree and refuses the rest of the language.
What the front end rewrites, so that one construct here has one rule:

- `while (c) s` is `for (; c; ) s`;
- a template literal is `+` over strings and `UnOp.toString`; `String(e)` is `UnOp.string`;
- `o.k` is `o["k"]`, and a declaration list is one declaration per name;
- `try … catch … finally` is a `tryCatch` inside a `tryFinally`;
- an assignment to a name that an `import` binds has the target `Target.frozen`: which declaration a name means is
  decided by the text, so the front end knows that the assignment has to throw.

A program is a set of modules (`Program`). Each top-level statement of a module carries an identity, a number that no
other statement of the program has. A program that is split into modules keeps the identities of its statements.
-/

namespace CoreJS

abbrev Name :=
  String

/-- A module-scope binding, as the key of its display name: the graph-wide source unit that declares it (the least
one, for a `var` declared twice) and its original spelling. Minified code reuses spellings in nested scopes, so the
spelling alone is not a key; only module-scope bindings get one. -/
structure DisplayKey where
  unit : Nat
  spelling : Name
  deriving DecidableEq, Hashable, Repr

/-- Lexical cells live in the same frames as generated slots and module bindings.
Reserve a disjoint namespace for the original unit and its canonical binder number.
The final component is the immutable source spelling used by diagnostics. -/
def localCell (unit binder : Nat) (spelling : String) : Name :=
  s!":local:{unit}:{binder}:{spelling}"

def bindingSpelling (x : Name) : String :=
  if x.startsWith ":local:" then (x.splitOn ":").getLast?.getD x else x

/-- The name a function or class gets (`SetFunctionName`). The presentation (`Display`, `Value.lean`) decides how a
binding-derived name reads; a fixed name reads as written. -/
inductive DisplayName where
  /-- Derived from a module-scope binding: a declaration, or an anonymous definition that initializes or is
  assigned to the binding. -/
  | binding (key : DisplayKey)
  /-- An explicitly named nested function or class. A module class's immutable
  inner cell shares the outer declaration's presentation. -/
  | scoped (cell : Name) (key : Option DisplayKey)
  /-- Fixed by the text: a property key, `"default"`, a nested-scope or global name, or `""`. -/
  | fixed (text : String)
  deriving DecidableEq, Repr

/-- The lexical cell of a declaration or self-named expression. -/
def DisplayName.cell : DisplayName → Name
  | .binding key => key.spelling
  | .scoped x _ => x
  | .fixed text => text

inductive DeclKind where
  | var
  | let_
  | const
  deriving DecidableEq, Repr

inductive UnOp where
  | neg
  | pos
  | not
  | bitNot
  | typeof
  | void
  | toString
  /-- `String(value)` (ECMA-262 § 22.1.1.1): `ToString`, except that a symbol gives
  `SymbolDescriptiveString` instead of throwing. -/
  | string
  deriving DecidableEq, Repr

inductive BinOp where
  | add
  | sub
  | mul
  | div
  | mod
  | bitAnd
  | bitOr
  | bitXor
  | shl
  | shr
  | ushr
  /-- `**`. -/
  | exp
  | eq
  | ne
  | strictEq
  | strictNe
  | lt
  | le
  | gt
  | ge
  deriving DecidableEq, Repr

inductive LogOp where
  | and
  | or
  | nullish
  deriving DecidableEq, Repr

/-- [[OriginalSource]] and [[OriginalFlags]] of a parsed literal. -/
structure RegExpData where
  pattern : String
  flags : String
  deriving DecidableEq, Repr

inductive RegExpGetter where
  | source
  | flags
  | flag (letter : Char)
  deriving DecidableEq, Repr

/-- The well-known symbols, including explicit resource management's `dispose` and `asyncDispose`.
A symbol is honored (`all`) only when every modeled operation that consults it does so. The rest exist
because intrinsics hold them (`Symbol.species`, `Array.prototype[Symbol.unscopables]`), but no program can
use one as a key (`toKey`): `Symbol.species` would need the Array and Promise methods to honor it. -/
inductive WellKnownSymbol where
  | iterator
  | asyncIterator
  | replace
  | matchSymbol
  | toStringTag
  | hasInstance
  | toPrimitive
  | split
  | isConcatSpreadable
  | dispose
  | asyncDispose
  | species
  | unscopables
  | matchAll
  | search
  deriving DecidableEq, Hashable, Repr

/-- The honored symbols. -/
def WellKnownSymbol.all : List WellKnownSymbol :=
  [.iterator, .asyncIterator, .replace, .matchSymbol, .toStringTag, .hasInstance, .toPrimitive, .split, .isConcatSpreadable,
    .dispose, .asyncDispose]

def WellKnownSymbol.member : WellKnownSymbol → String
  | .hasInstance => "hasInstance"
  | .iterator => "iterator"
  | .asyncIterator => "asyncIterator"
  | .replace => "replace"
  | .matchSymbol => "match"
  | .toStringTag => "toStringTag"
  | .toPrimitive => "toPrimitive"
  | .split => "split"
  | .isConcatSpreadable => "isConcatSpreadable"
  | .dispose => "dispose"
  | .asyncDispose => "asyncDispose"
  | .species => "species"
  | .unscopables => "unscopables"
  | .matchAll => "matchAll"
  | .search => "search"

def WellKnownSymbol.honored (sym : WellKnownSymbol) : Bool :=
  WellKnownSymbol.all.contains sym

/-- Every well-known symbol, by its `Symbol` member name, honored or not. -/
def WellKnownSymbol.ofSpecMember? (member : String) : Option WellKnownSymbol :=
  (WellKnownSymbol.all ++ ([.species, .unscopables, .matchAll, .search] : List WellKnownSymbol)).find? (·.member == member)

def WellKnownSymbol.description (sym : WellKnownSymbol) : String :=
  "Symbol." ++ sym.member

/-- The host's name for the symbol, `%Symbol.iterator%`. -/
def WellKnownSymbol.identity (sym : WellKnownSymbol) : String :=
  "%" ++ sym.description ++ "%"

def WellKnownSymbol.ofMember? (member : String) : Option WellKnownSymbol :=
  WellKnownSymbol.all.find? (·.member == member)

/-- ECMA-262 defines this symbol as a non-writable, non-configurable data property of %Symbol%,
so every realm's intrinsic `Symbol` has it. Explicit resource management's symbols are absent
from older realms, where a polyfill may define them. -/
def WellKnownSymbol.inEveryRealm : WellKnownSymbol → Bool
  | .dispose | .asyncDispose => false
  | _ => true

/-- Operations on an instance element identified by a lexical private name. -/
inductive PrivateOp where
  | get
  | set
  | addField
  | addMethod
  /-- Install a getter and a setter, `undefined` where the class declares none. -/
  | addAccessor
  /-- `#x in o`: whether `o` has the element. -/
  | has
  deriving DecidableEq, Repr

/-- Where an `await` statement at the top level of an async function body puts the awaited value when the
function resumes: nowhere (`await e;`), an assignment (`x = await e`) or a declaration (`const x = await e`). -/
inductive AwaitTarget where
  | discard
  | assign (x : Name)
  | declare (kind : DeclKind) (x : Name)
  deriving DecidableEq, Repr

/-- The binding that the resumed value goes to. -/
def AwaitTarget.names : AwaitTarget → List Name
  | .discard => []
  | .assign x | .declare _ x => [x]

/-- Primitive operations and opaque ambient references used by the interpreter. -/
inductive Prim where
  /-- A BigInt literal. -/
  | bigint (n : Int)
  | regExpGet (getter : RegExpGetter)
  | globalTypeof (binding : String)
  | valueTypeof
  /-- The IsConcatSpreadable abstract operation's primitive input. -/
  | isConcatSpreadable
  | globalRef (binding : String)
  /-- The fresh ECMAScript realm's ordinary global object. Used as the base of
  resolved global bindings; source-level names still resolve individually. -/
  | globalObject
  /-- `import.meta.<key>`, the same host read in every module (`HostRef.importMeta`). -/
  | importMeta (key : String)
  | privateSlot (op : PrivateOp)
  | callWithReceiver
  | instanceOf
  /-- Construct the immutable dense array used for a template site. The cooked array receives the raw array first. -/
  | templateArray (cooked : Bool)
  /-- Allocate an array whose listed indices have no own property. -/
  | sparseArray (holes : List Nat)
  /-- Replay a host engine's observed order for a guarded string-key comparator.
  Keys are UTF-16 code units in input order; `order` lists the original indices
  in the order returned by that engine. -/
  | sortNumericTuples
  | sortDistinctStringRecords
  | replayArraySort (property : String) (keys : List (List Nat)) (order : List Nat)
  /-- Split a primitive string, observing the separator's @@split hook. -/
  | stringSplit
  | forInKeys
  | checkForInKeys
  | log
  | defineProperties
  | defineProperty
  | reflectDefineProperty
  | getOwnPropertyDescriptor
  | hasOwnProperty
  | create
  | getPrototypeOf
  | setPrototypeOf
  /-- `import(specifier)` with a relative literal specifier, carrying the module path it
  resolves to against the importing module's path. It allocates a pending Promise and asks
  the world to start the load. The model runs no load or reaction job, so the Promise
  stays pending for the rest of the evaluated run. -/
  | dynamicImport (target : String)
  | mapValues
  | mapIteratorNext
  | arrayValues
  | arrayIteratorNext
  /-- Allocate an intrinsic Promise before invoking its executor. -/
  | allocatePromise
  | isPromise
  /-- Settle a pending Promise once. Object-valued resolutions require thenable semantics. -/
  | settlePromise (reject : Bool)
  /-- `Promise.prototype.then`'s PerformPromiseThen: arguments are the promise, the two handlers, and the derived
  promise's capability (promise, resolve, reject). Non-callable handlers become empty. -/
  | performPromiseThen
  /-- A literal request the loader model cannot continue. Modeling stops at the call, before promise
  resolution or reactions. -/
  | unresolvedImport (importer : String) (specifier : String)
  /-- An `await` statement of an async function body: its one argument reads the awaited value, which a
  statement before it computed. Only the async function's own body runner (`runAsyncBody`) suspends here;
  evaluating it anywhere else stops. -/
  | await (target : AwaitTarget)
  /-- An `await` expression anywhere else in an async function body, on its one argument. Only a machine that
  suspends (`Machine/Basic.lean`) pauses here; evaluating it anywhere else stops. -/
  | awaitValue
  deriving DecidableEq, Repr

/-- `normal` can be called and constructed, `methods and arrows only called, `classCtor` only constructed. -/
inductive FuncKind where
  | normal
  | arrow
  | method
  | asyncFn
  | asyncArrow
  | generator
  | asyncGenerator
  | classCtor
  deriving DecidableEq, Repr

def FuncKind.isArrow : FuncKind → Bool
  | .arrow | .asyncArrow => true
  | _ => false

def FuncKind.isAsync : FuncKind → Bool
  | .asyncFn | .asyncArrow => true
  | _ => false

/-- The object created for a hoisted function declaration. The world interprets an async
invocation as a whole, including promise creation, rejection and continuation scheduling. -/
inductive OpaqueHoistKind where
  | ordinary (constructor : Bool)
  | asyncFn
  /-- A generator declaration, async or not: not a constructor, with its own `prototype` object. -/
  | generator (async : Bool)
  deriving DecidableEq, Repr

abbrev OpaqueHoist :=
  Name × Nat × OpaqueHoistKind

structure OpaqueClosure where
  name : String
  length : Nat
  constructibility : Bool
  deriving DecidableEq, Repr

/-- What an opaque statement does when it runs. -/
inductive OpaqueRun where
  /-- The world runs part 0 of its code. -/
  | world
  /-- No code: the statement only makes functions. Its `k`-th declaration gets a new function, part
  `funs.length + 1 + k` of the code, with the name, `length` and constructibility in `fns`. A statement that declares
  only functions makes them when the program is linked, so it has no declaration and does nothing when it runs. -/
  | closures (fns : List OpaqueClosure)
  deriving DecidableEq

structure SourceSite where
  unit : Nat
  lexicalPart : Nat
  deriving DecidableEq, Repr

/-- The spine of an ECMAScript optional expression. Parentheses end a guarded
region but preserve the property receiver for a following call. -/
inductive ChainStep (α : Type) where
  | guard
  | get (key : α)
  | call (args : List α)
  | boundary

/-- What calling deferred code (`Func.opaque`) does. -/
inductive Invocation where
  /-- The world runs it, given the callee, receiver and raw arguments. -/
  | world
  /-- Evaluation stops for `reason`. -/
  | refused (reason : String)
  /-- A generator whose parameters are plain identifiers, so binding them runs no code: the call makes a
  generator object suspended at its start (GeneratorStart, ECMA-262 § 27.5.3.1). Resuming it stops. -/
  | suspended
  deriving DecidableEq, Repr

mutual
inductive Expr where
  | undef
  | null
  | bool (b : Bool)
  | num (n : Float)
  | str (s : JSString)
  | regexp (data : RegExpData)
    /-- A name: a binding in scope, or one that does not resolve (a `ReferenceError` when read). -/
  | var (x : Name)
    /-- A global of the host. `Value.lean` has the few the model has a rule for; the others are opaque. -/
  | host (name : HostIdentity)
  | this
  | func (f : Func)
  | obj (props : List PropDef)
  | arr (elems : List Expr)
    /-- A spread operand in a call, construction or array element list. -/
  | spreadArg (source : Expr)
    /-- `class name { … }`; `self` when the body sees the name. -/
  | cls (name : DisplayName) (self : Bool) (ctor : Func) (members : List ClassMember)
    /-- A derived class. An explicit constructor separates the prefix, superclass arguments and continuation. -/
  |
  derived (name : DisplayName) (self : Bool) (parent : Expr) (members : List ClassMember)
    (ctor : Option (List Stmt × SuperCall × Func))
  | get (o k : Expr)
    /-- Read from the current prototype of the lexical home object, using the active receiver. -/
  | getSuper (k : Expr)
    /-- A super property starts with lexical `this` as its call receiver. -/
  | chain (base : Expr) (steps : List (ChainStep Expr)) (superReceiver : Bool := false)
    /-- `k in o`. -/
  | hasProp (k o : Expr)
  | delete (o k : Expr)
  | assign (t : Target) (rhs : Expr)
  /-- ArrayAssignmentPattern, with `none` for an elision. -/
  | assignArray (targets : List (Option Target)) (rhs : Expr)
  | assignOp (t : Target) (op : BinOp) (rhs : Expr)
  | assignLogical (t : Target) (op : LogOp) (rhs : Expr)
    /-- `++t`, `t++`, `--t`, `t--`. -/
  | update (t : Target) (inc pre : Bool)
  | call (f : Expr) (args : List Expr)
    /-- `o[k](args)`: the callee is read from `o`, which is `this` in the call. -/
  | callMethod (o k : Expr) (args : List Expr)
  | callSuper (k : Expr) (args : List Expr)
  | new (f : Expr) (args : List Expr)
  | prim (p : Prim) (args : List Expr)
  | unary (op : UnOp) (e : Expr)
  | binary (op : BinOp) (a b : Expr)
  | logical (op : LogOp) (a b : Expr)
  | cond (c t e : Expr)
  | seq (a b : Expr)
/-- The superclass arguments selected after the prefix has executed. Each branch of the
prefix saves its choice and the lexical environments of each selected argument. -/
inductive SuperCall where
  | forward
  | explicit (args : List Expr)
  | conditional (choice : Name) (consequent alternate : SuperCall)
inductive Target where
  | var (x : Name)
    /-- PutValue must throw TypeError. Lowering uses this for imports.
    A local constant is different: a write in its TDZ throws ReferenceError. -/
  | frozen (x : Name)
  | member (o k : Expr)
    /-- `super[k]`: the home object's prototype, read when the target is evaluated, with the active receiver. -/
  | superMember (k : Expr)
inductive PropDef where
  | init (k v : Expr)
  | method (k : Expr) (f : Func)
  | getter (k : Expr) (f : Func)
  | setter (k : Expr) (f : Func)
    /-- `__proto__: v`. -/
  | proto (v : Expr)
    /-- CopyDataProperties. Object rest omits the statically selected keys. -/
  | spread (source : Expr) (excluded : List Name := [])
inductive ClassMember where
  | method (static : Bool) (k : Expr) (f : Func)
  | getter (static : Bool) (k : Expr) (f : Func)
  | setter (static : Bool) (k : Expr) (f : Func)
    /-- A field: `init` runs with `this` the instance, or the class for a static one. -/
  | field (static : Bool) (k : Expr) (init : Expr)
  | staticBlock (body : Func)
/-- `self`: a named function expression, whose body sees its own name. -/
inductive Func where
  | mk (name : DisplayName) (kind : FuncKind) (self : Bool) (params : List Name) (body : List Stmt)
    (site : Option SourceSite := none)
    /-- Raw argument slots and the observable arity. The body starts by initializing
  the named parameters in a lexical scope around the original function body. -/
  |
  withDefaults (name : DisplayName) (kind : FuncKind) (self : Bool) (params : List Name) (arity : Nat)
    (body : List Stmt)
    (site : Option SourceSite := none)
  |
  withRest (name : DisplayName) (kind : FuncKind) (self : Bool) (fixed : List Name) (rest : Name)
    (body : List Stmt)
    (site : Option SourceSite := none)
    /-- Deferred code: creation captures `free` cells, and `invocation` says what a call does. `code` is the
  containing source unit's stable ID; `part` identifies a lexical function within it. -/
  |
  opaque (name : DisplayName) (kind : FuncKind) (self : Bool) (length code part : Nat) (free : List Name)
    (invocation : Invocation)
/-- A binding pattern initializes cells in its enclosing scope. Object properties
evaluate their keys and bind their values from left to right. -/
inductive BindingPattern where
  | name (x : Name)
  | object (properties : List (Expr × BindingPattern))
    /-- An absent entry is an elision. The optional trailing pattern receives a new array. -/
  | array (elements : List (Option BindingPattern)) (rest : Option BindingPattern)
  | defaultValue (pattern : BindingPattern) (fallback : Expr)
inductive Stmt where
  | expr (e : Expr)
    /-- `var x = e`, `let x = e`, `const x = e`; `let x;` has `e = undefined`. -/
  | decl (kind : DeclKind) (x : Name) (init : Expr)
  | bind (kind : DeclKind) (pattern : BindingPattern) (init : Expr)
    /-- `var x;` -/
  | varDecl (x : Name)
  | funDecl (f : Func)
  | ret (e : Expr)
  | ite (c : Expr) (t e : Stmt)
  | block (ss : List Stmt)
    /-- `for (init; test; update) body`. -/
  | loop (init : List Stmt) (test update : Expr) (body : Stmt) (postTest : Bool)
    /-- A switch boundary consumes an unlabeled break. Other completions leave the switch. -/
  | breakScope (body : Stmt)
  | forOf (kind : DeclKind) (pattern : BindingPattern) (source : Expr) (body : Stmt)
  | brk
  | cont
  | breakTo (label : Name)
  | continueTo (label : Name)
  | labelScope (label : Name) (body : Stmt)
  | labelContinue (label : Name) (body : Stmt)
  | throw (e : Expr)
  | tryCatch (body : Stmt) (param : Option Name) (handler : Stmt)
  | tryFinally (body : Stmt) (finalizer : Stmt)
    /-- A statement outside the model's syntax: the world runs it (`World.talk`), unless it only makes functions
  (`run`). `code` tells the world which one. It declares `decls`, and `funs` are its function declarations, each with
  its `length` and whether it can be constructed: the `k`-th is part `k` of the code, and is made when the program is
  linked. `free` are the other names of the scope around it that it can mean. The front end writes it only at the top
  level of a module, where linking makes its bindings; elsewhere only its `var` names would be bound. -/
  |
  opaque (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist) (free : List Name)
    (run : OpaqueRun)
end

structure Accessor where
  key : String
  isStatic : Bool
  getter : Option Func
  setter : Option Func

def Accessor.upsert (accessors : Array Accessor) (entry : Accessor) : Array Accessor :=
  (accessors.filter (fun accessor => accessor.key != entry.key || accessor.isStatic != entry.isStatic)).push entry

/-- The names an opaque statement can mean in the scope around it: the ones it declares, then the others. The world
is handed their bindings in this order. -/
def opaqueNames (decls : List (Name × DeclKind)) (funs : List OpaqueHoist) (free : List Name) :
    List Name :=
  decls.map (·.1) ++ (funs.map (·.1) ++ free)

/-- Original unit and lexical callable ordinal, when linked from a ranged ordinary
function. This identifies the syntax, not an allocation or a source string.
Deferred invocation IDs may use fallback numbering and are deliberately separate. -/
def Func.sourceSite : Func → Option SourceSite
  | .mk _ _ _ _ _ site | .withDefaults _ _ _ _ _ _ site | .withRest _ _ _ _ _ _ site => site
  | .opaque .. => none

def Func.display : Func → DisplayName
  | .mk n .. | .withDefaults n .. | .withRest n .. | .opaque n .. => n

/-- The name a self-named function binds, and a declaration declares. -/
def Func.name (f : Func) : Name :=
  f.display.cell

def Func.kind : Func → FuncKind
  | .mk _ k .. | .withDefaults _ k .. | .withRest _ k .. | .opaque _ k .. => k

def Func.self : Func → Bool
  | .mk _ _ s .. | .withDefaults _ _ s .. | .withRest _ _ s .. | .opaque _ _ s .. => s

/-- Modeled parameter bindings; an opaque invocation receives raw arguments instead. -/
def Func.params : Func → List Name
  | .mk _ _ _ ps _ _ | .withDefaults _ _ _ ps _ _ _ => ps
  | .withRest _ _ _ fixed rest _ _ => fixed ++ [rest]
  | .opaque .. => []

def Func.length : Func → Nat
  | .mk _ _ _ ps _ _ => ps.length
  | .withDefaults _ _ _ _ arity _ _ => arity
  | .withRest _ _ _ fixed _ _ _ => fixed.length
  | .opaque _ _ _ n .. => n

/-- Modeled statements; opaque functions dispatch to the world before this accessor is used. -/
def Func.body : Func → List Stmt
  | .mk _ _ _ _ b _ | .withDefaults _ _ _ _ _ b _ | .withRest _ _ _ _ _ b _ => b
  | .opaque .. => []

def Func.opaqueBody : Func → Option (Nat × Nat × List Name × Invocation)
  | .opaque _ _ _ _ code part free invocation => some (code, part, free, invocation)
  | .mk .. | .withDefaults .. | .withRest .. => none

/-! ## Modules -/

/-- `import { a as b } from "source"`: `names` has `(a, b)`, the name `source` exports and the local name. A bare
`import "source"` has no names. -/
structure Import where
  source : String
  names : List ESTree.ImportBinding
  deriving DecidableEq

/-- A module: its `import`s in source order, its top-level statements each with its identity, and what it exports,
`(public, local)` for `export { local as public }`. -/
structure Module where
  name : String
  imports : List Import
  body : List (Nat × Stmt)
  exports : List ESTree.ExportBinding

/-- The modules of a program and the one that is loaded first. -/
structure Program where
  entry : String
  modules : List Module

/-- The model-only module that allocates tagged template objects (`LinkedInput.installTemplates`). -/
def templateProviderName : String :=
  ":corejs:template-objects"

/-- One module and nothing else: statement `j` has the identity `j`. -/
def Program.single (ss : List Stmt) : Program where
  entry := "main"
  modules :=
    [{ name := "main", imports := [], body := (List.range ss.length).zip ss, exports := [] }]

/-- Induction on the branches alone: no `SuperCall` occurs in an argument expression that a proof descends into. -/
theorem SuperCall.branchInduction {motive : SuperCall → Prop} (forward : motive .forward)
    (explicit : ∀ args, motive (.explicit args))
    (conditional : ∀ choice yes no, motive yes → motive no → motive (.conditional choice yes no)) :
    ∀ args, motive args
  | .forward => forward
  | .explicit args => explicit args
  | .conditional choice yes no =>
    conditional choice yes no (branchInduction forward explicit conditional yes)
      (branchInduction forward explicit conditional no)

/-! ## Hoisting: which names a scope declares -/

mutual
def BindingPattern.names : BindingPattern → List Name
  | .name x => [x]
  | .object ps => objectBindingNames ps
  | .array elements rest =>
    arrayBindingNames elements ++
      (match rest with
      | none => []
      | some target => target.names)
  | .defaultValue pattern _ => pattern.names
def objectBindingNames : List (Expr × BindingPattern) → List Name
  | [] => []
  | (_, pattern) :: rest => pattern.names ++ objectBindingNames rest
def arrayBindingNames : List (Option BindingPattern) → List Name
  | [] => []
  | none :: rest => arrayBindingNames rest
  | some pattern :: rest => pattern.names ++ arrayBindingNames rest
end

mutual
/-- The `var` names of a statement: they belong to the enclosing function, through every block. -/
def Stmt.varNames : Stmt → List Name
  | .decl .var x _ => [x]
  | .bind .var pattern _ => pattern.names
  | .varDecl x => [x]
  | .ite _ t e => t.varNames ++ e.varNames
  | .block ss => varNamesOf ss
  | .loop init _ _ body _ => varNamesOf init ++ body.varNames
  | .breakScope body => body.varNames
  | .labelScope _ body | .labelContinue _ body => body.varNames
  | .forOf kind pattern _ body => (if kind == .var then pattern.names else []) ++ body.varNames
  | .tryCatch body param handler =>
    -- A var initializer may target the catch cell. Its distinct hoisted
    -- declaration is carried by a varDecl in the handler.
    body.varNames ++ handler.varNames.filter (fun x => param != some x)
  | .tryFinally body finalizer => body.varNames ++ finalizer.varNames
  | .opaque _ decls _ _ _ => decls.filterMap fun (x, kind) => if kind == .var then some x else none
  | .expr (.prim (.await (.declare .var x)) _) => [x]
  | _ => []
def varNamesOf : List Stmt → List Name
  | [] => []
  | s :: ss => s.varNames ++ varNamesOf ss
end

/-- The lexical declarations of a statement list, each with whether it can be assigned. -/
def lexDecls (ss : List Stmt) : List (Name × Bool) :=
  ss.flatMap fun
    | .decl .let_ x _ => [(x, true)]
    | .decl .const x _ => [(x, false)]
    | .bind .let_ pattern _ => pattern.names.map (·, true)
    | .bind .const pattern _ => pattern.names.map (·, false)
    | .funDecl f => [(f.name, true)]
    | .expr (.prim (.await (.declare .let_ x)) _) => [(x, true)]
    | .expr (.prim (.await (.declare .const x)) _) => [(x, false)]
    | _ => []

/-- The function declarations of a statement list: bound and initialized when the scope is entered. -/
def funDecls (ss : List Stmt) : List Func :=
  ss.filterMap fun
    | .funDecl f => some f
    | _ => none

/-- Private element installation itself completes the field definition. The hidden
name table is the destination, so there is no ordinary own property to create. -/
def Expr.installsPrivate : Expr → Bool
  | .prim (.privateSlot .addField) _ | .prim (.privateSlot .addMethod) _
  | .prim (.privateSlot .addAccessor) _ => true
  | _ => false

/-- The initializers of the fields of a class body, in order. -/
def fieldInits : List ClassMember → List Expr
  | [] => []
  | .field _ _ init :: ms => init :: fieldInits ms
  | _ :: ms => fieldInits ms

/-! ## Free names: the names of the scope around it that a piece of code can mean

A name is free in a piece of code when the code mentions it outside every scope of its own that declares it. The
scopes are the interpreter's: a function (its parameters, its `var` names, the declarations of its body, its own name
if it has one), a block, the head of a `for`, a `catch` parameter, a class that sees its name. A declaration counts
as a mention of the name it declares: it is the scope around it that holds the binding.
-/

/-- The names a statement list declares in its own scope. -/
def lexNames (ss : List Stmt) : List Name :=
  (lexDecls ss).map (·.1)

def freeFunctionNames (params : List Name) (body : List Stmt) (names : List Name) :
    List Name :=
  -- Bound once, not per name: the compiler does not hoist them out of the filter.
  let vars := varNamesOf body
  let lex := lexNames body
  names.filter fun x => !(params.contains x || vars.contains x || lex.contains x)

/-- In strict modules only an ordinary callable can introduce `arguments`. -/
def isArgumentsCell (x : Name) : Bool :=
  x == "arguments" || (x.startsWith ":local:" && x.endsWith ":arguments")

/-- The receiver binding shared by pre-super arrows, outside the source identifier namespace. -/
def derivedReceiverName : Name :=
  ":derived-this"

/-- A constructor or ordinary call owns its new target. Lexical arrows close over this cell. -/
def newTargetName : Name :=
  ":new-target"

mutual
def Expr.free : Expr → List Name
  | .undef | .null | .bool _ | .num _ | .str _ | .regexp _ | .host _ | .this => []
  | .var x => [x]
  | .func f => f.free
  | .obj props => freeProps props
  | .arr elems => freeExprs elems
  | .spreadArg source => source.free
  | .cls name self ctor members =>
    (ctor.free ++ freeMembers members).filter fun x => !(self && x == name.cell)
  | .derived name self parent members ctor =>
    ((parent.free ++ freeMembers members) ++ derivedCtorFree ctor).filter fun x =>
      !(self && x == name.cell)
  | .get o k => o.free ++ k.free
  | .chain base steps _ => base.free ++ freeChain steps
  | .getSuper k => k.free
  | .hasProp k o => k.free ++ o.free
  | .delete o k => o.free ++ k.free
  | .assign t rhs => t.free ++ rhs.free
  | .assignArray targets rhs => rhs.free ++ freeTargets targets
  | .assignOp t _ rhs => t.free ++ rhs.free
  | .assignLogical t _ rhs => t.free ++ rhs.free
  | .update t _ _ => t.free
  | .call f args => f.free ++ freeExprs args
  | .callMethod o k args => o.free ++ (k.free ++ freeExprs args)
  | .callSuper k args => k.free ++ freeExprs args
  | .new f args => f.free ++ freeExprs args
  | .prim (.await target) args => target.names ++ freeExprs args
  | .prim _ args => freeExprs args
  | .unary _ e => e.free
  | .binary _ a b => a.free ++ b.free
  | .logical _ a b => a.free ++ b.free
  | .cond c t e => c.free ++ (t.free ++ e.free)
  | .seq a b => a.free ++ b.free
def freeChain : List (ChainStep Expr) → List Name
  | [] => []
  | .guard :: steps | .boundary :: steps => freeChain steps
  | .get key :: steps => key.free ++ freeChain steps
  | .call args :: steps => freeExprs args ++ freeChain steps
def freeTargets : List (Option Target) → List Name
  | [] => []
  | none :: ts => freeTargets ts
  | some t :: ts => t.free ++ freeTargets ts
def Target.free : Target → List Name
  | .var x | .frozen x => [x]
  | .member o k => o.free ++ k.free
  | .superMember k => k.free
def PropDef.free : PropDef → List Name
  | .init k v => k.free ++ v.free
  | .method k f | .getter k f | .setter k f => k.free ++ f.free
  | .proto v | .spread v _ => v.free
def ClassMember.free : ClassMember → List Name
  | .method _ k f | .getter _ k f | .setter _ k f => k.free ++ f.free
  | .field _ k init => k.free ++ init.free
  | .staticBlock body => body.free
def freeSuperArgs : SuperCall → List Name
  | .forward => []
  | .explicit args => freeExprs args
  | .conditional choice yes no => choice :: (freeSuperArgs yes ++ freeSuperArgs no)
/-- The prefix, super arguments and remaining body share the constructor's scope.
The forwarding form checks the fresh arguments object's intrinsic iterator. -/
def derivedCtorFree : Option (List Stmt × SuperCall × Func) → List Name
  | some (before, args, .mk _ _ _ params body _) |
    some (before, args, .withDefaults _ _ _ params _ body _) =>
    freeFunctionNames (derivedReceiverName :: newTargetName :: params)
      (before ++ body) ((freeStmts before ++ freeSuperArgs args ++ freeStmts body).filter (!isArgumentsCell ·))
  | some (before, args, .withRest _ _ _ fixed rest body _) =>
    freeFunctionNames (derivedReceiverName :: newTargetName :: fixed ++ [rest])
      (before ++ body) ((freeStmts before ++ freeSuperArgs args ++ freeStmts body).filter (!isArgumentsCell ·))
  | some (before, args, .opaque ..) =>
    freeFunctionNames [] before (freeStmts before ++ freeSuperArgs args)
  | none => []
/-- The names of the scope around a function that its code can mean. -/
def Func.free : Func → List Name
  | .opaque name _ self _ _ _ free _ => free.filter fun x => !(self && x == name.cell)
  | .mk name kind self params body _ | .withDefaults name kind self params _ body _ =>
    freeFunctionNames (if self then name.cell :: params else params) body
      ((freeStmts body).filter fun x => kind.isArrow || (x != newTargetName && !isArgumentsCell x))
  | .withRest name kind self fixed rest body _ =>
    freeFunctionNames ((if self then name.cell :: fixed else fixed) ++ [rest]) body
      ((freeStmts body).filter fun x => kind.isArrow || (x != newTargetName && !isArgumentsCell x))
def BindingPattern.free : BindingPattern → List Name
  | .name x => [x]
  | .object ps => freeObjectBindings ps
  | .array elements rest =>
    freeArrayBindings elements ++
      (match rest with
      | none => []
      | some target => target.free)
  | .defaultValue pattern e => pattern.free ++ e.free
def freeObjectBindings : List (Expr × BindingPattern) → List Name
  | [] => []
  | (key, pattern) :: rest => key.free ++ pattern.free ++ freeObjectBindings rest
def freeArrayBindings : List (Option BindingPattern) → List Name
  | [] => []
  | none :: rest => freeArrayBindings rest
  | some pattern :: rest => pattern.free ++ freeArrayBindings rest
def Stmt.free : Stmt → List Name
  | .expr e | .ret e | .throw e => e.free
  | .decl _ x e => x :: e.free
  | .bind _ pattern e => pattern.free ++ e.free
  | .varDecl x => [x]
  | .funDecl f => f.name :: f.free
  | .ite c t e => c.free ++ (t.free ++ e.free)
  | .block ss =>
    let lex := lexNames ss
    (freeStmts ss).filter fun x => !lex.contains x
  | .loop init test update body _ =>
    let lex := lexNames init
    (freeStmts init ++ (test.free ++ (update.free ++ body.free))).filter fun x => !lex.contains x
  | .breakScope body => body.free
  | .labelScope _ body | .labelContinue _ body => body.free
  | .forOf kind pattern source body =>
    let own := if kind == .var then [] else pattern.names
    (source.free ++ pattern.free ++ body.free).filter fun x => !own.contains x
  | .brk | .cont | .breakTo _ | .continueTo _ => []
  | .tryCatch body param handler => body.free ++ handler.free.filter fun x => !(param == some x)
  | .tryFinally body finalizer => body.free ++ finalizer.free
  | .opaque _ decls funs free _ => opaqueNames decls funs free
def freeExprs : List Expr → List Name
  | [] => []
  | e :: es => e.free ++ freeExprs es
def freeProps : List PropDef → List Name
  | [] => []
  | p :: ps => p.free ++ freeProps ps
def freeMembers : List ClassMember → List Name
  | [] => []
  | m :: ms => m.free ++ freeMembers ms
def freeStmts : List Stmt → List Name
  | [] => []
  | s :: ss => s.free ++ freeStmts ss
end

/-- Evaluate the operand exactly once, then expand it if the source list requested iteration. -/
def Expr.argument (e : Expr) : Bool × Expr :=
  match e with
  | .spreadArg source => (true, source)
  | _ => (false, e)

@[simp]
theorem Expr.argument_free (e : Expr) : e.argument.2.free = e.free := by cases e <;> rfl

/-- The names a function's code can mean in the scope it is made in, its own name included: what it closes over. -/
def Func.closes (f : Func) : List Name :=
  if f.self then f.name :: f.free else f.free

end CoreJS

end

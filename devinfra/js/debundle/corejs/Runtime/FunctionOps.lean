module

public import CoreJS.Runtime.EvalOps

@[expose] public section

namespace CoreJS

variable {W : World}

/-- The bindings an opaque statement is handed, in the order of `opaqueNames`. -/
def opaqueCells (env : Env) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) : List (Option Addr) :=
  (opaqueNames decls funs free).map fun x => env.vars.lookup x

/-- What an opaque statement that only makes functions does: its `k`-th declaration gets a new function, part
`part + k` of the code, as a declaration with that function as its initializer would. -/
def initClosures (code : Nat) (cells : List (Option Addr)) (env : Env) :
    List (Name × DeclKind) → List OpaqueClosure → Nat → M W Unit
  | [], [], _ => pure ()
  | (x, kind) :: decls, closure :: fns, part => do
    let v ← makeOpaque code part cells (.fixed closure.name) closure.length closure.constructibility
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
            Property.data (.host (.intrinsic .«%Array.prototype.values%»)) true false true)] }

def argumentsCell (f : Func) : Option Name :=
  if f.kind.isArrow then none else (freeStmts f.body).find? isArgumentsCell

/-- Arrow functions resolve arguments through the environment captured at creation. -/
def strictArgumentsBindings (f : Func) (vs : List Val) : M W (List (Name × Binding)) := do
  if (argumentsCell f).isSome then
    let a ← alloc (strictArgumentsObject vs)
    return [((argumentsCell f).getD "arguments", { value := some (.obj a), mutable := true })]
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

/-- For a lowered [for statement](https://tc39.es/ecma262/#sec-for-statement),
the mutable lexical names of the initializer are the `perIterationBindings`
passed to [CreatePerIterationEnvironment](https://tc39.es/ecma262/#sec-createperiterationenvironment).
This copies `let` bindings before the first test and before each update.
Hoisted `var` cells are shared and `const` bindings are not copied. -/
def perIterationBindings (init : List Stmt) : List Name :=
  (lexDecls init).filterMap fun (x, mutable) => if mutable then some x else none

/-- A copy of the innermost bindings of `names`: each turn of a `for` loop has its own (`CreatePerIterationEnvironment`). -/
def copyBindings (env : Env) (names : List Name) : M W Env := do
  let s ← getState
  declare env (boundCells s env names)

end CoreJS

end

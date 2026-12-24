module

public import EsmSplit.CoreJS.Modules.ModuleInput
public import EsmSplit.ESTree.Node
import EsmSplit.CoreJS.Lowering.ESTreeName

public section

/-! Detect lexical context that must survive retaining an opaque ESTree body. -/

namespace CoreJS.OpaqueContext

open ESTree (Node)

inductive ContextFailure where
  | importExpression
  | metaProperty
  | other (reason : String)
  deriving Repr

def ContextFailure.reason : ContextFailure → String
  | .importExpression => "ImportExpression"
  | .metaProperty => "MetaProperty"
  | .other reason => reason

instance : ToString ContextFailure := ⟨ContextFailure.reason⟩

def isFunctionNode : Node → Bool
  | .expr (.function_ _) | .expr (.arrow _) | .stmt (.declaration (.function_ _)) => true
  | _ => false

private def isClassNode : Node → Bool
  | .expr (.class_ _) | .stmt (.declaration (.class_ _)) => true
  | _ => false

def isNewTarget : ESTree.Expr → Bool
  | .metaProperty meta_ property => meta_.name == "new" && property.name == "target"
  | _ => false

private def isDirectEval : ESTree.Expr → Bool
  | .call (.identifier callee) .. => (ESTreeName.identifier callee).toOption == some "eval"
  | _ => false

/-- Check what a derived constructor runs before its superclass call: the prefix, superclass arguments and
their arrows, where `this` reads the constructor's receiver cell. That cell stays in its dead zone until the
superclass call returns: reading it throws a `ReferenceError`, as the unbound `this` does. Ordinary functions,
including object methods, bind their own receiver. Without `readsReceiver` (parameter defaults, which run
before the cell exists) `this` is refused. A prefix `return` is refused outside arrows. `new.target` is the
constructor's own. -/
partial def checkBeforeSuper (allowFunctions readsReceiver : Bool) (underArrow : Bool) (n : Node) :
    Except String Unit := do
  match n with
  | .expr .this_ =>
    if readsReceiver then return
  | .expr (.function_ _) =>
    if allowFunctions then return
  | .expr e =>
    if isNewTarget e then return
  | _ => pure ()
  let kind := n.type
  if
      ["ThisExpression", "Super", "MetaProperty", "FunctionDeclaration", "ClassExpression",
              "ClassDeclaration"].contains
          kind ||
        (["ArrowFunctionExpression", "FunctionExpression"].contains kind && !allowFunctions) ||
        (kind == "ReturnStatement" && !underArrow) then
    throw s!"unsupported {kind} before super"
  if let .expr e := n then
    if isDirectEval e then
      throw "unsupported direct eval before super"
  let capturesReceiver := underArrow || n matches .expr (.arrow _)
  for child in n.children do
    checkBeforeSuper allowFunctions readsReceiver capturesReceiver child

private structure ContextQuery where
  checkPrivateNames : Bool
  wholeUnit : Bool
  moduleLocationChecked : Bool
  retainedSuperMembers : Bool
  /-- The instance private names of the enclosing classes: not context the code needs. -/
  privates : List String
  /-- The module location available to concrete lowering. -/
  location : Option ModuleInput.Location := none
  /-- Keys of import.meta known absent under the host contract. -/
  absent : List String := []
  /-- The caller lowers every function that owns a `new.target` concretely, binding the `new.target` it was invoked
  with. The world protocol does not carry one into deferred bodies. -/
  loweredNewTarget : Bool := false

/-- Where a node stands, for the `super` that `ContextQuery` admits. -/
private inductive SuperSite where
  | other
  | memberObject
  | callee

/-- Whether the nearest function boundary above, other than an arrow, is the body of a derived class's constructor. -/
private inductive CtorState where
  | none
  | derivedClassBody
  | constructorFunction
  | constructorBody
  deriving BEq

/-- The first node below that needs the source module or the method's context. `newTarget` and `derived` say
whether `new.target` and `this` here read the enclosing function's cells. `owned`: the nearest
function or class above, within the walked syntax, is a non-arrow function, whose `new.target` this is. Class
fields, static blocks and computed keys have no such function. -/
private partial def opaqueContext? (q : ContextQuery) (newTarget derived owned : Bool) (ctor : CtorState)
    (site : SuperSite) (n : Node) : Option ContextFailure := Id.run do
  if let .expr e := n then
    if (ModuleInput.absentImportMetaKey? q.absent e).isSome then return none
  if let (some _, .expr e) := (q.location, n) then
    if (ModuleInput.literalImportSpecifier e).isSome || ModuleInput.isImportMetaUrl e then
      return none
  match n with
  | .expr .this_ =>
    if derived then return some (.other "CoreJSDerivedReceiver")
  | .expr .super =>
    let retained := q.retainedSuperMembers && site matches .memberObject
    let enclosed := q.wholeUnit && site matches .callee && ctor == .constructorBody
    unless retained || enclosed do return some (.other "Super")
  | .expr (.importCall ..) =>
    unless q.moduleLocationChecked do return some .importExpression
  | .expr e@(.metaProperty ..) =>
    if newTarget && isNewTarget e then return some (.other "CoreJSNewTarget")
    unless (q.moduleLocationChecked && ModuleInput.isImportMeta e) || (q.loweredNewTarget && isNewTarget e && owned) do
      return some .metaProperty
  | .privateName name =>
    if q.checkPrivateNames && !q.privates.contains name then return some (.other "PrivateIdentifier")
  | .expr e =>
    if isDirectEval e then return some (.other "direct eval")
  | _ => pure ()
  let children := n.children
  let childCtor (child : Node) (index : Nat) : CtorState :=
    match n, ctor with
    | .expr (.class_ c), _ | .stmt (.declaration (.class_ c)), _ =>
      if c.superClass.isSome && child matches .classBody _ then .derivedClassBody else .none
    | .classBody _, .derivedClassBody => .derivedClassBody
    | .classMember (.method m), .derivedClassBody =>
      if m.kind == .constructor && !m.static && !(m.key matches .computed _) && child matches .expr (.function_ _) then
        .constructorFunction
      else .none
    -- The body comes first among a function's children.
    | .expr (.function_ _), .constructorFunction => if index == 0 then .constructorBody else .none
    -- An arrow keeps the constructor's `super(...)`.
    | .expr (.arrow _), .constructorBody => .constructorBody
    | _, .constructorBody => if isFunctionNode n || isClassNode n then .none else .constructorBody
    | _, _ => .none
  let owned' :=
    if isClassNode n then false
    else if isFunctionNode n && !(n matches .expr (.arrow _)) then true
    else owned
  let mut index := 0
  for child in children do
    let (newTarget', derived') :=
      if child matches .expr (.arrow _) then (newTarget, derived)
      else if isFunctionNode child || isClassNode child then (false, false)
      else (newTarget, derived)
    let site' : SuperSite :=
      match n with
      | .expr (.member _) => if index == 0 then .memberObject else .other
      | .expr (.call .super ..) => if index + 1 == children.size then .callee else .other
      | _ => .other
    if let some kind := opaqueContext? q newTarget' derived' owned' (childCtor child index) site' child then
      return some kind
    index := index + 1
  return none

/-- Detached bodies require their source module and method context. When the entire statement is
retained, a direct super call within the body of its own derived constructor retains its class.
`superMembers` admits `super.x` and `super[k]` for a caller whose lowering gives each method
its home object. Direct eval can refer to cells absent from the static capture list in either case. -/
def needsContext (n : Node) (privates : List String) (location : Option ModuleInput.Location) (absent : List String)
    (newTarget derived : Bool)
    (checkPrivateNames wholeUnit moduleLocationChecked superMembers loweredNewTarget : Bool) : Bool :=
  let query (wholeUnit moduleLocationChecked : Bool) : ContextQuery :=
    { checkPrivateNames, wholeUnit, moduleLocationChecked, retainedSuperMembers := superMembers, privates,
      loweredNewTarget, location, absent }
  (opaqueContext? (query false false) newTarget derived false .none .other n).isSome &&
    (!wholeUnit ||
      (opaqueContext? (query true moduleLocationChecked) newTarget derived false .none .other n).isSome)

/-- `newTarget` admits `new.target` for a caller that lowers every function owning one concretely.
`location` admits the location reads that lower concretely at that module path . -/
def needsOpaqueContext (n : Node)
    (checkPrivateNames wholeUnit moduleLocationChecked superMembers newTarget : Bool := false)
    (location : Option ModuleInput.Location := none) (absent : List String := []) : Bool :=
  needsContext n [] location absent false false checkPrivateNames wholeUnit moduleLocationChecked superMembers newTarget

/-- A deferred callable retains its home object, but the world receives neither the derived receiver
cell nor the enclosing function's new.target cell. -/
def deferredBody? (n : Node) (privates : List String) (location : Option ModuleInput.Location)
    (absent : List String) (newTarget derived checkPrivateNames : Bool) : Option ContextFailure :=
  let query : ContextQuery :=
    { checkPrivateNames, wholeUnit := false, moduleLocationChecked := false, retainedSuperMembers := true,
      privates, location, absent }
  opaqueContext? query newTarget derived false .none .other n

end CoreJS.OpaqueContext

end

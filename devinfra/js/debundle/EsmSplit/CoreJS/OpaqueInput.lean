module

public import EsmSplit.CoreJS.Lowering.FromESTree
public import EsmSplit.CoreJS.OpaqueContext
public import EsmSplit.CoreJS.StructuralRefusal
public import EsmSplit.CoreJS.Syntax
public import EsmSplit.ESTree.Syntax
public import EsmSplit.Lower

public section

/-! Build a top-level opaque statement for structural proofs from a parsed, scope-annotated source unit.
The parser and scope resolver supply identifier classifications. The caller must bind the code ID
to the same original source unit on both sides of a move and check its captures in both linked scopes. -/

namespace CoreJS.OpaqueInput

open CoreJS.LinkedBehavior
private structure Names where
  declared : Std.HashSet Name := {}
  references : Std.HashSet Name := {}
  deriving Inhabited

/-- Property spellings and labels have no scope annotation. Module variables and imported references
need actual binding cells. Ambient references stay in the code the world interprets. -/
private partial def names (n : ESTree.Node) : StateT Names (Except String) Unit := do
  if let .identifier id := n then
    if id.declares && id.binding != some .module then
      throw "module declaration lacks a module binding annotation"
    if id.declares || id.binding == some .module || id.binding == some .imported then
      let name ← ESTreeName.identifier id
      if id.declares then
        modify fun s => { s with declared := s.declared.insert name }
      else
        modify fun s => { s with references := s.references.insert name }
  else
    for child in n.children do
      names child

/-- Link function declarations with their visible arity and intrinsic prototype. -/
private def hoisted (f : ESTree.Function) : Except String OpaqueHoist := do
  let some id := f.id | throw "expected an identifier"
  let name ← FromESTree.moduleBinding id
  let arity :=
    (f.params.toList.takeWhile fun
      | .assign .. | .rest _ => false
      | _ => true).length
  return (name, arity, if f.generator then .generator f.async else if f.async then .asyncFn else .ordinary true)

/-- A module-level statement contains the method or function of every `super` and `new.target` in it, so retaining
all of it keeps their context. -/
private def needsContext (s : ESTree.Stmt) (loaderNames : Option (List Name)) : Bool :=
  OpaqueContext.needsOpaqueContext (.stmt s) (wholeUnit := true) (superMembers := true) (newTarget := true)
    (moduleLocationChecked := loaderNames.isSome)

/-- Lower executable module-body units. Static import and export syntax belongs to the module linker.
The traversal includes references from deferred code, even when the initial world step never calls it. -/
def unit (origin : Nat) (s : ESTree.Stmt) (loaderNames : Option (List Name) := none) :
    Except String Stmt := do
  if let some why := Lower.outsideModel (.statement s) then
    throw why
  if needsContext s loaderNames then
    throw "opaque unit requires source-module or method context"
  let kind := (ESTree.Node.stmt s).type
  unless
    ["VariableDeclaration", "FunctionDeclaration", "ClassDeclaration", "ExpressionStatement",
          "BlockStatement", "TryStatement", "IfStatement", "ForStatement", "ForInStatement",
          "ForOfStatement", "WhileStatement", "DoWhileStatement", "SwitchStatement",
          "LabeledStatement", "ThrowStatement", "DebuggerStatement", "EmptyStatement"].contains
      kind do
    throw s!"unsupported opaque module statement {kind}"
  let (_, scope) ← (names (.stmt s)).run {}
  let declared := (Lower.topDefs (.statement s)).eraseDups
  unless declared.Perm scope.declared.toList do
    throw "opaque declarations differ from module scope annotations"
  -- Request slots must be stable across reparsing and JSON object-field order.
  let lexical := (scope.references.toList.filter fun x => !scope.declared.contains x).mergeSort
  let free := lexical ++ loaderNames.getD []
  if let .declaration (.function_ f) := s then
    return .opaque origin [] [← hoisted f] free (.closures [])
  let declKind ←
    match s with
    | .declaration (.variable d) =>
      match d.kind with
      | .const =>
        pure DeclKind.const
      | .let_ =>
        pure .let_
      | .var =>
        pure .var
      | other =>
        throw s!"unsupported opaque declaration kind {other.toString}"
    | .declaration (.class_ _) => pure .let_
    | _ => pure .var
  return .opaque origin (declared.map (·, declKind)) [] free .world

/-- Structural lowering preserves the stable category from the exact context
check that rejects an opaque source unit. -/
def unitStructural (origin : Nat) (s : ESTree.Stmt) (loaderNames : Option (List Name) := none) :
    Except StructuralRefusal Stmt := do
  if let some why := Lower.outsideModel (.statement s) then
    throw (.unclassified why)
  if needsContext s loaderNames then
    throw (.coded .opaqueUnitContext "opaque unit requires source-module or method context")
  (unit origin s loaderNames).mapError StructuralRefusal.unclassified

end CoreJS.OpaqueInput

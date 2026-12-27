module

public import CoreJS.Lowering.ESTreeName
public import ESTree.ClassSelf
public import Std.Data.HashMap

public section

namespace CoreJS.FromESTree

open ESTree (Identifier Node)

/-- The parser numbers the whole file. A split keeps each executable unit
intact, but may move it past other binders. Canonicalize by first occurrence
inside the unit, the same partition checked by OutputCheck. -/
structure Locals where
  cells : Std.HashMap Nat (String × Name) := {}

private partial def indexCells (unit : Nat) (locals : Locals) (node : Node) : Except String Locals := do
  match node with
  | .identifier id =>
    if id.binding != some .nested then return locals
    let some b := id.binder | throw s!"nested identifier `{id.name}` has no binder"
    let name ← ESTreeName.identifier id
    if let some (spelling, _) := locals.cells[b]? then
      unless spelling == name do throw "inconsistent nested binding spelling"
      return locals
    return ⟨locals.cells.insert b (name, localCell unit locals.cells.size name)⟩
  | _ => node.children.foldlM (indexCells unit) locals

def Locals.ofNode (unit : Nat) (node : Node) : Except String Locals :=
  indexCells unit {} node

def Locals.binding (locals : Locals) (id : Identifier) : Except String Name := do
  unless id.binding == some .nested do throw "expected a function-local binding"
  let some (_, cell) := id.binder.bind (locals.cells[·]?) | throw "missing nested binding"
  return cell

/-- A declaration's inner name has no defining identifier. A named
expression's identifier already denotes its immutable inner binding. -/
def Locals.className (locals : Locals) (c : ESTree.Class) (outer : DisplayName) :
    Except String DisplayName := do
  if c.id.isNone then return outer
  let key := match outer with
    | .binding key => some key
    | _ => none
  if let some b := ESTree.ClassSelf.inner? c then
    let some (_, cell) := locals.cells[b]? | throw "missing inner class binding"
    return .scoped cell key
  return outer

private structure Uses where
  declared : Std.HashSet Nat := {}
  references : Std.HashMap Nat String := {}

/-- Exclude bindings declared by the callable or its descendants. Ordinary
functions supply their own arguments; arrows inherit the enclosing one. -/
private partial def collect (ownArguments : Bool) (uses : Uses) (node : Node) : Uses :=
  let declared := (ESTree.ClassSelf.declaredAt node).foldl (init := uses.declared) fun set id =>
    (id.binder.map set.insert).getD set
  let declared := match node with
    | .stmt (.declaration (.class_ c)) => ((ESTree.ClassSelf.inner? c).map declared.insert).getD declared
    | _ => declared
  let ownArguments := ownArguments || (node matches .expr (.function_ _) | .stmt (.declaration (.function_ _)))
  match node with
  | .identifier { binder := some b, name, .. } =>
    if ownArguments && name == "arguments" then uses
    else { uses with references := uses.references.insert b name }
  | _ => node.children.foldl (collect ownArguments) { uses with declared }

/-- Convert the frontend's ordered capture list to cells. A named function
expression captures its own immutable binding, outside its parameters. -/
def Locals.captures (locals : Locals) (f : ESTree.Function) (arrow : Bool) (names : Array String) :
    Except String (List Name) := do
  if names.isEmpty then return []
  let node := if arrow then Node.expr (.arrow f) else .expr (.function_ f)
  let uses := node.children.foldl (collect (!arrow)) {}
  let mut cells : Std.HashMap String Name := {}
  for (b, name) in uses.references do
    if uses.declared.contains b then continue
    let some (_, cell) := locals.cells[b]? | throw "missing nested capture"
    if cells.contains name then throw "ambiguous nested capture"
    cells := cells.insert name cell
  return names.toList.map fun name => cells.getD name name

/-- VarDeclaredNames under a handler do not cross a callable or a class. -/
partial def catchVar? (name : String) (node : Node) : Option Identifier :=
  match node with
  | .stmt (.declaration (.variable { kind := .var, declarations, .. })) =>
    (declarations.flatMap (·.id.bindingIds)).find? (·.name == name)
  | .stmt (.declaration (.function_ _)) | .stmt (.declaration (.class_ _)) | .expr _ => none
  | _ => node.children.findSome? (catchVar? name)

end CoreJS.FromESTree

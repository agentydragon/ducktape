module

public import EsmSplit.ESTreeSource

@[expose] public section

open ESTree

namespace ESTreeUnits

/-- One unit per declarator of a `var`, `let` or `const` list with more than one; every other statement is one unit.
A unit keeps the statement's span; each declarator keeps its own. -/
def split (statement : TopLevel) : Array TopLevel :=
  let units (d : VariableDeclaration) (wrap : VariableDeclaration → ModuleItem) :=
    if d.declarations.size > 1 && [VariableKind.var, .let_, .const].contains d.kind then
      d.declarations.map fun v => { statement with item := wrap { d with declarations := #[v] } }
    else #[statement]
  match statement.item with
  | .statement (.declaration (.variable d)) => units d (.statement <| .declaration <| .variable ·)
  | .exportNamed e@{ declaration := some (.variable d), .. } =>
    units d fun single => .exportNamed { e with declaration := some (.variable single) }
  | _ => #[statement]

/-- Source units grouped by the original statement's position in the program. -/
def byStatement (program : Program) : Except String (Array (Array TopLevel)) := do
  unless program.sourceType == .module do
    throw "expected an ESTree module Program"
  return program.body.map split

/-- Source ordinals are array indices. Splitting a declaration yields multiple
units with the original declarator nodes; every other item is returned unchanged. -/
def nodes (program : Program) : Except String (Array TopLevel) := do
  unless program.sourceType == .module do
    throw "expected an ESTree module Program"
  return program.body.flatMap split

/-- Static requests and separate export lists do not consume an executable ordinal. -/
def executableSlots (units : Array TopLevel) : Array Nat := Id.run do
  let mut slots := #[]
  for (node, i) in units.zipIdx do
    match node.item with
    | .import_ _ | .exportNamed { declaration := none, .. } => continue
    | _ => slots := slots.push i
  return slots

/-- The variable declarators of a unit, which carry their own spans. -/
def declarators (unit : TopLevel) : Array VariableDeclarator :=
  match unit.item with
  | .statement (.declaration (.variable d)) | .exportNamed { declaration := some (.variable d), .. } =>
    d.declarations
  | _ => #[]

/-- Validate source unit positions before using any ranges in the printer. Model-only ASTs
need no positions and use `nodes` directly. -/
def checkedNodes (program : Program) (source : String) : Except String (Array TopLevel) := do
  let units ← nodes program
  let offsets := ESTreeSource.ranges source
  for unit in units do
    offsets.validate unit.span
    for d in declarators unit do
      offsets.validate d.span
  return units

end ESTreeUnits

end

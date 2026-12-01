import EsmSplit.ESTreeSource

open Lean

namespace ESTreeUnits

private def replaceField (node : Json) (key : String) (value : Json) : Except String Json := do
  return .obj ((← node.getObj?).insert key value)

private def split (statement : Json) : Except String (Array Json) := do
  let exported := (← statement.getObjValAs? String "type") == "ExportNamedDeclaration"
  let declaration ←
    if exported then
      statement.getObjVal? "declaration"
    else
      pure statement
  if declaration == .null then
    return #[statement]
  if (← declaration.getObjValAs? String "type") != "VariableDeclaration" then
    return #[statement]
  let kind ← declaration.getObjValAs? String "kind"
  let declarators ← declaration.getObjValAs? (Array Json) "declarations"
  unless declarators.size > 1 && ["var", "let", "const"].contains kind do
    return #[statement]
  declarators.mapM fun d => do
      let single ← replaceField declaration "declarations" (.arr #[d])
      if exported then
        replaceField statement "declaration" single
      else
        pure single

/-- Source ordinals are array indices. A split declaration keeps the original declarator node. -/
def nodes (program : Json) : Except String (Array Json) := do
  unless (← program.getObjValAs? String "type") == "Program" do
    throw "expected an ESTree Program"
  unless (← program.getObjValAs? String "sourceType") == "module" do
    throw "expected an ESTree module Program"
  let body ← program.getObjValAs? (Array Json) "body"
  let mut units := Array.mkEmpty body.size
  for statement in body do
    for unit in (← split statement) do
      units := units.push unit
  return units

/-- Validate source unit positions before using any ranges in the printer. Model-only ASTs
need no positions and use `nodes` directly. -/
def checkedNodes (program : Json) (source : String) : Except String (Array Json) := do
  let units ← nodes program
  let offsets := ESTreeSource.ranges source
  for ast in units do
    offsets.validate ast
    let decl :=
      if (ast.getObjVal? "type").toOption == some (.str "ExportNamedDeclaration") then
        (ast.getObjVal? "declaration").toOption.getD .null
      else ast
    if let .ok ds := decl.getObjValAs? (Array Json) "declarations" then
      for d in ds do
        offsets.validate d
  return units

/-! ## The typed tree

CLEANUP(added 2026-11-30): these replace the JSON functions above, under their names, once every reader takes
`ESTree.TopLevel` units (the units-typed-end-to-end layer of the ESTree migration stack). -/

/-- One unit per declarator of a `var`, `let` or `const` list with more than one; every other statement is one unit.
A unit keeps the statement's span; each declarator keeps its own. -/
private def splitTyped (statement : ESTree.TopLevel) : Array ESTree.TopLevel :=
  let units (d : ESTree.VariableDeclaration) (wrap : ESTree.VariableDeclaration → ESTree.ModuleItem) :=
    if d.declarations.size > 1 && [ESTree.VariableKind.var, .let_, .const].contains d.kind then
      d.declarations.map fun v => { statement with item := wrap { d with declarations := #[v] } }
    else #[statement]
  match statement.item with
  | .statement (.declaration (.variable d)) => units d (.statement <| .declaration <| .variable ·)
  | .exportNamed e@{ declaration := some (.variable d), .. } =>
    units d fun single => .exportNamed { e with declaration := some (.variable single) }
  | _ => #[statement]

/-- `nodes` on the typed tree. -/
def typedNodes (program : ESTree.Program) : Except String (Array ESTree.TopLevel) := do
  unless program.sourceType == .module do
    throw "expected an ESTree module Program"
  return program.body.flatMap splitTyped

/-- The variable declarators of a unit, which carry their own spans. -/
def declarators (unit : ESTree.TopLevel) : Array ESTree.VariableDeclarator :=
  match unit.item with
  | .statement (.declaration (.variable d)) | .exportNamed { declaration := some (.variable d), .. } =>
    d.declarations
  | _ => #[]

/-- `checkedNodes` on the typed tree. -/
def typedCheckedNodes (program : ESTree.Program) (source : String) : Except String (Array ESTree.TopLevel) := do
  let units ← typedNodes program
  let offsets := ESTreeSource.ranges source
  for unit in units do
    offsets.validateSpan unit.span
    for d in declarators unit do
      offsets.validateSpan d.span
  return units

end ESTreeUnits

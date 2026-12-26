module

public import Checker.Graph.PinnedUnit
public import OperationLog.Operation
public import CoreJS.Syntax.Fragment
public import CoreJS.Modules.ModuleLocation
public import CoreJS.Syntax.PrimitiveRhs
public import CoreJS.Syntax.StatementSummary
public import ESTree.Scan
public import SplitPlan.ModulePath

public section

open Debundle.Request

/-!
# Move requests

A move extracts units of a source module, named by their original statement
ordinals, into a new module. `GraphState.apply` plans and checks each move.
-/

namespace Debundle.Checker

open CoreJS

private def primitiveConst : CoreJS.Stmt → Bool
  | .decl .const _ value => (PrimitiveRhs.check (fun _ => true) value).isSome
  | _ => false

/-- A function declaration only runs at link time, concrete or opaque body alike.
`checkMoveSchedule` compares the linked closures, including an opaque body's code
identity and captured cells, and the output check compares its reparsed syntax. -/
private def hoistedDeclarationKind : FuncKind → Bool
  | .normal | .asyncFn | .generator | .asyncGenerator => true
  | _ => false

private def movableDeclaration : CoreJS.Stmt → Bool
  | .varDecl _ => true
  -- A declaration that lowers concretely is one unit of the linked schedule,
  -- whatever its initializer calls or constructs. Class declarations and class
  -- expressions alike: heritage, computed keys, static fields and blocks run
  -- while the unit runs. The schedule check keeps it in source order relative
  -- to every non-inert unit or proves each exchange, so an effectful
  -- initializer (`new C()`, an object literal that calls, a static block)
  -- moves only where its order is kept. A destructuring declaration is
  -- likewise one unit, binding all of its names together.
  | .decl _ _ _ | .bind _ _ _ => true
  | .funDecl fn => hoistedDeclarationKind fn.kind
  | .opaque _ [(_, .const)] [] _ .world => true
  -- An opaque `if`, block, `try` or loop is one world request with every name it
  -- can mean; each `var` it declares is a module cell that moves with it.
  | .opaque _ decls [] _ .world => decls.all (·.2 == .var)
  -- Concretely lowered control flow (`switch`, a labeled statement, `throw`) is
  -- one schedule unit like an expression statement. Modules are strict, so a
  -- function declared in a nested block stays block-scoped (no Annex B hoisting).
  | .ite .. | .block _ | .loop .. | .breakScope _ | .labelScope .. | .labelContinue .. |
    .tryCatch .. | .tryFinally .. | .forOf .. | .throw _ => true
  | stmt => primitiveConst stmt

def summarizeUnit (exports : List (Name × Name)) (node : ESTree.TopLevel) (stmt : CoreJS.Stmt) :
    SplitPlan.UnitSummary :=
  -- Every lowered unit may stay in place, concrete or opaque. The footprint
  -- only guides planning: the linked schedule check proves each placement.
  let summary := OrderPreservingSplit.summarizeStmt exports stmt
  let writes := ESTree.Scan.analyzeTop node.item
  let assigned := (writes.assignedEager ++ writes.assignedLazy).toList
  let hoisted := !stmt.unhoisted
  { summary with
    eager := if hoisted then [] else summary.eager
    lazy := if hoisted then summary.eager else summary.lazy
    assigns := (assigned.filter stmt.free.contains).eraseDups
    hoisted := hoisted
    effect := !stmt.inert }

def placement (program : Program) (operation : MoveOperation) : SplitPlan.ModuleAssignment :=
  { entry := program.entry
    modules := (program.modules.map fun m =>
      let remaining := m.body.filterMap fun (id, _) =>
        if m.name == operation.source && operation.units.contains id then none
        else some id
      (m.name, remaining)) ++ [(operation.target, operation.units)] }

def _root_.Debundle.Request.MoveOperation.importPriority (operation : MoveOperation) (program : Program) (name : String) : List String :=
  if name == operation.target then operation.importOrder.order
  else ((program.find name).map fun prior => prior.imports.map (·.source)).getD []

/-- Only the parsed syntax and deployment location determine these tests.
The owner and lowered statement are still read from the current layout. -/
structure SelectionSyntax where
  defaultExpr : Bool := false
  locationDependent : Bool := false
  relocatable : Bool := false
  expression : Bool := false

def SelectionSyntax.ofRow (origin : ModuleInput.Location) (shared : List SharedMeta)
    (row : ESTree.TopLevel) : SelectionSyntax :=
  let node := ESTree.Node.ofModuleItem row.item
  let dependent := ModuleLocation.dependent shared node
  { defaultExpr := ESTree.Scan.isDefaultExpression row.item
    locationDependent := dependent
    relocatable := dependent && ModuleLocation.relocatable shared origin node
    expression := row.item matches .statement (.expression ..) }

/-- A lazy row table tied to the source nodes and the location assumptions of this file. -/
structure SelectionRows (nodes : Option (Array ESTree.TopLevel)) (origin : ModuleInput.Location)
    (shared : List SharedMeta) where
  atUnit : Nat → Option SelectionSyntax
  correct : ∀ i, atUnit i = (nodes.bind fun ns => ns[i]?).map (SelectionSyntax.ofRow origin shared)

def SelectionRows.prepare (nodes : Array ESTree.TopLevel) (origin : ModuleInput.Location)
    (shared : List SharedMeta) : SelectionRows (some nodes) origin shared :=
  let rows := nodes.map fun row => Thunk.mk fun _ => SelectionSyntax.ofRow origin shared row
  ⟨fun i => rows[i]?.map Thunk.get, by
    intro i
    simp [rows, Array.getElem?_map, Option.map_map, Function.comp_def] <;> rfl⟩

/-- Check statements by their original file ordinals. The caller supplies the
owner lookup for this point in the sequence of moves. -/
def _root_.Debundle.Request.MoveOperation.checkUnits (operation : MoveOperation) (lookup : Nat → Except String CoreJS.Stmt)
    (origin : ModuleInput.Location) (sourceNodes : Option (Array ESTree.TopLevel)) (shared : List SharedMeta)
    (prepared : Option (SelectionRows sourceNodes origin shared)) : Except String Unit := do
  unless operation.units.Nodup do
    throw "the operation selects a unit more than once"
  unless !operation.units.isEmpty do
    throw "the operation must select at least one unit"
  for unit in operation.units do
    let stmt ← lookup unit
    let row := match prepared with
      | some rows => rows.atUnit unit
      | none => (sourceNodes.bind fun nodes => nodes[unit]?).map (SelectionSyntax.ofRow origin shared)
    if row.any (·.defaultExpr) then
      throw s!"default export expression at unit {unit} must stay in its original module"
    if row.any (fun r => r.locationDependent && !(r.relocatable && !stmt matches .opaque ..)) then
      let hint := (do let nodes ← sourceNodes; pinnedHint shared origin nodes (← nodes[unit]?)).getD ""
      throw s!"unit {unit} uses import() or import.meta and must stay in its original module{hint}"
    let movable : Bool := if sourceNodes.isSome then movableDeclaration stmt || row.any (·.expression)
      else primitiveConst stmt
    unless movable do
      throw s!"unsupported unit {unit}: expected a supported declaration or top-level statement"

/-- `origin` describes the location of the original module that `sourceNodes` come from. -/
def _root_.Debundle.Request.MoveOperation.checkSelection (operation : MoveOperation) (program : Program) (origin : ModuleInput.Location)
    (sourceNodes : Option (Array ESTree.TopLevel)) (shared : List SharedMeta)
    (prepared : Option (SelectionRows sourceNodes origin shared) := none) : Except String Unit := do
  let some source := program.find operation.source
    | throw s!"the operation source `{operation.source}` does not name a current module"
  unless (program.find operation.target).isNone do
    throw s!"the operation target `{operation.target}` must be a new module"
  operation.checkUnits (fun unit => do
    let some stmt := source.body.lookup unit |
      match program.modules.find? (fun m => m.body.any (·.1 == unit)) with
      | some owner => throw s!"source unit {unit} belongs to `{owner.name}`, not `{source.name}`"
      | none => throw s!"unknown source unit {unit}"
    return stmt) origin sourceNodes shared prepared

def _root_.Debundle.Request.MoveOperation.checkImportOrder (operation : MoveOperation) (target : CoreJS.Module) :
    Except String Unit := do
  let dependencies := target.imports.map (·.source)
  unless dependencies == operation.importOrder.order do
    throw s!"dependency import order for `{target.name}` must list exactly {dependencies}"

end Debundle.Checker

end

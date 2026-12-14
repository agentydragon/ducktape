module

public import Operations.Schedule
public import EsmSplit.CoreJS.OrderPreservingSplit
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.ModuleLocation
public import EsmSplit.CoreJS.PrimitiveRhs
public import EsmSplit.Lower
public import EsmSplit.ModulePath

public section

/-!
# Move requests

A move extracts units of a source module, named by their original statement
ordinals, into a new module. `GraphState.apply` plans and checks each move.
-/

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior

/-- How a move's target orders its static imports (README § Import order). -/
inductive ImportOrder where
  /-- Checked once, when the target is created: exactly its dependencies, in order. -/
  | exact (order : List String)
  /-- The target's declared import list, part of the layout: kept with the module and checked
  after every graph operation (`GraphPart.declared`). Entries it does not read are bare imports. -/
  | declared (order : List String)
  deriving Repr, DecidableEq

def ImportOrder.order : ImportOrder → List String
  | .exact order | .declared order => order

structure MoveOperation where
  source : String
  target : String
  units : List Nat
  importOrder : ImportOrder := .exact []
  deriving Repr, DecidableEq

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

private def expressionStatement (nodes : Array ESTree.TopLevel) (id : Nat) : Bool :=
  nodes[id]?.any (·.item matches .statement (.expression ..))

def summarizeUnit (exports : List (Name × Name)) (node : ESTree.TopLevel) (stmt : CoreJS.Stmt) :
    EsmSplit.UnitSummary :=
  -- Every lowered unit may stay in place, concrete or opaque. The footprint
  -- only guides planning: the linked schedule check proves each placement.
  let summary := OrderPreservingSplit.summarizeStmt exports stmt
  let writes := Lower.analyzeTop node.item
  let assigned := (writes.assignedEager ++ writes.assignedLazy).toList
  let hoisted := !stmt.unhoisted
  { summary with
    eager := if hoisted then [] else summary.eager
    lazy := if hoisted then summary.eager else summary.lazy
    assigns := (assigned.filter stmt.free.contains).eraseDups
    hoisted := hoisted
    effect := !stmt.inert }

def placement (program : Program) (operation : MoveOperation) : EsmSplit.ModuleAssignment :=
  { entry := program.entry
    modules := (program.modules.map fun m =>
      let remaining := m.body.filterMap fun (id, _) =>
        if m.name == operation.source && operation.units.contains id then none
        else some (UnitRef.stmt id)
      (m.name, remaining)) ++ [(operation.target, operation.units.map .stmt)] }

def MoveOperation.importPriority (operation : MoveOperation) (program : Program) (name : String) : List String :=
  if name == operation.target then operation.importOrder.order
  else ((program.find name).map fun prior => prior.imports.map (·.source)).getD []

/-- Retrying is only worthwhile below equal runs. Keep the whole checked result,
including its layout and diagnostics, and prefer the original plan on ties. -/
def preferRequests {ε α : Type} (strength : α → Strength) (bothFailed : ε → ε → ε) (first : Except ε α)
    (retry : Unit → Option (Except ε α)) : Except ε α :=
  match first with
  | .ok a =>
    if strength a = .allOutcomes then first
    else match retry () with
      | some (.ok b) =>
        if (strength a).meet (strength b) ≠ strength b then .ok b else first
      | _ => first
  | .error plain =>
    match retry () with
    | some (.ok b) => .ok b
    | some (.error retained) => .error (bothFailed plain retained)
    | none => first

theorem preferRequests_checked {ε α : Type} {strength : α → Strength} {first : Except ε α}
    {retry : Unit → Option (Except ε α)} {chosen : α} {bothFailed : ε → ε → ε}
    (ok : preferRequests strength bothFailed first retry = .ok chosen) :
    first = .ok chosen ∨ retry () = some (.ok chosen) := by
  unfold preferRequests at ok
  repeat' first | contradiction | split at ok
  all_goals first | exact .inl ok | cases ok; exact .inr (by assumption)

/-- `origin` describes the location of the original module that `sourceNodes` come from. -/
def MoveOperation.checkSelection (operation : MoveOperation) (program : Program) (origin : ModuleInput.Location)
    (sourceNodes : Option (Array ESTree.TopLevel)) (absent : List String) : Except String Unit := do
  let some source := program.find operation.source
    | throw s!"the operation source `{operation.source}` does not name a current module"
  unless (program.find operation.target).isNone do
    throw s!"the operation target `{operation.target}` must be a new module"
  unless operation.units.Nodup do
    throw "the operation selects a unit more than once"
  unless !operation.units.isEmpty do
    throw "the operation must select at least one unit"
  for unit in operation.units do
    let some stmt := source.body.lookup unit |
      match program.modules.find? (fun m => m.body.any (·.1 == unit)) with
      | some owner => throw s!"source unit {unit} belongs to `{owner.name}`, not `{source.name}`"
      | none => throw s!"unknown source unit {unit}"
    if sourceNodes.any (fun nodes => nodes[unit]?.any (Lower.isDefaultExpression ·.item)) then
      throw s!"default export expression at unit {unit} must stay in its original module"
    if sourceNodes.any (fun nodes => nodes[unit]?.any fun node =>
        let n := ESTree.Node.ofModuleItem node.item
        ModuleLocation.dependent absent n &&
          !(ModuleLocation.relocatable absent origin n && !stmt matches .opaque ..)) then
      throw s!"unit {unit} uses import() or import.meta and must stay in its original module"
    let movable := match sourceNodes with
      | some nodes => movableDeclaration stmt || expressionStatement nodes unit
      | none => primitiveConst stmt
    unless movable do
      throw s!"unsupported unit {unit}: expected a supported declaration or top-level statement"

def MoveOperation.checkImportOrder (operation : MoveOperation) (target : CoreJS.Module) :
    Except String Unit := do
  let dependencies := target.imports.map (·.source)
  unless dependencies == operation.importOrder.order do
    throw s!"dependency import order for `{target.name}` must list exactly {dependencies}"

end EsmSplit.Approaches.Operations

end

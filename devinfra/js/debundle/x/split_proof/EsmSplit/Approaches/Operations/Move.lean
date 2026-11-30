import EsmSplit.Approaches.Operations.Hoisted
import EsmSplit.CoreJS.AuthenticatedSource
import EsmSplit.CoreJS.CheckedMoveSplit
import EsmSplit.CoreJS.CheckedSplit
import EsmSplit.CoreJS.IndexedInlineConstructor
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.ModuleLocation
import EsmSplit.CoreJS.PrimitiveRhs
import EsmSplit.Lower
import EsmSplit.ModulePath

/-!
# Operation-driven CoreJS moves

Moves extract lexical bindings and functions into new modules. Unit identities
are the original statement ordinals. Each move changes ownership in the
current graph, then checks the resulting cumulative placement against the
original import-free module. The target's imports follow the requested order.
-/

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior

structure MoveOperation where
  source : String
  target : String
  units : List Nat
  importOrder : List String := []
  deriving Repr, DecidableEq

structure Transition (source : Program) where
  output : Program
  preserves : NormalEquivalent (fun _ => True) source output

private structure IndexedBaseline (baseline : Program) where
  source : AuthenticatedSource.IndexedSource
  sourceEq : source.program = baseline
  bundle : EsmSplit.Bundle

structure ProvenCoreJS where
  private mk ::
  baseline : Program
  program : Program
  preserves : NormalEquivalent (fun _ => True) baseline program
  private indexed : Option (IndexedBaseline baseline) := none

theorem normalEquivalent_trans {worlds : World → Prop} {a b c : Program}
    (ab : NormalEquivalent worlds a b) (bc : NormalEquivalent worlds b c) :
    NormalEquivalent worlds a c := by
  intro world allowed final
  exact (ab world allowed final).trans (bc world allowed final)

private theorem normalEquivalent_symm {worlds : World → Prop} {a b : Program}
    (ab : NormalEquivalent worlds a b) : NormalEquivalent worlds b a :=
  fun world allowed final => (ab world allowed final).symm

def initial (program : Program) : ProvenCoreJS :=
  { baseline := program
    program
    preserves := by
      intro world _ final
      rfl }

private def primitiveConst : CoreJS.Stmt → Bool
  | .decl .const _ value => (PrimitiveRhs.check (fun _ => true) value).isSome
  | _ => false

/-- A function declaration only runs at link time, concrete or opaque body alike.
`checkHoistedMove` compares the linked closures, including an opaque body's code
identity and captured cells, and the output check compares its reparsed syntax. -/
private def hoistedDeclarationKind : FuncKind → Bool
  | .normal | .asyncFn | .generator | .asyncGenerator => true
  | _ => false

private def movableDeclaration : CoreJS.Stmt → Bool
  | .varDecl _ | .decl .var _ _ => true
  -- A class definition may only allocate: fixed keys, no static blocks, static
  -- initializers that only allocate or read bindings, and a heritage that does
  -- so or reads a global. The checked linked schedule proves each move.
  | .decl .let_ _ value@(.cls ..) => value.allocOnly
  | .decl .let_ _ (.derived _ _ parent members _) =>
    (parent.allocOnly || parent matches .prim (.globalRef _) []) && allocOnlyClassMembers members
  | .decl _ _ (.cls ..) | .decl _ _ (.derived ..) => false
  -- Any other declaration that lowers concretely is one unit of the linked
  -- schedule, whatever its initializer calls or constructs. The schedule check
  -- keeps it in source order relative to every non-inert unit or proves each
  -- exchange, so an effectful initializer (`new C()`, an object literal that
  -- calls) moves only where its order is kept. Destructuring (`.bind`) stays:
  -- the planner cannot yet extract a pattern declaration.
  | .decl _ _ _ => true
  | .funDecl fn => hoistedDeclarationKind fn.kind
  | .opaque _ [(_, .const)] [] _ .world => true
  | .opaque _ decls@(_ :: _) [] _ .world => decls.all (·.2 == .var)
  | stmt => primitiveConst stmt

private def expressionStatement (nodes : Array Lean.Json) (id : Nat) : Bool :=
  nodes[id]?.any fun node => Lower.typ node == "ExpressionStatement"

def summarizeUnit (exports : List (Name × Name)) (id : Nat) (node : Lean.Json) (stmt : CoreJS.Stmt) :
    Except String EsmSplit.Stmt := do
  -- A graph keeps a unit that uses `import()` or `import.meta` opaque, in its
  -- original module. Any other variable declaration stays in place when it
  -- cannot move: the linked schedule check orders moves around it.
  let retained := ModuleLocation.dependent node || match stmt with
    | .opaque _ decls [] _ .world => decls.all (·.2 == .var)
    | _ => ["ClassDeclaration", "ExpressionStatement", "VariableDeclaration"].contains (Lower.typ node)
  unless movableDeclaration stmt || retained || Lower.isDefaultExpression node do
    throw s!"unsupported source unit {id}: expected a supported declaration or retained statement"
  let summary := CheckedSplit.summarizeStmt exports stmt
  let writes := Lower.analyzeTop node
  let assigned := (writes.assignedEager ++ writes.assignedLazy).toList
  let hoisted := !stmt.unhoisted
  return { summary with
    eager := if hoisted then [] else summary.eager
    lazy := if hoisted then summary.eager else summary.lazy
    assigns := (assigned.filter stmt.free.contains).eraseDups
    hoisted := hoisted
    effect := !stmt.inert }

def initialDecoded (decoded : LinkedInput.DecodedSource) : Except String ProvenCoreJS := do
  unless decoded.source.imports.isEmpty do
    throw "checked construction requires an import-free original"
  unless !decoded.hasTemplates do
    throw "checked construction does not install template objects"
  -- Only literal and alias declarations use the commuting-move proof.
  if decoded.localExports.isEmpty && !decoded.nodes.any Lower.isDefaultExpression &&
      decoded.source.body.all (CheckedMoveSplit.simpleConst ∘ Prod.snd) then
    return initial decoded.program
  let source ← AuthenticatedSource.checkIndexedSource decoded
  let listed := source.localExports.flatMap (·.names)
  let inlineNames := source.source.exports.filter fun pair => !listed.contains pair
  let bundle ← source.sourceItems.mapM fun item => do
    let .executable id stmt := item | match item with
      | .localExport row =>
        -- A specifier needs its binding for linking but never reads its value.
        let footprint := row.footprint ""
        return { footprint with eager := [], lazy := footprint.eager }
      | _ => throw s!"unsupported omitted source node {item.ordinal}"
    let some node := decoded.nodes[id]? | throw s!"missing source unit {id}"
    summarizeUnit inlineNames id node stmt
  return { initial source.program with indexed := some ⟨source, rfl, bundle⟩ }

def placement (program : Program) (operation : MoveOperation) : EsmSplit.Spec :=
  { entry := program.entry
    modules := (program.modules.map fun m =>
      let remaining := m.body.filterMap fun (id, _) =>
        if m.name == operation.source && operation.units.contains id then none
        else some (Selector.stmt id)
      (m.name, remaining)) ++ [(operation.target, operation.units.map .stmt)] }

def MoveOperation.importPriority (operation : MoveOperation) (program : Program) (name : String) : List String :=
  if name == operation.target then operation.importOrder
  else ((program.find name).map fun prior => prior.imports.map (·.source)).getD []

private def planMove (program : Program) (operation : MoveOperation) (spec : EsmSplit.Spec)
    (bundle : EsmSplit.Bundle) : EsmSplit.Plan :=
  let plan := EsmSplit.mkPlan bundle spec
  { plan with mods := plan.mods.map fun m =>
      let priority := operation.importPriority program m.name
      { m with imports := EsmSplit.sortBy (fun entry => priority.idxOf entry.1) m.imports } }

private def retainEntryRequests (program : Program) (plan : EsmSplit.Plan) : EsmSplit.Plan :=
  let priority := ((program.find program.entry).map (·.imports.map (·.source))).getD []
  { plan with mods := plan.mods.map fun m =>
      if m.name != program.entry then m
      else
        let retained := priority.filterMap fun source =>
          if m.imports.any (·.1 == source) then none else some (source, [])
        { m with imports := EsmSplit.sortBy (fun entry => priority.idxOf entry.1) (m.imports ++ retained) } }

/-- An import of a module that has not finished evaluating when its importer
runs: the planned graph has a cycle through that edge. -/
private def cycleEdge? (plan : EsmSplit.Plan) : Option (String × String) :=
  let order := plan.evalOrder
  plan.mods.findSome? fun m =>
    (m.imports.find? fun (dep, _) => order.idxOf m.name ≤ order.idxOf dep).map fun (dep, _) => (m.name, dep)

private def checkPlanSchedule {baseline : Program} (indexed : IndexedBaseline baseline)
    (spec : EsmSplit.Spec) (plan : EsmSplit.Plan) : Except String (Transition baseline) := do
  let hasHoists := indexed.source.source.body.any fun (_, stmt) => !stmt.unhoisted
  let significant : Nat × CoreJS.Stmt → Option Nat := fun (id, stmt) =>
    if hasHoists && stmt.inert then none else some id
  let originalOrder := indexed.source.source.body.filterMap significant
  let candidateOrder := plan.execOrder.filter fun id => originalOrder.contains id
  let orderChanged := candidateOrder != originalOrder
  -- The operation fixes the target's import order. Evaluate that graph to
  -- obtain the module order, then check the placement against the original rows.
  let spec := { spec with sequential := true, order := plan.evalOrder.filter (· != spec.entry) }
  -- The inline-declaration proof retains every nondeclaration in the entry.
  let movedExpression := plan.mods.any fun m =>
    m.name != plan.entry && m.stmts.any (expressionStatement indexed.source.nodes)
  if orderChanged || hasHoists || movedExpression || !indexed.source.localExports.isEmpty then
    EsmSplit.validateModulePaths (plan.mods.map (·.name))
    -- The actual linked schedule below discharges ordering, including effects
    -- and eager reads. The planner still checks placement, scope and coverage.
    unless EsmSplit.ValidWithOrder indexed.bundle spec plan True do
      throw "plan failed the placement, linkage or scope checks"
    let output := splitProgramIndexed indexed.source.source.body indexed.bundle plan
    let ⟨_, preserves⟩ ← checkHoistedMove indexed.source.program output (allowInitializerSwap := orderChanged)
    return { output, preserves := indexed.sourceEq ▸ preserves }
  else
    let built ← IndexedInlineConstructor.constructWithPlan indexed.source indexed.bundle spec plan
    return {
      output := built.program
      preserves := by
        apply normalEquivalent_of_bounded
        intro world _ fuel final
        have sourceRun := congrArg (runProgram world fuel) indexed.sourceEq
        rw [sourceRun.symm.trans (built.allOutcomes world fuel)] }

private def checkIndexedPlan {baseline : Program} (indexed : IndexedBaseline baseline)
    (spec : EsmSplit.Spec) (plan : EsmSplit.Plan) : Except String (Transition baseline) := do
  for module in plan.mods do
    for id in module.stmts do
      for name in (indexed.bundle.stmt id).assigns do
        unless module.declares indexed.bundle name do
          throw s!"unit {id} would introduce an assignment to imported binding {name}"
  -- Some cyclic plans pass (a hoisted function reading an already exported
  -- binding), so a cycle alone is not refused. A refused cyclic plan names the
  -- cycle first: it makes the entry export a moved unit's capture or runs a
  -- module before a dependency, which the checks below report only as effects.
  (checkPlanSchedule indexed spec plan).mapError fun why =>
    match cycleEdge? plan with
    | some (importer, dep) => s!"move would create an import cycle between {importer} and {dep}; {why}"
    | none => why

private def checkIndexedMove {baseline : Program} (indexed : IndexedBaseline baseline)
    (program : Program) (operation : MoveOperation) (spec : EsmSplit.Spec) :
    Except String (Transition baseline) := do
  -- A list stays in the public entry even if all of its declarations move.
  let spec := { spec with modules := spec.modules.map fun (owner, selectors) =>
    (owner, if owner == spec.entry then selectors ++ indexed.source.localExports.map (fun row => .stmt row.ordinal)
      else selectors) }
  let plan := planMove program operation spec indexed.bundle
  match checkIndexedPlan indexed spec plan with
  | .ok result => return result
  | .error reason =>
    -- The last named use may have moved to a later worker. Keep the earlier
    -- entry request as a side-effect import when it gives a different schedule.
    let retained := retainEntryRequests program plan
    if retained.execOrder == plan.execOrder then throw reason
    (checkIndexedPlan indexed spec retained).mapError (fun _ => reason)

def MoveOperation.checkSelection (operation : MoveOperation) (program : Program) (sourceNodes : Option (Array Lean.Json)) :
    Except String Unit := do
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
    if sourceNodes.any (fun nodes => nodes[unit]?.any Lower.isDefaultExpression) then
      throw s!"default export expression at unit {unit} must stay in its original module"
    if sourceNodes.any (fun nodes => nodes[unit]?.any ModuleLocation.dependent) then
      throw s!"unit {unit} uses import() or import.meta and must stay in its original module"
    let movable := match sourceNodes with
      | some nodes => movableDeclaration stmt || expressionStatement nodes unit
      | none => primitiveConst stmt
    unless movable do
      if sourceNodes.any (fun nodes => nodes[unit]?.any (Lower.typ · == "ClassDeclaration")) then
        throw s!"unsupported class at unit {unit}: its definition must only allocate (fixed keys, no static blocks, static initializers that only allocate or read bindings, and a heritage that does so or reads a global)"
      throw s!"unsupported unit {unit}: expected a supported declaration or top-level expression statement"

def MoveOperation.checkImportOrder (operation : MoveOperation) (target : CoreJS.Module) :
    Except String Unit := do
  let dependencies := target.imports.map (·.source)
  unless dependencies == operation.importOrder do
    throw s!"dependency import order for `{target.name}` must list exactly {dependencies}"

private def checkedMove (state : ProvenCoreJS) (operation : MoveOperation) :
    Except String (Transition state.program) := do
  operation.checkSelection state.program (state.indexed.map (·.source.nodes))
  let spec := placement state.program operation
  let denseMove (_ : Unit) : Except String (Transition state.baseline) := do
    let built ← CheckedMoveSplit.checkPlannedMoveSplit state.baseline spec .normalCompletion
      (planMove state.program operation spec)
    return ({ output := built.program, preserves := built.sound.2.2 } : Transition state.baseline)
  let result : Transition state.baseline ←
    match state.indexed with
    | none => denseMove ()
    | some indexed => do
      if !indexed.source.localExports.isEmpty &&
          indexed.source.source.body.all (CheckedMoveSplit.simpleConst ∘ Prod.snd) then
        match denseMove () with
        | .ok built => pure built
        | .error _ => checkIndexedMove indexed state.program operation spec
      else
        checkIndexedMove indexed state.program operation spec
  let some target := result.output.find operation.target
    | throw "the checked placement is missing the target module"
  operation.checkImportOrder target
  -- Both placements have been checked against the same baseline. Reverse the
  -- current state's proof to obtain the current-to-next transition.
  return {
    output := result.output
    preserves := normalEquivalent_trans (normalEquivalent_symm state.preserves) result.preserves }

def apply (source : Program) (operation : MoveOperation) :
    Except String (Transition source) :=
  checkedMove (initial source) operation

def applyChecked (state : ProvenCoreJS) (operation : MoveOperation) :
    Except String ProvenCoreJS := do
  let transition ← checkedMove state operation
  return {
    baseline := state.baseline
    indexed := state.indexed
    program := transition.output
    preserves := normalEquivalent_trans state.preserves transition.preserves }

theorem acceptedTransitionPreserves (state : ProvenCoreJS) (transition : Transition state.program) :
    NormalEquivalent (fun _ => True) state.baseline transition.output :=
  normalEquivalent_trans state.preserves transition.preserves

end EsmSplit.Approaches.Operations

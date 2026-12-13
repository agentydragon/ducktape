module

public import Operations.Schedule
public import EsmSplit.CoreJS.AuthenticatedSource
public import EsmSplit.CoreJS.CommutingMoveSplit
public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.OrderPreservingSplit
public import EsmSplit.CoreJS.PlacementConstructor
public import EsmSplit.CoreJS.LinkedInput
public import EsmSplit.CoreJS.ModuleLocation
public import EsmSplit.CoreJS.PrimitiveRhs
public import EsmSplit.Lower
public import EsmSplit.ModulePath

public section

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

/-- Each transition relates the baseline directly to the new layout. -/
structure Transition (promises : List HostPromise) (source : Program) where
  output : Program
  proof : MoveProof promises source output
  allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none

theorem Transition.preserves {promises : List HostPromise} {source : Program}
    (t : Transition promises source) : Preserves (HostPromise.Worlds promises) source t.output :=
  t.proof.holds.preserves

private structure IndexedBaseline (baseline : Program) where
  source : AuthenticatedSource.IndexedSource
  sourceEq : source.program = baseline
  bundle : EsmSplit.Bundle

structure ProvenCoreJS where
  private mk ::
  /-- The host promises in force, fixed for the whole operation log. -/
  promises : List HostPromise
  baseline : Program
  program : Program
  /-- What the last check established against the baseline. -/
  proof : MoveProof promises baseline program
  allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none
  private indexed : Option (IndexedBaseline baseline) := none
  private emptyMap : Bool := false

def ProvenCoreJS.strength (state : ProvenCoreJS) : Strength := state.proof.strength

theorem ProvenCoreJS.holds (state : ProvenCoreJS) :
    state.strength.Holds (HostPromise.Worlds state.promises) state.baseline state.program :=
  state.proof.holds

theorem ProvenCoreJS.preserves (state : ProvenCoreJS) :
    Preserves (HostPromise.Worlds state.promises) state.baseline state.program :=
  state.holds.preserves

def initial (promises : List HostPromise) (program : Program) : ProvenCoreJS :=
  { promises
    baseline := program
    program
    proof := .behavioral .runs (Strength.Holds.refl .runs _ program) }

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

/-- A unit that is not a declaration, inline export or default export. -/
private def plainStatement (nodes : Array ESTree.TopLevel) (id : Nat) : Bool :=
  nodes[id]?.any fun node =>
    !(node.item matches .statement (.declaration _) | .exportNamed _ | .exportDefault _)

def summarizeUnit (exports : List (Name × Name)) (node : ESTree.TopLevel) (stmt : CoreJS.Stmt) :
    EsmSplit.Stmt :=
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

def initialDecoded (promises : List HostPromise) (decoded : LinkedInput.DecodedSource)
    (emptyMap := false) : Except String ProvenCoreJS := do
  unless decoded.source.imports.isEmpty do
    throw "checked construction requires an import-free original"
  unless !decoded.hasTemplates do
    throw "checked construction does not install template objects"
  -- Only literal and alias declarations use the commuting-move proof.
  if decoded.localExports.isEmpty && !decoded.nodes.any (Lower.isDefaultExpression ·.item) &&
      decoded.source.body.all (CommutingMoveSplit.simpleConst ∘ Prod.snd) then
    return initial promises decoded.program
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
    return summarizeUnit inlineNames node stmt
  return { initial promises source.program with indexed := some ⟨source, rfl, bundle⟩, emptyMap }

def placement (program : Program) (operation : MoveOperation) : EsmSplit.Spec :=
  { entry := program.entry
    modules := (program.modules.map fun m =>
      let remaining := m.body.filterMap fun (id, _) =>
        if m.name == operation.source && operation.units.contains id then none
        else some (Selector.stmt id)
      (m.name, remaining)) ++ [(operation.target, operation.units.map .stmt)] }

def MoveOperation.importPriority (operation : MoveOperation) (program : Program) (name : String) : List String :=
  if name == operation.target then operation.importOrder.order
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

private def checkPlanSchedule (promises : List HostPromise) {baseline : Program}
    (indexed : IndexedBaseline baseline) (spec : EsmSplit.Spec) (plan : EsmSplit.Plan) :
    Except MoveRefusal (Transition promises baseline) := do
  let hasHoists := indexed.source.source.body.any fun (_, stmt) => !stmt.unhoisted
  let significant : Nat × CoreJS.Stmt → Option Nat := fun (id, stmt) =>
    if hasHoists && stmt.inert then none else some id
  let originalOrder := indexed.source.source.body.filterMap significant
  let candidateOrder := plan.execOrder.filter fun id => originalOrder.contains id
  let orderChanged := candidateOrder != originalOrder
  -- The operation fixes the target's import order. Evaluate that graph to
  -- obtain the module order, then check the placement against the original rows.
  let spec := { spec with sequential := true, order := plan.evalOrder.filter (· != spec.entry) }
  -- The inline-declaration proof keeps every plain statement in the entry.
  let movedStatement := plan.mods.any fun m =>
    m.name != plan.entry && m.stmts.any (plainStatement indexed.source.nodes)
  if orderChanged || hasHoists || movedStatement || !indexed.source.localExports.isEmpty then
    (EsmSplit.validateModulePaths (plan.mods.map (·.name))).mapError MoveRefusal.ofReason
    -- The actual linked schedule below discharges ordering, including effects
    -- and eager reads. The planner still checks placement, scope and coverage.
    unless EsmSplit.ValidWithOrder indexed.bundle spec plan True do
      throw (MoveRefusal.ofReason "plan failed the placement, linkage or scope checks")
    let output := splitProgramIndexed indexed.source.source.body indexed.bundle plan
    let checked ← checkMoveSchedule promises indexed.source.program output (allowInitializerSwap := orderChanged)
    return { output, proof := indexed.sourceEq ▸ checked.proof, allOutcomesFailure := checked.allOutcomesFailure }
  else
    let built ← (PlacementConstructor.constructWithPlan indexed.source indexed.bundle spec plan).mapError
      MoveRefusal.ofReason
    return {
      output := built.program
      proof := .behavioral .runs fun world _ display fuel => by
        have sourceRun := congrArg (runProgram world display fuel) indexed.sourceEq
        rw [sourceRun.symm.trans (built.allOutcomes world display fuel)] }

private def checkIndexedPlan (promises : List HostPromise) {baseline : Program}
    (indexed : IndexedBaseline baseline) (spec : EsmSplit.Spec) (plan : EsmSplit.Plan) :
    Except MoveRefusal (Transition promises baseline) := do
  for module in plan.mods do
    for id in module.stmts do
      for name in (indexed.bundle.stmt id).assigns do
        unless module.declares indexed.bundle name do
          throw (MoveRefusal.ofReason s!"unit {id} would introduce an assignment to imported binding {name}")
  -- Some cyclic plans pass (a hoisted function reading an already exported
  -- binding), so a cycle alone is not refused. A refused cyclic plan names the
  -- cycle first: it makes the entry export a moved unit's capture or runs a
  -- module before a dependency, which the checks below report only as effects.
  (checkPlanSchedule promises indexed spec plan).mapError fun why =>
    match cycleEdge? plan with
    | some (importer, dep) =>
      { why with reason := s!"move would create an import cycle between {importer} and {dep}; {why.reason}" }
    | none => why

/-- Retrying is only worthwhile below equal runs. Keep the whole checked result,
including its layout and diagnostics, and prefer the original plan on ties. -/
def preferRequests {ε α : Type} (strength : α → Strength) (bothFailed : ε → ε → ε) (first : Except ε α)
    (retry : Unit → Option (Except ε α)) : Except ε α :=
  match first with
  | .ok a =>
    if strength a = .runs then first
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

theorem preferRequests_exact {ε α : Type} {strength : α → Strength} {a b : α}
    {retry : Unit → Option (Except ε α)} (bothFailed : ε → ε → ε) (weak : strength a ≠ .runs)
    (checked : retry () = some (.ok b)) (exact : strength b = .runs) :
    preferRequests strength bothFailed (.ok a) retry = .ok b := by
  cases h : strength a <;> simp_all [preferRequests, Strength.meet]

private def checkIndexedMove (promises : List HostPromise) {baseline : Program}
    (indexed : IndexedBaseline baseline) (program : Program) (operation : MoveOperation) (spec : EsmSplit.Spec) :
    Except MoveRefusal (Transition promises baseline) := do
  -- A list stays in the public entry even if all of its declarations move.
  let spec := { spec with modules := spec.modules.map fun (owner, selectors) =>
    (owner, if owner == spec.entry then selectors ++ indexed.source.localExports.map (fun row => .stmt row.ordinal)
      else selectors) }
  let plan := planMove program operation spec indexed.bundle
  let bothFailed (plain retained : MoveRefusal) :=
    { plain with retainedFailure := some { reason := retained.reason, scheduleFailure := retained.scheduleFailure } }
  preferRequests (fun result => result.proof.strength) bothFailed (checkIndexedPlan promises indexed spec plan) fun _ =>
    -- The last named use may have moved to a later module. Keep the earlier
    -- entry request as a side-effect import when it gives a different schedule.
    let retained := retainEntryRequests program plan
    if retained.execOrder == plan.execOrder then none
    else some (checkIndexedPlan promises indexed spec retained)

/-- `origin` describes the location of the original module that `sourceNodes` come from. -/
def MoveOperation.checkSelection (operation : MoveOperation) (program : Program) (origin : ModuleInput.Location)
    (sourceNodes : Option (Array ESTree.TopLevel)) (absent : List String) : Except String Unit := do
  EsmSplit.validateModulePaths [operation.target]
  unless operation.target.endsWith ".mjs" do
    throw s!"expected an .mjs output module, got `{operation.target}`"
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

/-- Check `operation` on the current program against the baseline. -/
private def checkedMove (state : ProvenCoreJS) (operation : MoveOperation) :
    Except MoveRefusal (Transition state.promises state.baseline) := do
  let nodes := state.indexed.map (·.source.nodes)
  let absent := (nodes.map (ModuleLocation.absentImportMetaKeys (HostPromise.importMetaAbsentKeys state.promises))).getD []
  (operation.checkSelection state.program ⟨state.program.entry, state.emptyMap⟩ nodes absent).mapError MoveRefusal.ofReason
  let spec := placement state.program operation
  let denseMove (_ : Unit) : Except MoveRefusal (Transition state.promises state.baseline) := do
    let built ← (CommutingMoveSplit.checkPlannedMoveSplit state.baseline spec .normalCompletion
      (planMove state.program operation spec)).mapError MoveRefusal.ofReason
    -- The simple-constant proof relates normal completions only; the linked
    -- schedule check adds uncaught exceptions.
    let checked ←
      checkMoveSchedule state.promises state.baseline built.program (allowInitializerSwap := true)
    return { output := built.program, proof := checked.proof, allOutcomesFailure := checked.allOutcomesFailure }
  let result : Transition state.promises state.baseline ←
    match state.indexed with
    | none => denseMove ()
    | some indexed => do
      if !indexed.source.localExports.isEmpty &&
          indexed.source.source.body.all (CommutingMoveSplit.simpleConst ∘ Prod.snd) then
        match denseMove () with
        | .ok built => pure built
        | .error _ => checkIndexedMove state.promises indexed state.program operation spec
      else
        checkIndexedMove state.promises indexed state.program operation spec
  let some target := result.output.find operation.target
    | throw (MoveRefusal.ofReason "the checked placement is missing the target module")
  (operation.checkImportOrder target).mapError MoveRefusal.ofReason
  return result

def apply (promises : List HostPromise) (source : Program) (operation : MoveOperation) :
    Except String (Transition promises source) :=
  (checkedMove (initial promises source) operation).mapError (·.reason)

/-- Each check relates the next program to the baseline directly, so the new
state carries that check's proof. -/
def applyCheckedNaming (state : ProvenCoreJS) (operation : MoveOperation) :
    Except MoveRefusal ProvenCoreJS := do
  let result ← checkedMove state operation
  return {
    promises := state.promises
    baseline := state.baseline
    indexed := state.indexed
    emptyMap := state.emptyMap
    program := result.output
    proof := result.proof
    allOutcomesFailure := result.allOutcomesFailure }

def applyChecked (state : ProvenCoreJS) (operation : MoveOperation) :
    Except String ProvenCoreJS :=
  (applyCheckedNaming state operation).mapError (·.reason)

open CoreJS.HoistedFunctionLink in
/-- The standalone checker relates the latest placement directly to the
original input. The ordered constructor selects this path because an
initializer exchange can also prove equal runs. -/
theorem applyCheckedNaming_orderedLinks {state moved : ProvenCoreJS} {operation : MoveOperation}
    (accepted : applyCheckedNaming state operation = .ok moved)
    (ordered : (moved.proof matches .ordered _) = true) :
    OrderedLinks state.baseline moved.program := by
  have baseline : moved.baseline = state.baseline := by
    unfold applyCheckedNaming at accepted
    cases h : checkedMove state operation <;> rw [h] at accepted <;> cases accepted
    rfl
  rw [← baseline]
  cases h : moved.proof with
  | ordered links => exact links
  | behavioral => simp [h] at ordered

open CoreJS.HoistedFunctionLink in
/-- After any number of checked direct initializer replies, the moved
program has the same live state and the same remaining executable units.
The next call and the suffix need not have returned. -/
theorem applyCheckedNaming_afterPrefix {state moved : ProvenCoreJS} {operation : MoveOperation}
    (accepted : applyCheckedNaming state operation = .ok moved)
    (ordered : (moved.proof matches .ordered _) = true)
    {w : World} {display : Display} {dispatch : Nat → Call w} {n : Nat}
    {rest : List LinkedUnit} {s : State w}
    (before : AfterPrefix state.baseline display dispatch n rest s) :
    AfterPrefix moved.program display dispatch n rest s := by
  obtain ⟨pair, ready, root, _, same, _⟩ := applyCheckedNaming_orderedLinks accepted ordered
  induction before with
  | start linked =>
    have eq := linked.equation.symm.trans (link_from_probe pair.before w display)
    simp only [Res.ok.injEq] at eq
    rw [executableUnits, eq.1, OrderedRegion.sameUnits_capture same, eq.2, ready]
    exact .start (pair.after.forWorld w display) (by rw [ready] at root; exact root)
  | resume _ checked reply ih => exact ih.resume checked reply

open CoreJS.HoistedFunctionLink in
/-- An ordered move checks the cumulative layout against the original baseline.
If that baseline reaches dispatch, the actual output reaches the identical
call, including its live state and continuation, without a host premise. -/
theorem applyChecked_openCall {state moved : ProvenCoreJS} {operation : MoveOperation}
    (accepted : applyChecked state operation = .ok moved)
    (ordered : (moved.proof matches .ordered _) = true)
    {w : World} {display : Display} {dispatch : Nat → Call w} {n id : Nat}
    {call : OpenCall w} {s : State w}
    (hit : Reaches state.baseline display dispatch n id call s) :
    Reaches moved.program display dispatch n id call s := by
  unfold applyChecked at accepted
  cases h : applyCheckedNaming state operation with
  | error => rw [h] at accepted; cases accepted
  | ok result =>
    rw [h] at accepted
    cases accepted
    exact (applyCheckedNaming_orderedLinks h ordered).openCall hit

theorem acceptedTransitionPreserves (state : ProvenCoreJS)
    (transition : Transition state.promises state.program) :
    Preserves (HostPromise.Worlds state.promises) state.baseline transition.output :=
  state.preserves.trans transition.preserves

/-- Without host promises, an accepted state preserves the baseline in every world. -/
theorem preservesWithoutPremises (state : ProvenCoreJS) (none : state.promises = []) :
    Preserves (fun _ => True) state.baseline state.program := by
  have every (w : World) : HostPromise.Worlds state.promises w := by
    rw [none]; simp [HostPromise.Worlds]
  exact ⟨fun w _ final => state.preserves.1 w (every w) final,
    fun w _ v out world view => state.preserves.2 w (every w) v out world view⟩

end EsmSplit.Approaches.Operations

end

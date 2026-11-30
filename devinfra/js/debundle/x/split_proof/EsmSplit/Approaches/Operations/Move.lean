import EsmSplit.CoreJS.AuthenticatedSource
import EsmSplit.CoreJS.CheckedMoveSplit
import EsmSplit.CoreJS.CheckedSplit
import EsmSplit.CoreJS.IndexedInlineConstructor
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.PrimitiveRhs
import EsmSplit.Lower

/-!
# Operation-driven CoreJS moves

Moves extract constant declarations with primitive initializers into new modules. Unit identities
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
  retainedWrites : List Name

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

def initialDecoded (decoded : LinkedInput.DecodedSource) : Except String ProvenCoreJS := do
  unless decoded.source.imports.isEmpty do
    throw "checked construction requires an import-free original"
  unless !decoded.hasTemplates do
    throw "checked construction does not install template objects"
  -- Only literal and alias declarations use the commuting-move proof.
  if decoded.source.body.all (CheckedMoveSplit.simpleConst ∘ Prod.snd) then
    return initial decoded.program
  let source ← AuthenticatedSource.checkIndexedSource decoded
  unless source.localExports.isEmpty do
    throw "order-preserving moves require inline exports"
  let mut retainedWrites := []
  for (id, stmt) in source.source.body do
    match stmt with
    | .opaque _ [] [] captures .world =>
      -- A retained write must keep targeting a local binding, including writes
      -- in deferred code. A move turns this entry's references into ESM imports.
      let some node := decoded.nodes[id]? | throw s!"missing source unit {id}"
      let writes := Lower.analyzeTop node
      let assigned := (writes.assignedEager ++ writes.assignedLazy).toList
      retainedWrites := assigned.filter captures.contains ++ retainedWrites
    | _ =>
      unless primitiveConst stmt do
        throw s!"unsupported source unit {id}: expected a const with a primitive initializer or a retained statement without module bindings"
  return { initial source.program with
    indexed := some ⟨source, rfl, CheckedSplit.summarize source.program, retainedWrites.eraseDups⟩ }

private def placement (program : Program) (operation : MoveOperation) : EsmSplit.Spec :=
  { entry := program.entry
    modules := (program.modules.map fun m =>
      let remaining := m.body.filterMap fun (id, _) =>
        if m.name == operation.source && operation.units.contains id then none
        else some (Selector.stmt id)
      (m.name, remaining)) ++ [(operation.target, operation.units.map .stmt)] }

private def planMove (program : Program) (operation : MoveOperation) (spec : EsmSplit.Spec)
    (bundle : EsmSplit.Bundle) : EsmSplit.Plan :=
  let plan := EsmSplit.mkPlan bundle spec
  { plan with mods := plan.mods.map fun m =>
      let priority :=
        if m.name == operation.target then operation.importOrder
        else ((program.find m.name).map fun prior => prior.imports.map (·.source)).getD []
      { m with imports := EsmSplit.sortBy (fun entry => priority.idxOf entry.1) m.imports } }

private def checkIndexedMove {baseline : Program} (indexed : IndexedBaseline baseline)
    (program : Program) (operation : MoveOperation) (spec : EsmSplit.Spec) :
    Except String (Transition baseline) := do
  let plan := planMove program operation spec indexed.bundle
  let originalOrder := indexed.source.source.body.map Prod.fst
  unless plan.execOrder == originalOrder do
    throw s!"move changes executable source order: expected {originalOrder}, got {plan.execOrder}"
  -- The operation fixes the target's import order. Evaluate that graph to
  -- obtain the module order, then check the placement against the original rows.
  let spec := { spec with sequential := true, order := plan.evalOrder.filter (· != spec.entry) }
  let built ← IndexedInlineConstructor.constructWithPlan indexed.source indexed.bundle spec plan
  return {
    output := built.program
    preserves := by
      apply normalEquivalent_of_bounded
      intro world _ fuel final
      have sourceRun := congrArg (runProgram world fuel) indexed.sourceEq
      rw [sourceRun.symm.trans (built.allOutcomes world fuel)] }

private def checkedMove (state : ProvenCoreJS) (operation : MoveOperation) :
    Except String (Transition state.program) := do
  let some source := state.program.find operation.source
    | throw s!"the operation source `{operation.source}` does not name a current module"
  unless (state.program.find operation.target).isNone do
    throw s!"the operation target `{operation.target}` must be a new module"
  unless operation.units.Nodup do
    throw "the operation selects a unit more than once"
  unless !operation.units.isEmpty do
    throw "the operation must select at least one unit"
  for unit in operation.units do
    let some stmt := source.body.lookup unit |
      match state.program.modules.find? (fun m => m.body.any (·.1 == unit)) with
      | some owner => throw s!"source unit {unit} belongs to `{owner.name}`, not `{source.name}`"
      | none => throw s!"unknown source unit {unit}"
    unless primitiveConst stmt do
      throw s!"unsupported unit {unit}: expected a const with a primitive initializer"
    if let some indexed := state.indexed then
      if let .decl .const name _ := stmt then
        if indexed.retainedWrites.contains name then
          throw s!"moving unit {unit} would introduce an assignment to imported binding {name}"
  let spec := placement state.program operation
  let result ←
    match state.indexed with
    | some indexed => checkIndexedMove indexed state.program operation spec
    | none => do
      let built ← CheckedMoveSplit.checkPlannedMoveSplit state.baseline spec .normalCompletion
        (planMove state.program operation spec)
      pure { output := built.program, preserves := built.sound.2.2 }
  let some target := result.output.find operation.target
    | throw "the checked placement is missing the target module"
  let dependencies := target.imports.map (·.source)
  unless dependencies == operation.importOrder do
    throw s!"dependency import order for `{target.name}` must list exactly {dependencies}"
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

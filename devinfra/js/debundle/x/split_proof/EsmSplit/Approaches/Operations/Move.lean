import EsmSplit.CoreJS.CheckedMoveSplit

/-!
# Operation-driven CoreJS moves

Moves extract simple constant declarations into new modules. Unit identities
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

structure ProvenCoreJS where
  private mk ::
  baseline : Program
  program : Program
  preserves : NormalEquivalent (fun _ => True) baseline program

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
    unless source.body.any (·.1 == unit) do
      match state.program.modules.find? (fun m => m.body.any (·.1 == unit)) with
      | some owner => throw s!"source unit {unit} belongs to `{owner.name}`, not `{source.name}`"
      | none => throw s!"unknown source unit {unit}"
  let spec := placement state.program operation
  let result ←
    CoreJS.CheckedMoveSplit.checkPlannedMoveSplit state.baseline spec .normalCompletion
      (planMove state.program operation spec)
  let some target := result.program.find operation.target
    | throw "the checked placement is missing the target module"
  let dependencies := target.imports.map (·.source)
  unless dependencies == operation.importOrder do
    throw s!"dependency import order for `{target.name}` must list exactly {dependencies}"
  -- Both placements have been checked against the same baseline. Reverse the
  -- current state's proof to obtain the current-to-next transition.
  return {
    output := result.program
    preserves := normalEquivalent_trans (normalEquivalent_symm state.preserves) result.sound.2.2 }

def apply (source : Program) (operation : MoveOperation) :
    Except String (Transition source) :=
  checkedMove (initial source) operation

def applyChecked (state : ProvenCoreJS) (operation : MoveOperation) :
    Except String ProvenCoreJS := do
  let transition ← checkedMove state operation
  return {
    baseline := state.baseline
    program := transition.output
    preserves := normalEquivalent_trans state.preserves transition.preserves }

theorem acceptedTransitionPreserves (state : ProvenCoreJS) (transition : Transition state.program) :
    NormalEquivalent (fun _ => True) state.baseline transition.output :=
  normalEquivalent_trans state.preserves transition.preserves

end EsmSplit.Approaches.Operations

import EsmSplit.CoreJS.CheckedMoveSplit

/-!
# Operation-driven CoreJS moves

This module owns the operation interface. The authored plan used by the
existing constructor is derived internally from a move operation and is never
part of the operation's public state.

The first operation is deliberately small: it moves selected simple constant
declarations out of a single import-free module. The selected declarations
must pass the existing CoreJS binding, scope, export, and order checks. An
empty `importOrder` is the only dependency order currently supported because
the target created by this operation has no authored dependencies of its own.
The field is present in the operation so extending this checker does not
change its input shape.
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

def MoveOperation.remaining (operation : MoveOperation) (count : Nat) : List Nat :=
  (List.range count).filter fun unit => !operation.units.contains unit

def MoveOperation.spec (operation : MoveOperation) (count : Nat) : EsmSplit.Spec :=
  { entry := operation.source
    modules :=
      [ (operation.source, (operation.remaining count).map Selector.stmt),
        (operation.target, operation.units.map Selector.stmt) ]
    order := [operation.target]
    sequential := true }

structure Transition (source : Program) where
  output : Program
  preserves : NormalEquivalent (fun _ => True) source output

structure ProvenCoreJS where
  baseline : Program
  program : Program
  preserves : NormalEquivalent (fun _ => True) baseline program

theorem normalEquivalent_trans {worlds : World → Prop} {a b c : Program}
    (ab : NormalEquivalent worlds a b) (bc : NormalEquivalent worlds b c) :
    NormalEquivalent worlds a c := by
  intro world allowed final
  exact (ab world allowed final).trans (bc world allowed final)

def initial (program : Program) : ProvenCoreJS :=
  { baseline := program
    program
    preserves := by
      intro world _ final
      rfl }

private def checkedMove (source : Program) (operation : MoveOperation) :
    Except String (Transition source) := do
  unless source.entry == operation.source do
    throw "the operation source does not name the current entry module"
  unless operation.target != operation.source do
    throw "the operation target must be a new module"
  unless operation.units.Nodup do
    throw "the operation selects a unit more than once"
  unless !operation.units.isEmpty do
    throw "the operation must select at least one unit"
  unless operation.importOrder.isEmpty do
    throw "this move currently requires an empty dependency import order"
  let some module := source.modules.head? | throw "the operation requires one source module"
  let result ←
    CoreJS.CheckedMoveSplit.checkedMoveSplit source
      (operation.spec module.body.length)
      .normalCompletion
  return {
    output := result.split.program
    preserves := result.split.sound.2.2 }

def apply (source : Program) (operation : MoveOperation) :
    Except String (Transition source) := do
  unless source.modules.length == 1 do
    throw "the operation currently requires a single source module"
  checkedMove source operation

def applyChecked (state : ProvenCoreJS) (operation : MoveOperation) :
    Except String ProvenCoreJS := do
  let transition ← apply state.program operation
  return {
    baseline := state.baseline
    program := transition.output
    preserves := normalEquivalent_trans state.preserves transition.preserves }

theorem acceptedTransitionPreserves (state : ProvenCoreJS) (transition : Transition state.program) :
    NormalEquivalent (fun _ => True) state.baseline transition.output :=
  normalEquivalent_trans state.preserves transition.preserves

end EsmSplit.Approaches.Operations

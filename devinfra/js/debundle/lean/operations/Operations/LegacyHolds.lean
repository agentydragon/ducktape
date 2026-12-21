module

public import Operations.Graph

public section

/-! Machine guarantees retained by a checked layout. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {a b : Program}

/-- Exact placements retain the original machine budget on both sides of
the job queue. Pivot checks retain their own observation level. -/
def BehaviorEvidence.Guarantee {level : Strength} (evidence : BehaviorEvidence ps a b level) : Prop :=
  match evidence with
  | .observation _ => Machine.Suspending.Equivalent level (HostPromise.Worlds ps) a b
  | _ => ∀ w, HostPromise.Worlds ps w → ∀ d n, beforeJobs w d n a = beforeJobs w d n b ∧
      Machine.runProgram w d n a = Machine.runProgram w d n b

theorem BehaviorEvidence.holds {level : Strength} (evidence : BehaviorEvidence ps a b level) :
    evidence.Guarantee := by
  cases evidence with
  | initial same =>
    intro w _ d n
    rw [same]
    exact ⟨rfl, rfl⟩
  | machine checked =>
    intro w hw d n
    have before := checked.before w hw d n
    exact ⟨before, MachineCheckpoint.transfer before⟩
  | observation same => exact same

/-- Intermediate ordered edits retain order, captures and exports. For
each machine-certified scope, compare the full schedules before and after
drain. Only fuel one needs an extra check on their unfiltered starts. -/
def OrderedPlacement.Guarantee (saved : OrderedPlacement a b) : Prop :=
  HoistedFunctionLink.OrderedLinks a b ∧
  (saved.machine.isSome = true → ∀ (pair : CheckedProbePair a b) (fuel : Nat),
    (fuel = 1 → OrderedMachine.linkedStart pair = true) → ∀ w d,
      beforeJobs w d fuel a = beforeJobs w d fuel b ∧
      Machine.runProgram w d fuel a = Machine.runProgram w d fuel b)

theorem OrderedPlacement.holds (saved : OrderedPlacement a b) : saved.Guarantee := by
  refine ⟨saved.links, ?_⟩
  intro present pair fuel start w d
  have same := (saved.machine.get present).down.beforeLinked pair fuel start w d
  exact ⟨same, MachineCheckpoint.transfer same⟩

def MoveProof.Guarantee (proof : MoveProof ps a b) : Prop :=
  match proof with
  | .certified _ => ∀ w d n, beforeJobs w d n a = beforeJobs w d n b ∧
      Machine.runProgram w d n a = Machine.runProgram w d n b
  | .initial same => (BehaviorEvidence.initial (ps := ps) same).Guarantee
  | .behavioral plan => plan.evidence.Guarantee
  | .ordered saved => saved.Guarantee

theorem MoveProof.holds (proof : MoveProof ps a b) :
    proof.Guarantee := by
  cases proof with
  | ordered saved => exact saved.holds
  | initial same => exact (BehaviorEvidence.initial (ps := ps) same).holds
  | behavioral plan => exact plan.evidence.holds
  | certified family => exact fun w d n => ⟨family.before w d n, family.run w d n⟩

theorem CheckedLayout.holds {ps baseline originals} (layout : CheckedLayout ps baseline originals) :
    layout.proof.Guarantee :=
  layout.proof.holds

/-- Every accepted operation, a batch included, preserves the original graph. -/
theorem GraphState.preservesBaseline (state : GraphState) :
    state.layout.proof.Guarantee :=
  state.layout.holds

end EsmSplit.Approaches.Operations

end

module

public import Operations.SeedReadPivotAudit
public import Operations.StableProjectionAudit
public import Operations.Graph
public import EsmSplit.CoreJS.OrderedRun
public import EsmSplit.CoreJS.LinkedRun

public section

/-! Schedule guarantees, including the remaining recursive replay and pivot audits. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {a b : Program}

/-- The script-only exact fallback has equality on the active rows even
when it cannot certify the machine at every fuel. Keep the link boundary
with those rows so the audit can restore the inert declarations. -/
structure ExactRows (worlds : World → Prop) (work : MachineFamily.Prepared p q) : Prop where
  ready : work.pair.before.ready = work.pair.after.ready
  boundary : MachineFamily.Boundary work.pair
  runs : ExactProjectedSwap.RunsFor worlds work.pair.before.ready work.rows.before.units work.rows.after.units

/-- Recover the program result at its original fuel, including the
zero-fuel distinction between an empty schedule and inert declarations. -/
theorem ExactRows.holds {worlds : World → Prop} {work : MachineFamily.Prepared a b}
    (saved : ExactRows worlds work) : Strength.allOutcomes.Holds worlds a b := by
  intro w hw display fuel
  refine work.pair.run_of_active saved.ready work.pair.before.ready_root saved.boundary.empty w display
    runUnits ?_ HoistedFunctionLink.runUnits_filter_inert fuel ?_
  · intro units s
    cases units with
    | nil => rfl
    | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl
  · intro n
    have ran := saved.runs w hw display (n+1)
    rw [← work.rows.before.active_eq, ← work.rows.after.active_eq] at ran
    exact ran

theorem ScheduleAudit.holds {level : Strength} (evidence : ScheduleAudit ps a b level) :
    level.Holds (HostPromise.Worlds ps) a b := by
  cases evidence with
  | seed hit => exact hit.holds ps
  | linked certificate => exact certificate.holds
  | @replayed effective work ready boundary replay admitted =>
    let saved : ExactRows (HostPromise.Worlds effective) work := ⟨ready, boundary, replay.runs⟩
    exact saved.holds.mono admitted

/-- Exact placements retain the original machine budget on both sides of
the job queue. Replay and pivot checks retain their own observation level. -/
def BehaviorEvidence.Guarantee {level : Strength} (evidence : BehaviorEvidence ps a b level)
    (legacy : Prop) : Prop :=
  match evidence with
  | .audit _ => legacy
  | _ => ∀ w, HostPromise.Worlds ps w → ∀ d n, beforeJobs w d n a = beforeJobs w d n b ∧
      Machine.runProgram w d n a = Machine.runProgram w d n b

theorem BehaviorEvidence.holds {level : Strength} (evidence : BehaviorEvidence ps a b level) :
    evidence.Guarantee (level.Holds (HostPromise.Worlds ps) a b) := by
  cases evidence with
  | initial same =>
    intro w _ d n
    rw [same]
    exact ⟨rfl, rfl⟩
  | machine checked =>
    intro w hw d n
    have before := checked.before w hw d n
    exact ⟨before, MachineCheckpoint.transfer before⟩
  | audit saved => exact saved.holds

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

def MoveProof.Guarantee (proof : MoveProof ps a b) (legacy : Prop) : Prop :=
  match proof with
  | .certified _ => ∀ w d n, beforeJobs w d n a = beforeJobs w d n b ∧
      Machine.runProgram w d n a = Machine.runProgram w d n b
  | .behavioral _ evidence _ => evidence.Guarantee legacy
  | .ordered saved => saved.Guarantee

theorem MoveProof.holds (proof : MoveProof ps a b) :
    proof.Guarantee (proof.strength.Holds (HostPromise.Worlds ps) a b) := by
  cases proof with
  | ordered saved => exact saved.holds
  | behavioral _ evidence _ => exact evidence.holds
  | certified family => exact fun w d n => ⟨family.before w d n, family.run w d n⟩

theorem CheckedLayout.holds {ps baseline originals} (layout : CheckedLayout ps baseline originals) :
    layout.proof.Guarantee (layout.strength.Holds (HostPromise.Worlds ps) baseline layout.installed) :=
  layout.proof.holds

/-- Every accepted operation, a batch included, preserves the original graph. -/
theorem GraphState.preservesBaseline (state : GraphState) :
    state.layout.proof.Guarantee
      (Preserves (HostPromise.Worlds state.promises) state.installed state.layout.installed) := by
  generalize h : state.layout.proof = proof
  cases proof with
  | certified family => exact fun w d n => ⟨family.before w d n, family.run w d n⟩
  | ordered saved => exact saved.holds
  | behavioral _ evidence _ =>
    have h := evidence.holds
    cases evidence with
    | audit saved => exact saved.holds.preserves
    | initial _ | machine _ => exact h

end EsmSplit.Approaches.Operations

end

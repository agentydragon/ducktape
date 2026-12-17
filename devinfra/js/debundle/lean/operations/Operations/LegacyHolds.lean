module

public import Operations.ConstantCallAudit
public import Operations.JointPlacement
public import Operations.Graph
public import EsmSplit.CoreJS.OrderedRunComparison

public section

/-! Recursive evaluator guarantees for clients of checked machine layouts. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {a b : Program}

/-- Reuse the resolved descriptor, writable cell and matching candidate
rows already inspected by the machine. The two runners keep their own budgets. -/
private theorem comparedRuns {ps : List HostPromise} {ready : State World.probe} {us vs : List LinkedUnit}
    (comparison : MachineCapture.Comparison ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  obtain ⟨a, b, rfl, seen, tail⟩ := comparison.rows
  intro w hw d n
  rw [← runUnits_same n tail]
  cases seen with
  | inl first => exact StableRead.firstRuns first w hw d n
  | inr back => exact (StableRead.firstRuns back w hw d n).symm

theorem JointDecision.Placement.runs {worlds : World → Prop} {work : MachineFamily.Prepared a b}
    (placed : JointDecision.Placement worlds work) :
    ExactProjectedSwap.RunsFor worlds work.pair.before.ready work.rows.before.units work.rows.after.units := by
  apply placed.saved.extendRuns
  cases placed.rows with
  | constant rows => exact fun w _ => rows.runs w
  | capture comparison => exact comparedRuns comparison
  | lexical left right empty =>
    intro w _ d n
    rw [LexicalExchange.lexicalRun left, LexicalExchange.lexicalRun right, empty]

theorem BehaviorEvidence.holds {level : Strength} (evidence : BehaviorEvidence ps a b level) :
    level.Holds (HostPromise.Worlds ps) a b := by
  cases evidence with
  | initial same => subst same; exact Strength.Holds.refl _ _ _
  | legacy holds => exact holds
  | @placed worlds work placed admitted =>
    intro w hw display fuel
    let schedule := placed.saved.prefixLift.schedule
    refine work.pair.run_of_active schedule.ready schedule.root placed.saved.boundary.empty w display
      runUnits ?_ HoistedFunctionLink.runUnits_filter_inert fuel ?_
    · intro units s
      cases units with
      | nil => rfl
      | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl
    · intro n
      have ran := placed.runs w (admitted w hw) display (n+1)
      rw [← work.rows.before.active_eq, ← work.rows.after.active_eq] at ran
      exact ran

theorem MoveProof.holds (proof : MoveProof ps a b) :
    proof.strength.Holds (HostPromise.Worlds ps) a b := by
  cases proof with
  | ordered saved => exact fun w _ => saved.links.equalRuns w
  | behavioral _ evidence _ => exact evidence.holds

theorem CheckedLayout.holds {ps baseline originals} (layout : CheckedLayout ps baseline originals) :
    layout.strength.Holds (HostPromise.Worlds ps) baseline layout.installed :=
  layout.proof.holds

/-- Every accepted operation, a batch included, preserves the original graph. -/
theorem GraphState.preservesBaseline (state : GraphState) :
    Preserves (HostPromise.Worlds state.promises) state.installed state.layout.installed :=
  state.layout.holds.preserves

end EsmSplit.Approaches.Operations

end

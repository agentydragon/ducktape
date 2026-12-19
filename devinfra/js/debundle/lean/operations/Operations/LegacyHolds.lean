module

public import Operations.ConstantCallAudit
public import Operations.ForwardedClosureAudit
public import Operations.JointPlacement
public import Operations.StringAppendAudit
public import Operations.ArithmeticAudit
public import Operations.DenseAudit
public import Operations.RecordRotationAudit
public import Operations.RecordScalarAudit
import Operations.LexicalExchange
public import Operations.SeedReadPivotAudit
public import Operations.PropertyReadAudit
public import Operations.RegExpFactoryAudit
public import Operations.RegExpAudit
public import Operations.StableProjectionAudit
public import Operations.Graph
public import EsmSplit.CoreJS.OrderedRunComparison

public section

/-! Recursive evaluator guarantees for clients of checked machine layouts. -/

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

theorem MachineCapture.Prefixed.runs {ready us vs} (rows : MachineCapture.Prefixed ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  cases rows with
  | intro ordered walk =>
    intro w hw d n
    rw [StableRead.walkRuns walk w hw d n, runUnits_append, runUnits_append, ← runUnits_same n ordered.same]

private theorem captureScriptRuns {ready us vs} (script : MachineCapture.Script ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  intro w hw d n
  induction script with
  | done ordered => exact congrFun (runUnits_same n ordered.same) _
  | step cross _ ih =>
    refine Eq.trans ?_ ih
    cases cross with
    | @swap pre a b tail walk =>
      have left : pre ++ a :: b :: tail = (pre ++ [a,b]) ++ tail := by simp
      have right : pre ++ b :: a :: tail = (pre ++ [b,a]) ++ tail := by simp
      rw [left, right, runUnits_append n (pre ++ [a,b]) tail, runUnits_append n (pre ++ [b,a]) tail,
        M.bind_apply, M.bind_apply, StableRead.walkRuns walk w hw d n]

private theorem literalStep {u : LinkedUnit} (row : MachineExchange.Write u) :
    ∃ step : LexicalExchange.Step u, step.dest = row.cell ∧ step.reads = [] := by
  obtain ⟨id, stmt, env⟩ := u
  obtain ⟨kind, x, e, shape, lex, bound, lit⟩ := row.resolved
  change stmt = _ at shape
  subst stmt
  exact ⟨LexicalExchange.ofWrite ⟨row.cell, bound, .literal row.value lit⟩ lex, rfl, rfl⟩

private theorem segmentRuns {us vs} (cert : MachineExchange.Segment us vs) (w : World) (n : Nat) :
    (runUnits n us : M w Unit) = runUnits n vs := by
  apply cert.interpret (fun xs => (runUnits n xs : M w Unit))
  · intro x l r eq
    change runUnits n ([x] ++ l) = runUnits n ([x] ++ r)
    rw [runUnits_append, runUnits_append, eq]
  · intro a b wa wb apart tail
    have pair : (runUnits n [a,b] : M w Unit) = runUnits n [b,a] := by
      obtain ⟨l, ld, lr⟩ := literalStep wa
      obtain ⟨r, rd, rr⟩ := literalStep wb
      funext s
      apply LexicalExchange.commute l r (by simp [ld, rd, lr, rr, apart]) n s <;>
        simpa only [lr, rr] using LexicalExchange.live_nil s
    change runUnits n ([a,b] ++ tail) = runUnits n ([b,a] ++ tail)
    rw [runUnits_append, runUnits_append, pair]
  · exact fun h => runUnits_same n h.same

theorem JointDecision.Placement.runs {worlds : World → Prop} {work : MachineFamily.Prepared a b}
    (placed : JointDecision.Placement worlds work) :
    ExactProjectedSwap.RunsFor worlds work.pair.before.ready work.rows.before.units work.rows.after.units := by
  apply placed.saved.extendRuns
  cases placed.rows with
  | segment order => exact fun w _ d n => congrFun (segmentRuns order w n) _
  | factory rows => exact rows.runs
  | aggregates left right =>
    intro w _ d n
    rw [left.run, right.run]
  | arithmetic rows => exact fun w _ => rows.runs w
  | recordScalar witness => exact fun w _ => witness.runs w
  | record comparison => exact comparison.runs
  | directReader rows => exact rows.directRuns
  | factoryReader rows => exact rows.factoryRuns
  | regexp rows => exact rows.runs
  | constant rows => exact fun w _ => rows.runs w
  | capture comparison => exact PropertyRead.Rows.runs ⟨comparison⟩
  | captureScript script => exact captureScriptRuns script
  | prefixedCapture rows => exact rows.runs
  | append comparison => exact fun w _ => comparison.runs w
  | forwarded swapped left right => exact fun w _ => left.exchange right swapped w
  | lexical left right empty =>
    intro w _ d n
    rw [LexicalExchange.lexicalRun left, LexicalExchange.lexicalRun right, empty]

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

theorem BehaviorEvidence.holds {level : Strength} (evidence : BehaviorEvidence ps a b level) :
    level.Holds (HostPromise.Worlds ps) a b := by
  cases evidence with
  | initial same => subst same; exact Strength.Holds.refl _ _ _
  | seed hit => exact hit.holds ps
  | linked certificate => exact certificate.holds
  | @replayed effective work ready boundary replay admitted =>
    let saved : ExactRows (HostPromise.Worlds effective) work := ⟨ready, boundary, replay.runs⟩
    exact saved.holds.mono admitted
  | dense checked _ =>
    obtain ⟨work, _, placed, left, right⟩ := checked
    let saved : ExactRows (fun _ => True) work :=
      ⟨placed.prefixLift.schedule.ready, placed.boundary, placed.extendRuns (by
        intro w _ d fuel
        rw [left.run, right.run])⟩
    exact saved.holds.mono (fun _ _ => trivial)
  | @placed worlds work placed admitted =>
    let saved : ExactRows worlds work := ⟨placed.saved.prefixLift.schedule.ready, placed.saved.boundary, placed.runs⟩
    exact saved.holds.mono admitted

/-- A machine certificate covers the checkpoint and production FIFO drain.
Existing ordered and behavioral placements retain their original audit. -/
def MoveProof.Guarantee (proof : MoveProof ps a b) (legacy : Prop) : Prop :=
  match proof with
  | .certified _ => ∀ w d n, beforeJobs w d n a = beforeJobs w d n b ∧
      Machine.runProgram w d n a = Machine.runProgram w d n b
  | _ => legacy

theorem MoveProof.holds (proof : MoveProof ps a b) :
    proof.Guarantee (proof.strength.Holds (HostPromise.Worlds ps) a b) := by
  cases proof with
  | ordered saved => exact fun w _ => saved.links.equalRuns w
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
  | ordered saved =>
    exact Strength.Holds.preserves (s := .allOutcomes) (fun w _ => saved.links.equalRuns w)
  | behavioral _ evidence _ => exact evidence.holds.preserves

end EsmSplit.Approaches.Operations

end

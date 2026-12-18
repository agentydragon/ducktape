module

public import Operations.GraphRealization
public import Operations.GraphTrace
public import Operations.MachineStartupEvidence
public import Operations.OrderedPlacement
public import EsmSplit.CoreJS.OrderedRunComparison
public import EsmSplit.CoreJS.ThrowEquivalent

public section

namespace EsmSplit.Approaches.Operations.FixedLayout

open CoreJS CoreJS.LinkedBehavior

/-- One selected entry in each installed graph. To cover several entries, supply
this contract for each pair of rooted programs. A start is the result of the
actual linker from its initial state, with that program's regions and the requested display.
Neither an arbitrary client heap nor a later client call is a startup. -/
structure Exact (ps : List HostPromise) (p q : Program) where
  pair : CheckedProbePair p q
  exports : SameExports p q
  rows : ∀ w, HostPromise.Worlds ps w → ∀ d n (left : CheckedLink p w d) (right : CheckedLink q w d),
    runUnits n (unitsOf left.linked) left.ready = runUnits n (unitsOf right.linked) right.ready

/-- Complete recursive evaluator results, including abrupt exits, unknown and
fuel at the original bound. State equality compares the live store and queue. -/
theorem Exact.allOutcomes {ps p q} (c : Exact ps p q) :
    Strength.Holds .allOutcomes (HostPromise.Worlds ps) p q := by
  intro w hw d n
  let l := c.pair.before.forWorld w d
  let r := c.pair.after.forWorld w d
  exact (run_after_link n l).trans ((c.rows w hw d n l r).trans (run_after_link n r).symm)

/-- Existing ordered links instantiate the evaluator part with no machine
assumption. Their saved evidence includes the empty versus inert boundary. -/
def ordered {ps p q} (pair : CheckedProbePair p q) (saved : OrderedPlacement p q) : Exact ps p q where
  pair := pair
  exports := saved.links.sameExports
  rows := fun w _ d n l r =>
    (run_after_link n l).symm.trans ((saved.links.equalRuns w d n).trans (run_after_link n r))

/-- Distinct obligation for the suspending machine at the deployment's chosen
bound. A normal source run is required even when both evaluators agree. -/
theorem Exact.startup {ps p q w d k} (c : Exact ps p q)
    (src : MachineStartup.Evidence ps p w d k)
    (checkpoint : beforeJobs w d k p = beforeJobs w d k q) :
    ∃ dst : MachineStartup.Evidence ps q w d k,
      dst.evaluated = src.evaluated ∧ dst.final = src.final ∧
      Machine.runProgram w d k q = .ok () src.final := by
  let dst := MachineStartup.carry src (c.pair.after.forWorld w d) checkpoint
  exact ⟨dst, rfl, rfl, dst.normal⟩

/-- On the ordered route the independent machine check can supply precisely
this checkpoint. Its absence leaves the startup premise open. -/
theorem orderedStartup {ps p q w d k} (pair : CheckedProbePair p q) (saved : OrderedPlacement p q)
    (src : MachineStartup.Evidence ps p w d k)
    (checked : (saved.before? pair k).isSome = true) :
    Machine.runProgram w d k q = .ok () src.final := by
  have same := ((saved.before? pair k).get checked).down w d
  exact (MachineCheckpoint.transfer same).symm.trans src.normal

/-- For a supplied checked readback, recover placement, scanned sites, import-write
accounting and reinstallation. The graph log supplies the original modules' live
exports independently of the selected entry in Exact. Startup uses the final display.
The caller must bind the input and operations to the frozen spec, verify the deployment
and staged paths/bytes, and justify any change from raw to installed source. -/
theorem published {ps entry input initial final ops existing tree w k}
    (initialized : GraphState.init ps entry input = .ok initial)
    (applied : applyAll (·.apply · existing) initial ops = .ok final)
    (readback : GraphRealization.Checked input initial final tree)
    (c : Exact ps initial.installed final.layout.installed)
    (src : MachineStartup.Evidence ps initial.installed w final.startupDisplay k)
    (checkpoint : beforeJobs w final.startupDisplay k initial.installed =
      beforeJobs w final.startupDisplay k final.layout.installed) :
    LinkedInput.installTemplates initial.before initial.templates = .ok initial.installed ∧
    GraphRealization.Realized input initial final ops tree ∧
    ∃ q, reinstall (GraphRealization.decode input final tree) final.templates = .ok q ∧
      SameExports initial.installed q ∧ PreservesPublicExports initial.before.modules initial.installed q ∧
      Strength.Holds .allOutcomes (HostPromise.Worlds ps) initial.installed q ∧
      beforeJobs w final.startupDisplay k q = .ok () src.evaluated ∧
      Machine.runProgram w final.startupDisplay k q = .ok () src.final := by
  obtain ⟨_, _, _, normal⟩ := c.startup src checkpoint
  have artifact := readback.strict initialized applied
  exact ⟨GraphState.init_installation initialized, artifact, _, artifact.installed, c.exports,
    GraphState.applyAll_preservesPublicExports applied, c.allOutcomes,
    checkpoint.symm.trans src.beforeJobs_eq, normal⟩

end EsmSplit.Approaches.Operations.FixedLayout

end

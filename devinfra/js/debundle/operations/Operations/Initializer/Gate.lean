module

public import Operations.Initializer.Outcome
public import Operations.Startup.Transfer

public section

namespace EsmSplit.Approaches.Operations.InitializerStartup

open CoreJS CoreJS.LinkedBehavior

/-- The strict transfer needs an unprojected checkpoint. Projected success
can supply the source completion, but cannot erase this obligation. -/
theorem Completed.strict_iff {p r w d q} (hit : Completed p r w d q) (ps : List HostPromise) :
    StartupAt ps p r d w referenceFuel ↔ HostPromise.Worlds ps w ∧
      beforeJobs w d referenceFuel p = beforeJobs w d referenceFuel r := by
  refine ⟨fun ok => ⟨ok.admitted, ok.checkpoint⟩, ?_⟩
  rintro ⟨world, checkpoint⟩
  exact StartupCompletes.transfer ⟨world, _, hit.original⟩ checkpoint

/-- A live helper cell in the final state witnesses a material difference
from the state the strict CLI is required to publish. -/
theorem Completed.noStrictOfCell {p r w d q} (hit : Completed p r w d q)
    {a : Addr} (privateRow : a.region = q) (live : hit.candidate.cellAt a ≠ none) (ps : List HostPromise) :
    ¬ StartupAt ps p r d w referenceFuel := by
  intro strict
  obtain ⟨final, left, right⟩ := strict.normal
  obtain rfl := (Res.ok.inj (hit.original.symm.trans left)).2
  have same := (Res.ok.inj (hit.replaced.symm.trans right)).2
  have erased := congrArg (fun s : State w => s.cellAt a) (same.trans hit.projected)
  apply live
  simpa [State.cellAt_put, privateRow] using erased

/-- Even a covered drain stop cannot pass the actual strict source gate. -/
theorem Halt.strictSource_refused {p w d cause s phase} (halt : Halt p w d cause s phase)
    {ps : List HostPromise} (run : ReferenceRun ps p d w referenceFuel) (strength : Strength) :
    (run.strictSource strength).isOk = false := by
  cases gate : run.strictSource strength with
  | error => rfl
  | ok evidence =>
    obtain ⟨⟨_, final, completed⟩, _⟩ := evidence.down
    rw [halt.run] at completed
    cases cause <;> cases completed

/-- The candidate transfer used by ReportSink.checkRun cannot return a
strict certificate when the helper cell survives. This applies even when
the caller already has an exact layout and admitted source completion. -/
theorem Completed.transfer_refused {p r w d q} (hit : Completed p r w d q)
    {a : Addr} (privateRow : a.region = q) (live : hit.candidate.cellAt a ≠ none)
    {ps : List HostPromise} (source : StartupCompletes ps p d w referenceFuel)
    (layout : CheckedSchedule ps p r) (level : layout.proof.strength = .allOutcomes) :
    (checkStartupAt source layout level).isOk = false := by
  cases checkStartupAt source layout level with
  | error => rfl
  | ok proof => exact False.elim (hit.noStrictOfCell privateRow live ps proof.down)

end EsmSplit.Approaches.Operations.InitializerStartup

end

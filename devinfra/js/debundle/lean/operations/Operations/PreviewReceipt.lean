module

public import Operations.GraphTrace
public import Operations.StartupTransfer
public import EsmSplit.CoreJS.SuspendingEquivalence

@[expose] public section

namespace EsmSplit.Approaches.Operations
open CoreJS CoreJS.LinkedBehavior

/-- Keep the displayed level even when the family covers every outcome. -/
theorem MachineFamily.CheckedFor.preview {p q : Program} {worlds : World → Prop}
    (family : MachineFamily.CheckedFor worlds p q) (level : Strength) :
    Machine.Suspending.Equivalent level worlds p q :=
  Machine.Suspending.Equivalent.of_runs level fun w hw d n =>
    MachineCheckpoint.transfer (family.before w hw d n)

/-- Preview supplies no startup witness. Its proof concerns the program
reinstalled from the very files whose decode was checked. -/
structure GraphState.PublishedPreview (state : GraphState) (actual : Except String Program) : Prop
    extends state.Readback true actual where
  guarantee : ∀ output, reinstall actual state.templates = .ok output →
    Machine.Suspending.Equivalent state.layout.strength (HostPromise.Worlds state.promises)
      state.installed output

theorem GraphState.Readback.publishPreview {state : GraphState} {actual}
    (files : state.Readback true actual)
    (family : MachineFamily.CheckedFor (HostPromise.Worlds state.promises)
      state.installed state.layout.installed) : state.PublishedPreview actual := by
  refine ⟨files, fun output installed => ?_⟩
  rw [← Except.ok.inj (files.installed.symm.trans installed)]
  exact family.preview state.layout.strength

end EsmSplit.Approaches.Operations
end

module

public import Operations.Graph.Trace
public import Operations.Startup.Transfer
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

@[expose] public section

namespace EsmSplit.Approaches.Operations
open CoreJS CoreJS.LinkedBehavior

/-- Keep the displayed level even when the family covers every outcome. -/
theorem MachineFamily.CheckedFor.preview {p q : Program} {worlds : World → Prop}
    (family : MachineFamily.CheckedFor worlds p q) (level : Strength) :
    Machine.Suspending.Equivalent level worlds p q :=
  Machine.Suspending.Equivalent.of_runs level fun w hw d n =>
    MachineCheckpoint.transfer (family.before w hw d n)

/-- Window replay needs the pre-drain equality. A weaker observation can
justify a file preview but cannot supply that checkpoint. -/
inductive PreviewProof (worlds : World → Prop) (p q : Program) (level : Strength) where
  | family (saved : MachineFamily.CheckedFor worlds p q)
  | observation (same : Machine.Suspending.Equivalent level worlds p q)

def PreviewProof.family? {worlds p q level} : PreviewProof worlds p q level →
    Option (PLift (MachineFamily.CheckedFor worlds p q))
  | .family saved => some ⟨saved⟩
  | .observation _ => none

theorem PreviewProof.agreement {worlds p q level} (proof : PreviewProof worlds p q level) :
    Machine.Suspending.Equivalent level worlds p q := by
  cases proof with
  | family saved => exact saved.preview level
  | observation same => exact same

def CheckedSchedule.preview? {ps p q} (layout : CheckedSchedule ps p q) :
    Option (PreviewProof (HostPromise.Worlds ps) p q layout.proof.strength) := do
  match found : layout.proof with
  | .behavioral _ (.observation same) _ =>
    return .observation (by rw [found]; exact same)
  -- A script only supplies positions for bounded replay. An observation
  -- must have been checked and saved when the layout was accepted.
  | .behavioral _ _ (.script ..) => none
  | _ =>
    let ⟨saved⟩ ← layout.checkedFor?
    return .family saved

/-- Preview supplies no startup witness. Its proof concerns the program
reinstalled from the very files whose decode was checked. -/
structure GraphState.PublishedPreview (state : GraphState) (actual : Except String Program) : Prop
    extends state.Readback true actual where
  guarantee : ∀ output, reinstall actual state.templates = .ok output →
    Machine.Suspending.Equivalent state.layout.strength (HostPromise.Worlds state.promises)
      state.installed output

theorem GraphState.Readback.publishPreview {state : GraphState} {actual}
    (files : state.Readback true actual)
    (same : Machine.Suspending.Equivalent state.layout.strength (HostPromise.Worlds state.promises)
      state.installed state.layout.installed) : state.PublishedPreview actual := by
  refine ⟨files, fun output installed => ?_⟩
  rw [← Except.ok.inj (files.installed.symm.trans installed)]
  exact same

end EsmSplit.Approaches.Operations
end

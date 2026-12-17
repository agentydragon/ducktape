module

public import Operations.SharedPresentation
public import Operations.SourceReplayWorld
public import Operations.StartupPresentation

public section

namespace EsmSplit.Approaches.Operations.SharedPresentation

open CoreJS CoreJS.LinkedBehavior ModuleFiles CallableReceiver

variable {p : Plan} {tree : Readback} {unit : Nat} {W : World}

@[expose] def Checked.start (c : Checked p tree unit) (w : World) (fuel : Nat) : Program → Res w Unit :=
  LiveClosureSource.run (StartupPresentation.invoke (some c.source)) p.final.startupDisplay fuel

/-- Also usable by clients of selector readback. Keep the reinstallation
inside the conclusion so the caller cannot substitute a planned program. -/
theorem orderedReadback {input initial final ops}
    (physical : GraphRealization.Realized input initial final ops tree)
    (links : HoistedFunctionLink.OrderedLinks initial.installed final.layout.installed) :
    ∃ candidate, reinstall (GraphRealization.decode input final tree) final.templates = .ok candidate ∧
      SameExports initial.installed candidate ∧
      ∀ (w : World) (call : Nat → Call w) (fuel : Nat),
        let start := LiveClosureSource.run call final.startupDisplay fuel
        start initial.installed = start candidate :=
  ⟨_, physical.installed, links.sameExports, fun _ _ _ => SourceReplayWorld.ordered _ links _ _⟩

/-- The shared spelling can change control flow relative to the old text.
Even independently verified readbacks of this plan give the same result,
including stops. Constructing the certificate requires neither execution. -/
theorem Checked.preserves (c : Checked p tree unit) :
    ∃ candidate, reinstall (GraphRealization.decode p.input p.final tree) p.final.templates = .ok candidate ∧
      SameExports p.initial.installed candidate ∧
      ∀ {other : Readback} (reference : Checked p other unit) w fuel,
        reference.start w fuel p.initial.installed = c.start w fuel candidate := by
  obtain ⟨candidate, decoded, same, ordered⟩ := orderedReadback c.source.realized c.links
  refine ⟨candidate, decoded, same, ?_⟩
  intro other reference w fuel
  unfold start
  rw [StartupPresentation.invoke_unique (W := w) reference.source c.source]
  exact ordered w _ fuel

/-- A helper in an initializer may inspect the renamed source before
the program finishes. Retain the open recursive startup comparison for
that case and use the same live-export checks on its terminal state. -/
def inspect (c : Checked p tree unit) (w : World) (fuel : Nat) (name : String) :
    Except String (Client c w (c.start w fuel) name) :=
  inspectWith c (c.start w fuel)
    (SourceReplayWorld.ordered (W := w) (StartupPresentation.invoke (some c.source)) c.links
      p.final.startupDisplay fuel) name

end EsmSplit.Approaches.Operations.SharedPresentation

end

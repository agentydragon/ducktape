module

public import Operations.GraphTrace

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A registration reply can end startup abruptly. Keep the state at the
reply in either case; a model stop cannot witness a write. -/
def RegistrationWrite {w : World} (program : Program) (display : Display) (fuel : Nat)
    (owner name : String) (cell : Addr) (value : Val) (outcome : Except Val Unit)
    (final : State w) : Prop :=
  (∃ link : CheckedLink program World.probe [], ∃ bindings,
    EntryExports.resolve owner link.linked = .ok bindings ∧ (name, cell) ∈ bindings) ∧
  runProgram w display fuel program = (match outcome with
    | .ok () => .ok () final
    | .error err => .throw err final) ∧
  final.cellAt cell = some ⟨some value, true⟩

/-- Transfer a public write through the reinstalled files even when the
schedule changed. Requires exact placement, not just normal equivalence.
The admitted world need not be the successful startup witness. -/
theorem GraphState.Readback.registrationWrite {state : GraphState}
    {actual : Except String Program} (checked : state.Readback false actual)
    (exactPlacement : state.layout.strength = .allOutcomes)
    {candidate : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok candidate)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} (admitted : HostPromise.Worlds state.promises w)
    {display fuel name cell value outcome} {final : State w}
    (source : RegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    RegistrationWrite candidate display fuel original.name name cell value outcome final := by
  have same := Except.ok.inj (installed.symm.trans checked.installed)
  subst candidate
  obtain ⟨⟨before, cells, resolved, found⟩, run, read⟩ := source
  obtain ⟨published, target, perm⟩ :=
    state.layout.publicExports before after original member cells resolved
  have runs : Strength.Holds .allOutcomes (HostPromise.Worlds state.promises)
      state.installed state.layout.installed := exactPlacement ▸ state.layout.holds
  exact ⟨⟨after, published, target, perm.mem_iff.mp found⟩,
    (runs w admitted display fuel).symm.trans run, read⟩

end EsmSplit.Approaches.Operations

end

module

public import Operations.GraphTrace
public import Operations.MachineCheckpoint

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A registration reply can end startup abruptly. Keep the state at the
reply in either case; a model stop cannot witness a write. -/
def RegistrationWriteWith {w : World} (execute : Display → Nat → Program → Res w Unit)
    (program : Program) (display : Display) (fuel : Nat)
    (owner name : String) (cell : Addr) (value : Val) (outcome : Except Val Unit)
    (final : State w) : Prop :=
  (∃ link : CheckedLink program World.probe [], ∃ bindings,
    EntryExports.resolve owner link.linked = .ok bindings ∧ (name, cell) ∈ bindings) ∧
  execute display fuel program = (match outcome with
    | .ok () => .ok () final
    | .error err => .throw err final) ∧
  final.cellAt cell = some ⟨some value, true⟩

abbrev MachineRegistrationWrite {w : World} := RegistrationWriteWith (Machine.runProgram w)

theorem GraphState.CertifiedOutput.transferRegistrationWrite {state : GraphState} {actual : Except String Program}
    {candidate : Program} (checked : state.CertifiedOutput actual candidate)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} {execute : Display → Nat → Program → Res w Unit}
    {display fuel name cell value outcome} {final : State w}
    (sameRun : execute display fuel state.installed = execute display fuel state.layout.installed)
    (source : RegistrationWriteWith execute state.installed display fuel original.name name cell value outcome final) :
    RegistrationWriteWith execute candidate display fuel original.name name cell value outcome final := by
  have same := checked.target
  subst candidate
  obtain ⟨⟨before, cells, resolved, found⟩, run, read⟩ := source
  obtain ⟨published, target, perm⟩ :=
    state.layout.publicExports before after original member cells resolved
  exact ⟨⟨after, published, target, perm.mem_iff.mp found⟩, sameRun.symm.trans run, read⟩

/-- Equality at the requested machine budget transfers the entire reply
state, even on a throw. The readback supplies the original public binding. -/
theorem GraphState.CertifiedOutput.machineRegistrationWrite {state : GraphState}
    {actual : Except String Program} {candidate : Program} (checked : state.CertifiedOutput actual candidate)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} {display fuel name cell value outcome} {final : State w}
    (same : Machine.runProgram w display fuel state.installed =
      Machine.runProgram w display fuel state.layout.installed)
    (source : MachineRegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    MachineRegistrationWrite candidate display fuel original.name name cell value outcome final :=
  checked.transferRegistrationWrite (execute := Machine.runProgram w) after member same source

/-- A proof at the module boundary transfers the final public write through
the production drain, including any retained state on a throw. -/
theorem GraphState.CertifiedOutput.checkpointRegistrationWrite {state : GraphState}
    {actual : Except String Program} {candidate : Program} (checked : state.CertifiedOutput actual candidate)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} {display fuel name cell value outcome} {final : State w}
    (same : beforeJobs w display fuel state.installed = beforeJobs w display fuel state.layout.installed)
    (source : MachineRegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    MachineRegistrationWrite candidate display fuel original.name name cell value outcome final :=
  checked.machineRegistrationWrite after member (MachineCheckpoint.transfer same) source

end EsmSplit.Approaches.Operations

end

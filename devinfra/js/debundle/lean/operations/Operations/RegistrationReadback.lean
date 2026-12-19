module

public import Operations.GraphTrace
public import Operations.MachineCheckpoint
public import Operations.RegistrationCells

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A registration reply can end startup abruptly. Keep the state at the
reply in either case; a model stop cannot witness a write. -/
def RegistrationWrite {w : World}
    (program : Program) (display : Display) (fuel : Nat)
    (owner name : String) (cell : Addr) (value : Val) (outcome : Except Val Unit)
    (final : State w) : Prop :=
  (∃ link : CheckedLink program World.probe [], ∃ bindings,
    EntryExports.resolve owner link.linked = .ok bindings ∧ (name, cell) ∈ bindings) ∧
  Machine.runProgram w display fuel program = (match outcome with
    | .ok () => .ok () final
    | .error err => .throw err final) ∧
  final.cellAt cell = some ⟨some value, true⟩

/-- Equality at the requested machine budget transfers the entire reply
state, even on a throw. The readback supplies the original public binding. -/
theorem GraphState.CertifiedOutput.machineRegistrationWrite {state : GraphState}
    {actual : Except String Program} {candidate : Program} (checked : state.CertifiedOutput actual candidate)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} {display fuel name cell value outcome} {final : State w}
    (same : Machine.runProgram w display fuel state.installed =
      Machine.runProgram w display fuel state.layout.installed)
    (source : RegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    RegistrationWrite candidate display fuel original.name name cell value outcome final := by
  have targetEq := checked.target
  subst candidate
  obtain ⟨⟨before, cells, resolved, found⟩, run, read⟩ := source
  obtain ⟨published, target, perm⟩ :=
    state.layout.publicExports before after original member cells resolved
  exact ⟨⟨after, published, target, perm.mem_iff.mp found⟩, same.symm.trans run, read⟩

/-- A proof at the module boundary transfers the final public write through
the production drain, including any retained state on a throw. -/
theorem GraphState.CertifiedOutput.checkpointRegistrationWrite {state : GraphState}
    {actual : Except String Program} {candidate : Program} (checked : state.CertifiedOutput actual candidate)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} {display fuel name cell value outcome} {final : State w}
    (same : beforeJobs w display fuel state.installed = beforeJobs w display fuel state.layout.installed)
    (source : RegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    RegistrationWrite candidate display fuel original.name name cell value outcome final :=
  checked.machineRegistrationWrite after member (MachineCheckpoint.transfer same) source

/-- Read an entry binding after any number of private initializer moves.
The same name still denotes the same mutable cell, including on a throw.
The target state is a result of the proof, not a required common input. -/
theorem RegistrationFrame.Corresponds.entryWrite {p q : Program} (names : SameExports p q)
    (after : CheckedLink q World.probe []) {w : World} {display fuel name cell value outcome} {s : State w}
    (moves : ∀ xs, exports w p = some xs → Corresponds xs
      (Machine.runProgram w display fuel p) (Machine.runProgram w display fuel q))
    (source : RegistrationWrite p display fuel p.entry name cell value outcome s) :
    ∃ t : State w, RegistrationWrite q display fuel q.entry name cell value outcome t ∧
      s.heap = t.heap ∧ s.world = t.world ∧ s.out = t.out := by
  obtain ⟨⟨before, rows, resolved, found⟩, run, read⟩ := source
  obtain ⟨xs, ys, left, right, perm⟩ := names w
  have rel := moves xs left
  unfold exports at left right
  rw [(before.forWorld w []).equation] at left
  rw [(after.forWorld w []).equation] at right
  change (EntryExports.resolve p.entry before.linked).toOption = some xs at left
  change (EntryExports.resolve q.entry after.linked).toOption = some ys at right
  rw [resolved] at left
  cases Option.some.inj left
  have target : EntryExports.resolve q.entry after.linked = .ok ys := by
    cases h : EntryExports.resolve q.entry after.linked <;> rw [h] at right
    · cases right
    · exact congrArg Except.ok (Option.some.inj right)
  rw [run] at rel
  have published := perm.mem_iff.mp found
  cases outcome with
  | ok u =>
    cases u
    exact ⟨s, ⟨⟨after, ys, target, published⟩, (rel.normal s).mp rfl, read⟩, rfl, rfl, rfl⟩
  | error err =>
    obtain ⟨t, thrown, agree, rest⟩ := rel.thrown
    exact ⟨t, ⟨⟨after, ys, target, published⟩, thrown,
      (agree cell ⟨name, found⟩).symm.trans read⟩, rest⟩

/-- Transfer a public write through the reinstalled files even when the
schedule changed. Requires exact placement, not just normal equivalence.
The admitted world need not be the successful startup witness. -/
theorem GraphState.CertifiedOutput.registrationWrite {state : GraphState}
    {actual : Except String Program} {candidate : Program} (checked : state.CertifiedOutput actual candidate)
    (family : MachineFamily.CheckedFor (HostPromise.Worlds state.promises) state.installed state.layout.installed)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} (admitted : HostPromise.Worlds state.promises w)
    {display fuel name cell value outcome} {final : State w}
    (source : RegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    RegistrationWrite candidate display fuel original.name name cell value outcome final :=
  checked.checkpointRegistrationWrite after member (family.before w admitted display fuel) source

end EsmSplit.Approaches.Operations

end

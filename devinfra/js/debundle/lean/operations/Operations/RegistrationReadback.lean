module

public import Operations.MachineRegistrationReadback
public import Operations.RegistrationFrame
import Operations.LegacyHolds

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

abbrev RegistrationWrite {w : World} := RegistrationWriteWith (runProgram w)

/-- Read an entry binding after any number of private initializer moves.
The same name still denotes the same mutable cell, including on a throw.
The target state is a result of the proof, not a required common input. -/
theorem RegistrationFrame.Transfer.entryWrite {p q : Program} (moves : RegistrationFrame.Transfer p q)
    (after : CheckedLink q World.probe []) {w : World} {display n name cell value outcome} {s : State w}
    (source : RegistrationWrite p display (n+2) p.entry name cell value outcome s) :
    ∃ t : State w, RegistrationWrite q display (n+2) q.entry name cell value outcome t ∧
      s.heap = t.heap ∧ s.world = t.world ∧ s.out = t.out := by
  obtain ⟨⟨before, rows, resolved, found⟩, run, read⟩ := source
  obtain ⟨xs, ys, left, right, perm, runs⟩ := moves w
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
  have rel := (runs display n).1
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
    (exactPlacement : state.layout.strength = .allOutcomes)
    (after : CheckedLink candidate World.probe [])
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {w : World} (admitted : HostPromise.Worlds state.promises w)
    {display fuel name cell value outcome} {final : State w}
    (source : RegistrationWrite state.installed display fuel original.name name cell value outcome final) :
    RegistrationWrite candidate display fuel original.name name cell value outcome final := by
  have runs : Strength.Holds .allOutcomes (HostPromise.Worlds state.promises)
      state.installed state.layout.installed := exactPlacement ▸ state.layout.holds
  exact checked.transferRegistrationWrite (execute := runProgram w) after member (runs w admitted display fuel) source

end EsmSplit.Approaches.Operations

end

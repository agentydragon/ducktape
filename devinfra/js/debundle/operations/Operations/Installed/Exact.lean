module

public import Operations.Machine.Schedule
public import Operations.PublicExports
public import Operations.Startup.Checkpoint

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Semantic evidence for a particular installed baseline and candidate.
The original modules are the public interface of the uninstalled graph.
The machine checkpoint covers every fuel and display in each admitted world. -/
structure InstalledExact (ps : List HostPromise) (originals : List CoreJS.Module) (p q : Program) : Prop where
  machine : MachineFamily.CheckedFor (HostPromise.Worlds ps) p q
  publicExports : PreservesPublicExports originals p q

namespace InstalledExact

variable {ps : List HostPromise} {originals : List CoreJS.Module} {p q : Program}

/-- The installed machine family also agrees after the FIFO drain at every
admitted world, display and budget, whether or not startup returns normally. -/
theorem run (c : InstalledExact ps originals p q) {w} (hw : HostPromise.Worlds ps w) (d n) :
    Machine.runProgram w d n p = Machine.runProgram w d n q :=
  MachineCheckpoint.transfer (c.machine.before w hw d n)

/-- The existing graph startup receipt needs a completed source at the same
display and fuel; machine equality alone also allows matching throws or fuel. -/
theorem startup (c : InstalledExact ps originals p q) {w d n} (source : StartupCompletes ps p d w n) :
    StartupAt ps p q d w n :=
  source.transfer (c.machine.before w source.1 d n)

/-- Transfer an actual original module's live-cell observation before draining
jobs. Namespace uniqueness makes lookup invariant under export permutation. -/
theorem observe (c : InstalledExact ps originals p q) {w d n}
    (hw : HostPromise.Worlds ps w) (before : CheckedLink p w d) (after : CheckedLink q w d)
    {owner : CoreJS.Module} (member : owner ∈ originals) {paused client}
    (source : CheckpointObservation before owner.name n paused client) :
    CheckpointObservation after owner.name n paused client := by
  obtain ⟨hit, rows, resolved, unique, seen⟩ := source
  obtain ⟨published, found, perm⟩ := c.publicExports before after owner member rows resolved
  refine ⟨(c.machine.before w hw d n).symm.trans hit, published, found,
    (perm.map Prod.fst).nodup_iff.mp unique, ?_⟩
  rwa [← funext (EntryExports.lookup_eq_of_perm perm unique)]

end InstalledExact
end EsmSplit.Approaches.Operations
end

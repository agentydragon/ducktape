module

public import Operations.Graph
public import Operations.Machine.Checkpoint

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Read the selected live cell from the final machine state after a normal
return or an uncaught throw. An incomplete run supplies no observation. -/
def machineExitRead {w : World} (addr : Addr) : Res w Unit → Option (Except Val Unit × Res w Val)
  | .ok () s => some (.ok (), readCell addr s)
  | .throw e s => some (.error e, readCell addr s)
  | _ => none

/-- A checked machine checkpoint transfers the ending and cell read at its
own fuel bound. The accepted graph separately certifies the exported address. -/
theorem GraphState.applyKeepGoing_machineExportRead {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (ordered : (next.layout.proof matches .ordered _) = true)
    {probe : CheckedLink state.installed World.probe []} {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve state.installed.entry probe.linked = .ok cells)
    {name : Name} {addr : Addr} (member : (name, addr) ∈ cells)
    {w : World} {d : Display} {fuel : Nat}
    (checkpoint : beforeJobs w d fuel state.installed = beforeJobs w d fuel next.layout.installed) :
    (∃ published, exports w next.layout.installed = some published ∧ (name, addr) ∈ published) ∧
    machineExitRead addr (Machine.runProgram w d fuel next.layout.installed) =
      machineExitRead addr (Machine.runProgram w d fuel state.installed) := by
  refine ⟨applyAll_exportCell (applyKeepGoing_accepted run) ordered (linked := probe) resolved member w, ?_⟩
  rw [MachineCheckpoint.transfer checkpoint]

end EsmSplit.Approaches.Operations

end

module

public import Operations.Graph
public import Operations.MachineDirectCall

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- The last lexical call writes the published result cell before the job drain.
The checked cuts give the actual call on each layout. A replacement dispatcher
can supply any reply state; a throw retains it, including writes and pending jobs. -/
theorem GraphState.applyAll_machineTerminalExport {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {linked : CheckedLink state.installed World.probe []} {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve state.installed.entry linked.linked = .ok cells)
    {w : World} {d : Display} {n : Nat} {cut : MachineSites.Cut w n .lexical} {name : Name}
    (exported : (name, cut.result) ∈ cells)
    (left : MachineDirectCall.Reached state.installed d cut)
    (right : MachineDirectCall.Reached next.layout.installed d cut)
    (last : cut.rest = []) :
    (∃ published, exports w next.layout.installed = some published ∧ (name, cut.result) ∈ published) ∧
    beforeJobs w d (n+15) state.installed = beforeJobs w d (n+15) next.layout.installed ∧
    ∃ rest, let target : MachineSites.Cut w n .lexical := {cut with rest}
      MachineSites.Reached next.layout.installed d target ∧
      ∀ reply : Res w Val, target.resume reply = reply.bindM (fun v t => .ok () (cut.after v t)) := by
  refine ⟨applyAll_exportCell accepted ordered resolved exported w, left.before.trans right.before.symm, ?_⟩
  obtain ⟨rest, reached, same⟩ := right
  refine ⟨rest, reached, ?_⟩
  intro reply
  rw [← same reply]
  cases reply <;> simp only [MachineSites.Cut.resume, last, Machine.runUnits, Res.bindM] <;> rfl

end EsmSplit.Approaches.Operations

end

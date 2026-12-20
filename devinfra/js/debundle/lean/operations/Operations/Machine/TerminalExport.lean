module

public import Operations.Graph
public import Operations.Machine.DirectCall
public import Operations.Machine.TerminalCall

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

open HoistedFunctionLink in
/-- For a singleton lexical call the source check already determines both
machine cuts. A return assigns the exported cell if still allocated and resets
the region. Every other reply propagates before the job checkpoint. -/
theorem GraphState.applyAll_checkedTerminalExport {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {linked : CheckedLink state.installed World.probe []} {site : TerminalCall}
    (checked : terminalCall? linked = some site) {cells : EntryExports.Bindings} {name : Name}
    (resolved : EntryExports.resolve state.installed.entry linked.linked = .ok cells)
    (exported : (name, site.result) ∈ cells) (w : World) (d : Display) (n : Nat) :
    (∃ published, exports w next.layout.installed = some published ∧ (name, site.result) ∈ published) ∧
    (∃ f, let c := MachineTerminalCall.cut w d n linked.ready site f
      MachineSites.Reached state.installed d c ∧ MachineSites.Reached next.layout.installed d c ∧
      ∀ reply : Res w Val, c.resume reply = reply.bindM fun v t => .ok () {t.assign site.result v with region := 0}) ∧
    Machine.runProgram w d (n+15) state.installed = Machine.runProgram w d (n+15) next.layout.installed := by
  obtain ⟨f, left, right⟩ := MachineTerminalCall.both (applyAll_orderedLinks accepted ordered) checked w d n
  refine ⟨applyAll_exportCell accepted ordered resolved exported w, ⟨f, left, right, ?_⟩,
    MachineCheckpoint.transfer (left.before.trans right.before.symm)⟩
  intro reply
  cases reply <;> rfl

end EsmSplit.Approaches.Operations

end

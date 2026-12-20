module

public import Operations.Graph
public import Operations.Machine.Outer.Terminal

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink MachineOuter

/-- An ordered move preserves the exported address and both full runs up
to the job checkpoint. A reentrant handler can write through other exports
or queue jobs. Only a return binds the result and resets the region. -/
theorem GraphState.applyAll_outerTerminalExport {state next : GraphState} {ops : List Operation}
    {existing : List String} (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {linked : CheckedLink state.installed World.probe []} {site : TerminalCall}
    (checked : terminalCall? linked = some site) {cells : EntryExports.Bindings} {name : Name}
    (resolved : EntryExports.resolve state.installed.entry linked.linked = .ok cells)
    (exported : (name, site.result) ∈ cells) {w : World} (d : Display)
    (dispatch : Nat → Call w) (n : Nat) :
    let start := {linkState w d linked.ready with region := site.id + 1}
    let reply := dispatch (n+5) site.callee .undef [site.argument] start
    let finish := reply.bindM fun v t => .ok () {t.assign site.result v with region := 0}
    (∃ published, exports w next.layout.installed = some published ∧ (name, site.result) ∈ published) ∧
    linkedRun state.installed d dispatch (n+15) = finish ∧
    linkedRun next.layout.installed d dispatch (n+15) = finish := by
  exact ⟨applyAll_exportCell accepted ordered resolved exported w,
    (checkedTerminal (applyAll_orderedLinks accepted ordered) checked d dispatch n).2⟩

end EsmSplit.Approaches.Operations

end

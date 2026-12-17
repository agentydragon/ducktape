module

public import Operations.Graph
public import EsmSplit.CoreJS.OpenCall

public section

/-! Ordered graph guarantees for callers that supply their own direct-call
dispatcher. Both the prefix and terminal reply use that same dispatcher. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

open CoreJS.HoistedFunctionLink in
/-- After any number of checked direct initializer replies, the ordered result
has the same live state and the same remaining executable units. The next
call and the suffix need not have returned. -/
theorem GraphState.apply_afterPrefix {state next : GraphState} {op : Operation} {existing : List String}
    (accepted : state.apply op existing = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {w : World} {display : Display} {dispatch : Nat → Call w} {n : Nat}
    {rest : List LinkedUnit} {s : State w}
    (before : AfterPrefix state.installed display dispatch n rest s) :
    AfterPrefix next.layout.installed display dispatch n rest s := by
  obtain ⟨pair, ready, root, _, same, _⟩ := GraphState.apply_orderedLinks accepted ordered
  induction before with
  | start linked =>
    have eq := linked.equation.symm.trans (link_from_probe pair.before w display)
    simp only [Res.ok.injEq] at eq
    rw [executableUnits, eq.1, OrderedRegion.sameUnits_capture same, eq.2, ready]
    exact .start (pair.after.forWorld w display) (by rw [ready] at root; exact root)
  | runUnit _ ran ih => exact ih.runUnit ran
  | resume _ checked reply ih => exact ih.resume checked reply

open HoistedFunctionLink in
/-- An exported terminal call keeps its public cell after a checked log.
A return writes only that cell, provided the handler left it allocated.
A throw keeps the handler's entire state. Neither case assumes completion
of a reference run. -/
theorem GraphState.applyAll_terminalExport {state next : GraphState} {ops : List Operation}
    {existing : List String}
    (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    {linked : CheckedLink state.installed World.probe []} {site : TerminalCall}
    (checked : terminalCall? linked = some site) {cells : EntryExports.Bindings} {name : Name}
    (resolved : EntryExports.resolve state.installed.entry linked.linked = .ok cells)
    (exported : (name, site.result) ∈ cells)
    {w : World} (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    let output := next.layout.installed
    let atCall := { linkState w display linked.ready with region := site.id + 1 }
    let reply := dispatch (n + 2) site.callee .undef [site.argument] atCall
    let run := (link output >>= fun ms => DirectCallSchedule.run dispatch (n + 4) (unitsOf ms))
      (initialState w output.regions display)
    (∃ published, exports w output = some published ∧ (name, site.result) ∈ published) ∧
    (∀ v after, reply = .ok v after → ∃ final, run = .ok () final ∧
      final.cellAt site.result = (after.cellAt site.result).map (fun b => { b with value := some v }) ∧
      ∀ other, other ≠ site.result → final.cellAt other = after.cellAt other) ∧
    (∀ e after, reply = .throw e after → run = .throw e after) := by
  have links := GraphState.applyAll_orderedLinks accepted ordered
  obtain ⟨returns, throws⟩ := links.terminalReplies checked display dispatch n
  refine ⟨applyAll_exportCell accepted ordered resolved exported w, ?_, fun e after h => (throws e after h).2⟩
  intro v after h
  obtain ⟨final, resumed, _, run⟩ := returns v after h
  refine ⟨final, run, ?_⟩
  cases resumed
  exact ⟨after.cellAt_assign_self site.result v, after.cellAt_assign_other site.result v⟩

end EsmSplit.Approaches.Operations

end

module

public import Operations.Graph
public import EsmSplit.CoreJS.OpenCall

public section

/-! Ordered graph guarantees for callers that supply their own direct-call
dispatcher. The prefix, terminal reply and live export reads use that dispatcher. -/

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

/-- Observe a public binding in the state left by normal completion or
an uncaught throw. The address distinguishes aliases from equal values.
A model stop or fuel exhaustion gives no observation. -/
abbrev ExportRead {w : World} (p : Program) (display : Display) (dispatch : Nat → Call w) (fuel : Nat)
    (module name : String) (addr : Addr) (outcome : Except Val Unit) (reading : Res w Val) : Prop :=
  (∃ linked : CheckedLink p w display, ∃ cells,
    EntryExports.resolve module linked.linked = .ok cells ∧ (name, addr) ∈ cells) ∧
  ∃ final, attempt (link p >>= fun ms => DirectCallSchedule.run dispatch fuel (unitsOf ms))
    (initialState w p.regions display) = .ok outcome final ∧ readCell addr final = reading

/-- For every resolved original namespace, the same public reads are
possible in both installed programs. Dispatch can reenter and update a
binding or throw. Only resolution at link time is a premise, never a run. -/
theorem GraphState.applyKeepGoing_exportReads {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (ordered : (next.layout.proof matches .ordered _) = true)
    {m : CoreJS.Module} (original : m ∈ state.before.modules)
    {probe : CheckedLink state.installed World.probe []} {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve m.name probe.linked = .ok cells)
    {w : World} (display : Display) (dispatch : Nat → Call w) (fuel : Nat)
    (name : Name) (addr : Addr) (outcome : Except Val Unit) (reading : Res w Val) :
    ExportRead state.installed display dispatch fuel m.name name addr outcome reading ↔
      ExportRead next.layout.installed display dispatch fuel m.name name addr outcome reading := by
  obtain ⟨_, before, after, _, _, exports⟩ := applyKeepGoing_checkedLayout initialized run ordered w display
  have source : EntryExports.resolve m.name before.linked = .ok cells := by
    rw [congrArg CheckedLink.linked (OrderedMachine.unique before (probe.forWorld w display))]
    exact resolved
  obtain ⟨published, target, same⟩ := exports m original cells source
  have member {p : Program} {table} (checked : CheckedLink p w display)
      (found : EntryExports.resolve m.name checked.linked = .ok table) :
      (∃ linked : CheckedLink p w display, ∃ bindings,
        EntryExports.resolve m.name linked.linked = .ok bindings ∧ (name, addr) ∈ bindings) ↔
        (name, addr) ∈ table := by
    refine ⟨?_, fun h => ⟨checked, table, found, h⟩⟩
    rintro ⟨linked, bindings, resolved', h⟩
    rw [congrArg CheckedLink.linked (OrderedMachine.unique linked checked), found] at resolved'
    cases resolved'
    exact h
  have links := applyKeepGoing_orderedLinks run ordered
  unfold ExportRead
  rw [member before source, member after target, same.mem_iff]
  simp only [attempt, links.directCalls w display dispatch fuel]

end EsmSplit.Approaches.Operations

end

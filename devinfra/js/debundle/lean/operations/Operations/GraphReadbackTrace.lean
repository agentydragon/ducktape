module

public import Operations.GraphTrace
public import Operations.StartupTransfer

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A live namespace cell read from the exact ending of the machine before
job draining. The state includes the realm's pending job queue; this
claim does not execute queued jobs. The link, export address, result and final
state are kept together so an equal payload cannot stand in for the original
cell. -/
abbrev StartupTraceReadback (p : Program) {w : World} (display : Display) (fuel : Nat)
    (module name : String) (addr : Addr) (final : State w) (ending : Except Val Unit)
    (reading : Res w Val) : Prop :=
  ∃ target : CheckedLink p w display, ∃ cells,
    EntryExports.resolve module target.linked = .ok cells ∧ (name, addr) ∈ cells ∧
      (machineTrace fuel 0 (unitsOf target.linked) target.ready).thenRun (pure ()) =
        beforeJobs w display fuel p ∧
        (match ending with
        | .ok () => beforeJobs w display fuel p = .ok () final
        | .error value => beforeJobs w display fuel p = .throw value final) ∧
        readCell addr final = reading

/-- Transfer the pre-drain checkpoint to the decoded installation, keeping
the export address as well as its value. The checkpoint equality is checked
separately from the post-drain startup verdict by `checkBeforeJobs`. -/
theorem GraphState.applyKeepGoing_startupReadback {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)}
    {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    {actual : Except String Program} (decoded : actual = .ok next.checked.program)
    {w : World} {fuel : Nat} {final : State w} {ending : Except Val Unit}
    (source : CheckedLink state.installed w next.startupDisplay)
    (target : CheckedLink next.layout.installed w next.startupDisplay)
    (same : beforeJobs w next.startupDisplay fuel state.installed =
      beforeJobs w next.startupDisplay fuel next.layout.installed)
    (trace : (machineTrace fuel 0 (unitsOf source.linked) source.ready).thenRun (pure ()) =
      match ending with
      | .ok () => .ok () final
      | .error value => .throw value final)
    {original : CoreJS.Module} (originalMember : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name source.linked = .ok cells)
    {name : String} {addr : Addr} (member : (name, addr) ∈ cells) :
    (actual >>= (LinkedInput.installTemplates · next.templates)) = .ok next.layout.installed ∧
      StartupTraceReadback next.layout.installed next.startupDisplay fuel original.name name addr
        final ending (readCell addr final) := by
  have accepted := GraphState.applyKeepGoing_accepted run
  have installedGraph := GraphState.applyAll_installation initialized accepted
  have installed : (actual >>= (LinkedInput.installTemplates · next.templates)) =
      .ok next.layout.installed := by
    simpa only [decoded, bind, Except.bind] using installedGraph
  have baseline := GraphState.applyKeepGoing_baseline run
  have context := GraphState.applyKeepGoing_context run
  have exportsPreserved : PreservesPublicExports state.before.modules state.installed next.layout.installed := by
    rw [← context.1, ← baseline]
    exact next.preservesPublicExports
  rw [machineTrace_beforeJobs source, same] at trace
  obtain ⟨published, targetResolved, sameCells⟩ :=
    exportsPreserved source target original originalMember cells resolved
  refine ⟨installed, ?_⟩
  refine ⟨target, published, targetResolved, sameCells.mem_iff.mp member,
    machineTrace_beforeJobs target fuel, ?_, rfl⟩
  cases ending with
  | ok u => cases u; exact trace
  | error _ => exact trace

end EsmSplit.Approaches.Operations

end

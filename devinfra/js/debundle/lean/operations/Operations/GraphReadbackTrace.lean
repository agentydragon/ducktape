module

public import Operations.GraphTrace

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A live namespace cell read from the exact ending of one linked startup
trace. The link, export address, result and final state are kept together so
an equal payload cannot stand in for the original cell. -/
abbrev StartupTraceReadback (p : Program) {w : World} (display : Display) (fuel : Nat)
    (module name : String) (addr : Addr) (final : State w) (ending : Except Val Unit)
    (reading : Res w Val) : Prop :=
  ∃ target : CheckedLink p w display, ∃ cells,
    EntryExports.resolve module target.linked = .ok cells ∧ (name, addr) ∈ cells ∧
      StartupTrace target fuel final ending ∧
        (match ending with
        | .ok () => runProgram w display fuel p = .ok () final
        | .error value => runProgram w display fuel p = .throw value final) ∧
        readCell addr final = reading

/-- The accepted subset of a keep-going graph log carries a source startup
trace and its exact live export read to the final template-installed layout.
Installation is derived from the initialized graph and accepted log; no
ordered-layout premise or separate schedule check is needed. -/
theorem GraphState.applyKeepGoing_startupReadback {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)}
    {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (exactRun : next.layout.strength = .allOutcomes)
    {w : World} {display : Display} {fuel : Nat} {final : State w} {ending : Except Val Unit}
    (admitted : HostPromise.Worlds ps w) (source : CheckedLink state.installed w display)
    (trace : StartupTrace source fuel final ending)
    {original : CoreJS.Module} (originalMember : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name source.linked = .ok cells)
    {name : String} {addr : Addr} (member : (name, addr) ∈ cells) :
    LinkedInput.installTemplates next.checked.program next.templates = .ok next.layout.installed ∧
      StartupTraceReadback next.layout.installed display fuel original.name name addr final ending
        (readCell addr final) := by
  have accepted := GraphState.applyKeepGoing_accepted run
  have installed := GraphState.applyAll_installation initialized accepted
  have baselines := GraphState.applyKeepGoing_baselines run
  have publicExports : PreservesPublicExports state.before.modules state.installed next.layout.installed := by
    have public := next.preservesPublicExports
    rw [baselines.2.1, baselines.1] at public
    exact public
  have runs : Strength.Holds .allOutcomes (HostPromise.Worlds ps) state.installed next.layout.installed :=
    by
      have exactHolds := exactRun ▸ next.layout.holds
      rw [baselines.1, baselines.2.2] at exactHolds
      exact exactHolds
  obtain ⟨target, targetTrace⟩ := StartupTrace.transfer runs admitted source trace
  obtain ⟨published, targetResolved, sameCells⟩ :=
    publicExports source target original originalMember cells resolved
  refine ⟨installed, ?_⟩
  refine ⟨target, published, targetResolved, sameCells.mem_iff.mp member, targetTrace, ?_, rfl⟩
  cases ending with
  | ok =>
    obtain ⟨_, done⟩ := targetTrace
    exact traceProgram_normal target done
  | error _ =>
    obtain ⟨_, _, failed⟩ := trace
    exact (certifiedThrow runs admitted source failed).1

end EsmSplit.Approaches.Operations

end

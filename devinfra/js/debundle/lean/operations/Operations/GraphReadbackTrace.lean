module

public import Operations.GraphTrace

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A live namespace cell read from the exact ending of one synchronous linked
startup trace. The final state includes the realm's pending job queue; this
claim does not execute queued jobs. The link, export address, result and final
state are kept together so an equal payload cannot stand in for the original
cell. -/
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
trace under the final `startupDisplay` and its exact live export read to the
final template-installed layout. The synchronous outcome preserves the exact
final state, including pending realm jobs; it does not run them. Installation
is derived from the initialized graph and accepted log; no ordered-layout
premise or separate schedule check is needed. -/
theorem GraphState.applyKeepGoing_startupReadback {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)}
    {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (exactRun : next.layout.strength = .allOutcomes)
    {w : World} {fuel : Nat} {final : State w} {ending : Except Val Unit}
    (admitted : HostPromise.Worlds ps w)
    (source : CheckedLink state.installed w next.startupDisplay)
    (trace : StartupTrace source fuel final ending)
    {original : CoreJS.Module} (originalMember : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name source.linked = .ok cells)
    {name : String} {addr : Addr} (member : (name, addr) ∈ cells) :
    LinkedInput.installTemplates next.checked.program next.templates = .ok next.layout.installed ∧
      StartupTraceReadback next.layout.installed next.startupDisplay fuel original.name name addr
        final ending (readCell addr final) := by
  have accepted := GraphState.applyKeepGoing_accepted run
  have installed := GraphState.applyAll_installation initialized accepted
  have baseline := GraphState.applyKeepGoing_baseline run
  have context := GraphState.applyKeepGoing_context run
  have promiseBaseline : next.promises = ps :=
    context.2.trans (GraphState.init_promises initialized)
  have admittedNext : HostPromise.Worlds next.promises w := by
    rw [promiseBaseline]
    exact admitted
  have runs : Strength.Holds .allOutcomes (HostPromise.Worlds next.promises) state.installed next.layout.installed := by
    have exactHolds := exactRun ▸ next.layout.holds
    rw [baseline, promiseBaseline] at exactHolds
    exact exactHolds
  have publicExports : PreservesPublicExports state.before.modules state.installed next.layout.installed := by
    have public := next.preservesPublicExports
    rw [context.1, baseline] at public
    exact public
  obtain ⟨target, targetTrace⟩ := StartupTrace.transfer runs admittedNext source trace
  have sourceEquation : link next.installed (initialState w next.installed.regions next.startupDisplay) =
      .ok source.linked source.ready := by
    simpa only [baseline] using source.equation
  let sourceNext : CheckedLink next.installed w next.startupDisplay :=
    ⟨source.linked, source.ready, sourceEquation⟩
  have originalMemberNext : original ∈ next.before.modules := by
    rw [context.1]
    exact originalMember
  obtain ⟨published, targetResolved, sameCells⟩ :=
    publicExports sourceNext target original originalMemberNext cells resolved
  refine ⟨installed, ?_⟩
  refine ⟨target, published, targetResolved, sameCells.mem_iff.mp member, targetTrace, ?_, rfl⟩
  cases ending with
  | ok =>
    obtain ⟨_, done⟩ := targetTrace
    exact traceProgram_normal target done
  | error _ =>
    obtain ⟨_, _, failed⟩ := trace
    exact (certifiedThrow runs admittedNext source failed).1

end EsmSplit.Approaches.Operations

end

module

public import Operations.GraphTrace
public import Operations.StartupTransfer
public import Operations.TraceObservation

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- The linked machine trace immediately before job draining. Only normal
completion and a throw supply a state from which to read a live cell. -/
abbrev StartupTrace {p w d} (link : CheckedLink p w d) (fuel : Nat)
    (paused : State w) (error : Option Val) : Prop :=
  (machineTrace fuel 0 (unitsOf link.linked) link.ready).thenRun (pure ()) =
    MachineCheckpoint.ending error paused paused

/-- Transfer a checked machine checkpoint and its live entry bindings.
Normal startup continues with the FIFO drain; a throw retains the same
value, writes and pending queue without running another job. -/
theorem StartupTrace.transfer {ps p q allow w d fuel paused error}
    (checked : Checked ps p q allow) (source : CheckedLink p w d) (target : CheckedLink q w d)
    (same : beforeJobs w d fuel p = beforeJobs w d fuel q)
    (trace : StartupTrace source fuel paused error) :
    StartupTrace target fuel paused error ∧
    Machine.runProgram w d fuel q =
      (match (generalizing := false) error with
       | none => Machine.drainJobs fuel fuel paused
       | some e => .throw e paused) ∧
    ∀ cells, LinkedBehavior.exports w p = some cells → ∀ name addr, (name, addr) ∈ cells →
      ∃ published, LinkedBehavior.exports w q = some published ∧ (name, addr) ∈ published := by
  unfold StartupTrace at *
  rw [machineTrace_beforeJobs source, same] at trace
  refine ⟨(machineTrace_beforeJobs target fuel).trans trace, MachineCheckpoint.production trace, ?_⟩
  obtain ⟨left, right, first, last, perm⟩ := checked.exports w
  intro cells resolved name addr member
  obtain rfl := Option.some.inj (resolved.symm.trans first)
  exact ⟨right, last, perm.mem_iff.mp member⟩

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

open CoreJS.LinkedBehavior.JobObservation in
/-- A staged live read fixes the pre-drain observation at any sufficient
bound. In particular a throwing startup still roots its queued work.
No post-drain equivalence follows just from observing a live cell. -/
theorem StartupTraceReadback.observes {p w d fuel module name addr final ending reading}
    (checked : StartupTraceReadback (w := w) p d fuel module name addr final ending reading)
    (obs : Observation w) :
    (∃ n, ObservesAt .beforeDrain (beforeJobs w d n p) obs) ↔
      ObservesAt .beforeDrain (match ending with
        | .ok () => .ok () final
        | .error value => .throw value final) obs := by
  obtain ⟨_, _, _, _, _, run, _⟩ := checked
  cases ending with
  | ok u =>
    cases u
    exact checkpointRun_observesAt (point := .beforeDrain) run (by simp) obs
  | error _ =>
    exact checkpointRun_observesAt (point := .beforeDrain) run (by simp) obs

/-- A staged throw bypasses the drain, preserving the exact state. -/
theorem StartupTraceReadback.threw {p w d fuel module name addr final v reading}
    (checked : StartupTraceReadback (w := w) p d fuel module name addr final (.error v) reading) :
    Machine.runProgram w d fuel p = .throw v final := by
  obtain ⟨_, _, _, _, _, run, _⟩ := checked
  exact MachineCheckpoint.production (error := some v) (s := final) run

open CoreJS.LinkedBehavior.JobObservation in
/-- The completed program exposes the work retained at the staged throw,
including captures beyond the public binding that was read. -/
theorem StartupTraceReadback.throw_retained {p w d fuel module name addr final v reading node}
    (checked : StartupTraceReadback (w := w) p d fuel module name addr final (.error v) reading)
    (kept : Retained final node) (exit : Exit) (jobs : Array Job) (expected : Option (Obj ⊕ CoreJS.Binding)) :
    (∃ n obs, Observes (Machine.runProgram w d n p) exit obs ∧
      obs.jobs = jobs ∧ obs.retained node = expected) ↔
    exit = (if v.engineError then .stop else .user v) ∧ jobs = final.jobs ∧ expected = content final node :=
  checkpointRun_retained (point := .completed) (v := v) checked.threw ⟨rfl, rfl⟩ kept exit jobs expected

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
    reinstall actual next.templates = .ok next.layout.installed ∧
      StartupTraceReadback next.layout.installed next.startupDisplay fuel original.name name addr
        final ending (readCell addr final) := by
  have accepted := GraphState.applyKeepGoing_accepted run
  have installedGraph := GraphState.applyAll_installation initialized accepted
  have installed : reinstall actual next.templates =
      .ok next.layout.installed := by
    rw [decoded]
    exact installedGraph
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

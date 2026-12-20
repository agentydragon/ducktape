module

public import Operations.Machine.Outer.Publication
public import Operations.TraceObservation

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

variable {p q : Program} {w : World} {d : Display}

/-- Only outer calls use the supplied dispatcher. The production checkpoint
runs the ordinary machine jobs after a normal return and leaves a throw alone. -/
def runAt (l : CheckedLink p w d) (point : Checkpoint) (dispatch : Nat → Call w) (fuel : Nat) :
    Res w Unit :=
  let result := run dispatch fuel (unitsOf l.linked) l.ready
  match point with
  | .beforeDrain => result
  | .completed => MachineSites.checkpoint fuel result

theorem runAt_machine (l : CheckedLink p w d) (point : Checkpoint) (fuel : Nat) :
    runAt l point Machine.call fuel = checkpointRun point w d fuel p := by
  cases point <;> simp only [runAt, run_machine, checkpointRun, MachineCheckpoint.finish,
    beforeJobs, M.bind_apply, l.equation, MachineSites.checkpoint]

theorem Ready.runAt_eq (aligned : Ready p q) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (point : Checkpoint) (dispatch : Nat → Call w) (fuel : Nat) :
    runAt l point dispatch fuel = runAt r point dispatch fuel := by
  simp only [runAt, aligned.runs l r dispatch fuel]

/-- The public name must resolve to the requested cell, even if another
cell holds the same value. Keep the startup exit separate from any failure
of the read itself, such as a binding left uninitialized by a throw. -/
def readExport (l : CheckedLink p w d) (point : Checkpoint) (dispatch : Nat → Call w) (fuel : Nat)
    (moduleName name : Name) (addr : Addr) : Option (Except Val Unit × Res w Val) :=
  match EntryExports.resolve moduleName l.linked with
  | .error _ => none
  | .ok cells =>
    if (name, addr) ∈ cells then
      match runAt l point dispatch fuel with
      | .ok () final => some (.ok (), readCell addr final)
      | .throw e final => some (.error e, readCell addr final)
      | _ => none
    else none

theorem readExport_iff (l : CheckedLink p w d) (point : Checkpoint) (dispatch : Nat → Call w)
    (fuel : Nat) (moduleName name : Name) (addr : Addr) (outcome : Except Val Unit) (reading : Res w Val) :
    readExport l point dispatch fuel moduleName name addr = some (outcome, reading) ↔
      ∃ cells, EntryExports.resolve moduleName l.linked = .ok cells ∧ (name, addr) ∈ cells ∧
        ∃ final, runAt l point dispatch fuel = (match outcome with
          | .ok () => .ok () final
          | .error e => .throw e final) ∧
          readCell addr final = reading := by
  cases found : EntryExports.resolve moduleName l.linked with
  | error => simp [readExport, found]
  | ok cells =>
    by_cases member : (name, addr) ∈ cells
    · cases outcome <;> cases ran : runAt l point dispatch fuel <;>
        simp [readExport, found, member, ran, and_assoc]
    · simp [readExport, found, member]

/-- Only the retained log's final layout needs ordered evidence. A single
probe resolution suffices for every world, display, outer dispatch and
bound, on both sides of the job drain. No successful run is assumed. -/
theorem applyKeepGoing_exportReads {ps entry input} {state next : GraphState}
    {ops : List Operation} {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (log : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (ordered : (next.layout.proof matches .ordered _) = true)
    (aligned : Ready state.installed next.layout.installed)
    {m : CoreJS.Module} (original : m ∈ state.before.modules)
    {probe : CheckedLink state.installed World.probe []} {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve m.name probe.linked = .ok cells)
    (before : CheckedLink state.installed w d) (after : CheckedLink next.layout.installed w d)
    (point : Checkpoint) (dispatch : Nat → Call w) (fuel : Nat) (name : Name) (addr : Addr) :
    readExport before point dispatch fuel m.name name addr =
      readExport after point dispatch fuel m.name name addr := by
  obtain ⟨_, l, r, _, _, exports⟩ :=
    GraphState.applyKeepGoing_checkedLayout initialized log ordered w d
  rw [OrderedMachine.unique l before, OrderedMachine.unique r after] at exports
  have source : EntryExports.resolve m.name before.linked = .ok cells := by
    rw [OrderedMachine.unique before (probe.forWorld w d)]
    exact resolved
  obtain ⟨published, target, same⟩ := exports m original cells source
  simp only [readExport, source, target, same.mem_iff,
    aligned.runAt_eq before after point dispatch fuel]

end EsmSplit.Approaches.Operations.MachineOuter

end

module

public import Operations.GraphRealization
public import Operations.MachineStartupEvidence
public import Operations.StartupTransfer

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineStartup

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {p : Program} {w : World} {fuel : Nat}

structure Staged (input : GraphInput) (next : GraphState) (tree : EsmSplit.ModuleFiles.Readback)
    (src : Evidence ps p w next.startupDisplay fuel) where
  decoded : GraphRealization.decode input next tree = .ok next.checked.program
  installed : reinstall (GraphRealization.decode input next tree) next.templates = .ok next.layout.installed
  exactLayout : Strength.Holds .allOutcomes (HostPromise.Worlds ps) p next.layout.installed
  target : Evidence ps next.layout.installed w next.startupDisplay fuel
  sameUnits : target.evaluated = src.evaluated
  sameFinal : target.final = src.final
  ordered : (next.layout.proof matches .ordered _) = true →
    OrderedMachine.Evidence next.installed next.layout.installed

theorem Staged.both {input next tree} {src : Evidence ps p w next.startupDisplay fuel}
    (s : Staged input next tree src) :
    HostPromise.Worlds ps w ∧
    Machine.runProgram w next.startupDisplay fuel p = .ok () src.final ∧
    Machine.runProgram w next.startupDisplay fuel next.layout.installed = .ok () src.final :=
  ⟨src.admitted, src.normal, by rw [← s.sameFinal]; exact s.target.normal⟩

theorem Staged.beforeDrain {input next tree} {src : Evidence ps p w next.startupDisplay fuel}
    (s : Staged input next tree src) :
    Machine.runUnits fuel (unitsOf src.linked.linked) src.linked.ready =
      Machine.runUnits fuel (unitsOf s.target.linked.linked) s.target.linked.ready := by
  rw [src.units, s.target.units, s.sameUnits]

/-- A successful ordered check used the saved scope proof. Recover it
even when the log transported the schedule across the equal baseline and
promise profile. Equality at a single checkpoint alone would not suffice. -/
theorem ordered_of_transfer {qs a q d n} (promises : qs = ps) (baseline : a = p)
    {proof : MoveProof qs a q} {saved : OrderedPlacement a q} (ordered : proof = .ordered saved)
    {pair : CheckedProbePair p q} {hw : HostPromise.Worlds ps w}
    {l : CheckedLink p w d} {r : CheckedLink q w d} {same}
    (checked : checkBeforeJobs hw l r n (some ⟨pair, promises ▸ baseline ▸ proof⟩) = .ok same) :
    OrderedMachine.Evidence a q := by
  subst proof qs a
  cases found : saved.before? pair (n+8) with
  | none =>
    simp [checkBeforeJobs, scheduleBefore?, CheckedSchedule.machineRoute, MachineRoute.before?, found] at checked
  | some _ =>
    have present := ((saved.before?_isSome_iff pair (n+8)).mp (by simp [found])).1
    exact (saved.machine.get present).down

/-- Use the accepted log's saved schedule at its final display, in the
world admitted by the source run. -/
def stage {entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (log : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (tree : EsmSplit.ModuleFiles.Readback)
    {n : Nat} (src : Evidence ps state.installed w next.startupDisplay (n+8)) :
    Except String (Staged input next tree src) := do
  let ⟨decoded⟩ ← ConstructedOutput.checkDecodedOutput (GraphRealization.decode input next tree)
    next.checked.program
  let .isTrue strength := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
    | throw "expected all-outcomes layout"
  have installed : reinstall (GraphRealization.decode input next tree) next.templates = .ok next.layout.installed := by
    rw [decoded]
    exact GraphState.applyAll_installation initialized (GraphState.applyKeepGoing_accepted log)
  have promises := (GraphState.applyKeepGoing_context log).2.trans (GraphState.init_promises initialized)
  have baseline := GraphState.applyKeepGoing_baseline log
  have holds : Strength.Holds .allOutcomes (HostPromise.Worlds ps) state.installed next.layout.installed := by
    rw [← baseline, ← promises, ← strength]
    exact next.layout.holds
  let original ← state.originalLink
  let saved ← next.layout.link
  let schedule : CheckedSchedule ps state.installed next.layout.installed :=
    ⟨⟨original.link, saved⟩, promises ▸ baseline ▸ next.layout.proof⟩
  let target := saved.forWorld w next.startupDisplay
  match checked : checkBeforeJobs src.admitted src.linked target n (some schedule) with
  | .error why => throw why
  | .ok ⟨same⟩ =>
    return ⟨decoded, installed, holds, carry src target same, rfl, rfl, by
      intro ordered
      cases h : next.layout.proof with
      | behavioral => simp [h] at ordered
      | ordered _ => exact ordered_of_transfer promises baseline h checked⟩

end EsmSplit.Approaches.Operations.MachineStartup

end

module

public import Operations.Graph.Realization
public import Operations.Machine.StartupEvidence
public import Operations.Startup.Transfer

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineStartup

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {p : Program} {w : World} {fuel : Nat}

structure Staged (input : GraphInput) (next : GraphState) (tree : EsmSplit.ModuleFiles.Readback)
    (src : Evidence ps p w next.startupDisplay fuel) where
  decoded : GraphRealization.decode input next tree = .ok next.checked.program
  installed : reinstall (GraphRealization.decode input next tree) next.templates = .ok next.layout.installed
  strength : next.layout.strength = .allOutcomes
  target : Evidence ps next.layout.installed w next.startupDisplay fuel
  sameUnits : target.evaluated = src.evaluated
  sameFinal : target.final = src.final
  family : Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p next.layout.installed))
  ordered : (next.layout.proof matches .ordered _) = true →
    OrderedMachine.Evidence next.installed next.layout.installed ∧ family.isSome = true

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
  let original ← state.originalLink
  let saved ← next.layout.link
  let target := saved.forWorld w next.startupDisplay
  match tag : next.layout.proof with
  | .ordered placement =>
    let pair : CheckedProbePair next.installed next.layout.installed :=
      ⟨baseline.symm ▸ original.link, saved⟩
    match found : MachineFamily.orderedFor? ps pair placement with
    | none => throw "ordered layout lacks all-budget machine evidence"
    | some ⟨checked⟩ =>
      have family : MachineFamily.CheckedFor (HostPromise.Worlds ps) state.installed next.layout.installed :=
        baseline ▸ checked
      have present := ((MachineFamily.orderedFor?_iff ps pair placement).mp (by simp [found])).1
      let same := family.before w src.admitted next.startupDisplay (n+8)
      return ⟨decoded, installed, strength, carry src target same, rfl, rfl, some ⟨family⟩, fun _ =>
        ⟨(placement.machine.get present).down, rfl⟩⟩
  | .initial _ | .certified _ | .behavioral .. =>
    let schedule : CheckedSchedule ps state.installed next.layout.installed :=
      ⟨⟨original.link, saved⟩, promises ▸ baseline ▸ next.layout.proof⟩
    if let some ⟨family⟩ := schedule.checkedFor? then
      let same := family.before w src.admitted next.startupDisplay (n+8)
      return ⟨decoded, installed, strength, carry src target same, rfl, rfl, some ⟨family⟩, by simp [tag]⟩
    let ⟨same⟩ ← checkBeforeJobs src.admitted src.linked target n (some schedule)
    return ⟨decoded, installed, strength, carry src target same, rfl, rfl, none, by simp [tag]⟩

end EsmSplit.Approaches.Operations.MachineStartup

end

module

public import Operations.StartupTransfer
public import Operations.SuspendExchange
public import EsmSplit.CoreJS.HostAdmission

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineStartup

open CoreJS CoreJS.LinkedBehavior SuspendExchange

variable {ps : List HostPromise} {p q : Program} {w : World} {d : Display} {fuel : Nat}

/-- A bounded normal startup in the suspending semantics. The two states
separate evaluation from the drain; neither queue shape nor settlement of
any particular promise is part of normality. -/
structure Evidence (ps : List HostPromise) (p : Program) (w : World) (d : Display) (fuel : Nat) where
  admitted : HostPromise.Worlds ps w
  linked : CheckedLink p w d
  evaluated : State w
  final : State w
  units : startup linked fuel = .ok () evaluated
  drained : Machine.drainJobs fuel fuel evaluated = .ok () final

theorem Evidence.normal (e : Evidence ps p w d fuel) :
    Machine.runProgram w d fuel p = .ok () e.final :=
  completes e.linked e.units e.drained

/-- Check observations and guarded heap restrictions in the supplied world.
A successful link or an empty queue alone never suffices. -/
def produce (ps : List HostPromise) (p : Program) (d : Display) (fuel : Nat)
    {facts : HostPremises} (observed : facts.Satisfied w) :
    Except String (Evidence ps p w d fuel) := do
  let linked := (← checkLink p).forWorld w d
  let ⟨evidence⟩ ← HostPromise.admitStartup observed linked.ready ps
  match units : startup linked fuel with
  | .ok () evaluated =>
    match drained : Machine.drainJobs fuel fuel evaluated with
    | .ok () final => return ⟨evidence.admitted, linked, evaluated, final, units, drained⟩
    | .fuel => throw "machine drain exhausted"
    | _ => throw "machine drain did not complete normally"
  | .fuel => throw "machine evaluation exhausted"
  | _ => throw "machine evaluation did not complete normally"

/-- Equal linked evaluation transports the very same drain, including
any jobs enqueued by earlier resumptions. -/
def carry (src : Evidence ps p w d fuel) (target : CheckedLink q w d)
    (same : startup src.linked fuel = startup target fuel) : Evidence ps q w d fuel :=
  ⟨src.admitted, target, src.evaluated, src.final, same.symm.trans src.units, src.drained⟩

structure Staged (input : GraphInput) (next : GraphState) (tree : EsmSplit.ModuleFiles.Readback)
    (src : Evidence ps p w next.startupDisplay fuel) where
  decoded : GraphRealization.decode input next tree = .ok next.checked.program
  installed : reinstall (GraphRealization.decode input next tree) next.templates = .ok next.layout.installed
  exactLayout : Strength.Holds .allOutcomes (HostPromise.Worlds ps) p next.layout.installed
  target : Evidence ps next.layout.installed w next.startupDisplay fuel
  sameUnits : target.evaluated = src.evaluated
  sameFinal : target.final = src.final

theorem Staged.both {input next tree} {src : Evidence ps p w next.startupDisplay fuel}
    (s : Staged input next tree src) :
    HostPromise.Worlds ps w ∧
    Machine.runProgram w next.startupDisplay fuel p = .ok () src.final ∧
    Machine.runProgram w next.startupDisplay fuel next.layout.installed = .ok () src.final :=
  ⟨src.admitted, src.normal, by rw [← s.sameFinal]; exact s.target.normal⟩

theorem Staged.beforeDrain {input next tree} {src : Evidence ps p w next.startupDisplay fuel}
    (s : Staged input next tree src) :
    startup src.linked fuel = startup s.target.linked fuel := by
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
  have holds : Strength.Holds .allOutcomes (HostPromise.Worlds ps) state.installed next.layout.installed := by
    rw [← baseline, ← promises, ← strength]
    exact next.layout.holds
  let original ← state.originalLink
  let saved ← next.layout.link
  let schedule : CheckedSchedule ps state.installed next.layout.installed :=
    ⟨⟨original.link, saved⟩, promises ▸ baseline ▸ next.layout.proof⟩
  let target := saved.forWorld w next.startupDisplay
  let some ⟨same⟩ := transferUnits ps src.linked target n (some schedule) (.admitted src.admitted)
    | throw "unsupported machine schedule"
  return ⟨decoded, installed, holds, carry src target same, rfl, rfl⟩

end EsmSplit.Approaches.Operations.MachineStartup

end

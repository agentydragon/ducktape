module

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
    Machine.runProgram true w d fuel p = .ok () e.final :=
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
  installed : (GraphRealization.decode input next tree >>=
    (LinkedInput.installTemplates · next.templates)) = .ok next.layout.installed
  exactLayout : Strength.Holds .allOutcomes (HostPromise.Worlds ps) p next.layout.installed
  target : Evidence ps next.layout.installed w next.startupDisplay fuel
  sameUnits : target.evaluated = src.evaluated
  sameFinal : target.final = src.final

theorem Staged.both {input next tree} {src : Evidence ps p w next.startupDisplay fuel}
    (s : Staged input next tree src) :
    HostPromise.Worlds ps w ∧
    Machine.runProgram true w next.startupDisplay fuel p = .ok () src.final ∧
    Machine.runProgram true w next.startupDisplay fuel next.layout.installed = .ok () src.final :=
  ⟨src.admitted, src.normal, by rw [← s.sameFinal]; exact s.target.normal⟩

/-- The final display and promises are fixed by the accepted log. For
exchanged layouts, count bounds the reordered prefix on both links. -/
def stage {entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (log : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (tree : EsmSplit.ModuleFiles.Readback) (count : Nat)
    {n : Nat} (src : Evidence ps state.installed w next.startupDisplay (n+8)) :
    Except String (Staged input next tree src) := do
  let ⟨decoded⟩ ← ConstructedOutput.checkDecodedOutput (GraphRealization.decode input next tree)
    next.checked.program
  let .isTrue strength := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
    | throw "expected all-outcomes layout"
  have installed : (GraphRealization.decode input next tree >>=
      (LinkedInput.installTemplates · next.templates)) = .ok next.layout.installed := by
    rw [decoded]
    exact GraphState.applyAll_installation initialized (GraphState.applyKeepGoing_accepted log)
  have holds : Strength.Holds .allOutcomes (HostPromise.Worlds ps) state.installed next.layout.installed := by
    have promises := (GraphState.applyKeepGoing_context log).2.trans (GraphState.init_promises initialized)
    rw [← GraphState.applyKeepGoing_baseline log, ← promises, ← strength]
    exact next.layout.holds
  if ordered : (next.layout.proof matches .ordered _) = true then
    let target := (← checkLink next.layout.installed).forWorld w next.startupDisplay
    let .isTrue ok := (inferInstance : Decidable
        (OrderedMachine.compatible (OrderedMachine.active src.linked) (OrderedMachine.active target) = true))
      | throw "unsupported ordered machine scope"
    have same := OrderedMachine.beforeDrain (GraphState.applyKeepGoing_orderedLinks log ordered)
      src.linked target ok n
    return ⟨decoded, installed, holds, carry src target same, rfl, rfl⟩
  else
    let c ← SuspendExchange.check state.installed next.layout.installed count n
    let target := c.pair.after.forWorld w next.startupDisplay
    have same : startup src.linked (n+8) = startup target (n+8) := by
      rw [OrderedMachine.unique src.linked (c.pair.before.forWorld w next.startupDisplay)]
      exact c.beforeDrain w next.startupDisplay
    return ⟨decoded, installed, holds, carry src target same, rfl, rfl⟩

end EsmSplit.Approaches.Operations.MachineStartup

end

module

public import Operations.Machine.Checkpoint
public import EsmSplit.CoreJS.Host.HostAdmission
public import EsmSplit.CoreJS.Modules.LinkWorld

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineStartup

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {p q : Program} {w : World} {d : Display} {fuel : Nat}

/-- A bounded normal startup in the suspending semantics. The two states
separate evaluation from the drain; neither queue shape nor settlement of
any particular promise is part of normality. -/
structure Evidence (ps : List HostPromise) (p : Program) (w : World) (d : Display) (fuel : Nat) where
  admitted : HostPromise.Worlds ps w
  linked : CheckedLink p w d
  evaluated : State w
  final : State w
  units : Machine.runUnits fuel (unitsOf linked.linked) linked.ready = .ok () evaluated
  drained : Machine.drainJobs fuel fuel evaluated = .ok () final

theorem Evidence.beforeJobs_eq (e : Evidence ps p w d fuel) :
    beforeJobs w d fuel p = .ok () e.evaluated := by
  simp only [beforeJobs, M.bind_apply, e.linked.equation, e.units]

theorem Evidence.normal (e : Evidence ps p w d fuel) :
    Machine.runProgram w d fuel p = .ok () e.final :=
  MachineCheckpoint.of_drain (error := none) e.beforeJobs_eq e.drained

/-- Check observations and guarded heap restrictions in the supplied world.
A successful link or an empty queue alone never suffices. -/
def produce (ps : List HostPromise) (p : Program) (d : Display) (fuel : Nat)
    {facts : HostPremises} (observed : facts.Satisfied w) :
    Except String (Evidence ps p w d fuel) := do
  let linked := (← checkLink p).forWorld w d
  let ⟨evidence⟩ ← HostPromise.admitStartup observed linked.ready ps
  match units : Machine.runUnits fuel (unitsOf linked.linked) linked.ready with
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
    (same : beforeJobs w d fuel p = beforeJobs w d fuel q) : Evidence ps q w d fuel :=
  ⟨src.admitted, target, src.evaluated, src.final, by
    simpa only [beforeJobs, M.bind_apply, target.equation] using same.symm.trans src.beforeJobs_eq,
    src.drained⟩

end EsmSplit.Approaches.Operations.MachineStartup

end

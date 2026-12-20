module

public import Operations.CheckpointSelection
public import Operations.Machine.Schedule
public import Operations.SuspendedPrefix

@[expose] public section

/-! Check a changed schedule once. A prefix may inspect the probe link,
independently of the deployment world and display. Equality before the FIFO
drain includes the saved activations, host state and handed objects.
Only a separate source witness below can establish a modeled ending. -/

namespace EsmSplit.Approaches.Operations.MachineFamily

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {p q : Program} {w : World} {d : Display} {fuel : Nat}

def check (p q : Program) : Except String (Checked p q) := do
  let pair ← checkProbePair p q
  checkWith (prepare pair (scheduleRows pair)) fun us vs => do
    let ⟨runs⟩ ← SuspendExchange.budgetPrefix pair.before.ready 0 us vs
    return ⟨fun w d k => runs w d k (.inr rfl)⟩

/-- A throw returns the synchronous state, even when a later host
checkpoint drains jobs. Normal startup includes that drain. -/
abbrev ending (error : Option Val) (paused final : State w) :=
  MachineCheckpoint.ending error paused final

structure Observed (p : Program) (w : World) (d : Display) (fuel : Nat)
    (error : Option Val) (paused final : State w) : Prop where
  user : ∀ e, error = some e → e.engineError = false
  before : beforeJobs w d fuel p = ending error paused paused
  drained : Machine.drainJobs fuel fuel paused = .ok () final
  run : Machine.runProgram w d fuel p = ending error paused final

variable {error : Option Val} {paused final : State w}

theorem observe (user : ∀ e, error = some e → e.engineError = false)
    (hit : beforeJobs w d fuel p = ending error paused paused)
    (drain : Machine.drainJobs fuel fuel paused = .ok () final) :
    Observed p w d fuel error paused final :=
  ⟨user, hit, drain, MachineCheckpoint.of_drain hit drain⟩

/-- Transport any facts about the two states without re-running the
candidate, including identities across the host checkpoint. -/
theorem Checked.transfer (c : Checked p q)
    (source : Observed p w d fuel error paused final) :
    Observed q w d fuel error paused final :=
  observe source.user ((c.before w d fuel).symm.trans source.before) source.drained

/-- Exact synchronous outcome and two shared checkpoints. The caller
chooses the expected user exception (or none for a normal branch). -/
structure Branch (p q : Program) (w : World) (d : Display) (fuel : Nat) (error : Option Val) where
  paused : State w
  final : State w
  source : Observed p w d fuel error paused final
  target : Observed q w d fuel error paused final

/-- Only the source executes. Reject missing replies, engine diagnostics,
violations, fuel exhaustion and an incomplete job drain. -/
def Checked.branch (c : Checked p q) (w : World) (d : Display) (fuel : Nat)
    (error : Option Val) : Except String (Branch p q w d fuel error) := do
  let reached ← MachineCheckpoint.select (beforeJobs w d fuel p) error
  match drain : Machine.drainJobs fuel fuel reached.paused with
  | .ok () t =>
    let source := observe reached.user reached.hit drain
    return ⟨reached.paused, t, source, c.transfer source⟩
  | _ => throw "incomplete checkpoint"

end EsmSplit.Approaches.Operations.MachineFamily

end

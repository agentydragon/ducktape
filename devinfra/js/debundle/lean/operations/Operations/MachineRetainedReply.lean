module

public import Operations.CallbackBinding
public import Operations.MachineDirectCall
public import EsmSplit.CoreJS.VisibleCallback

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineDirectCall

open CoreJS CoreJS.HoistedFunctionLink

variable {w : World} {n : Nat}

/-- Two linked initializers hand out the same object. A normal reply
initializes the destination in the callback's successor, then runs the
checked suffix and the production job checkpoint. A thrown reply skips
both and preserves the state at the throw. -/
structure Retained (p q : Program) (d : Display) (c : MachineSites.Cut w n .lexical)
    (name : String) (a : Addr) (o : Obj) where
  slot : Nat
  handed : State w
  sent : toW (.obj a) c.atCall = .ok (.handle slot) handed
  held : CallbackHandle.Holds handed slot a o
  normal : ∀ v next,
    MachineReply slot (n+4) (.host name (.prim .undef) [.handle slot] false) handed (.ok v) next →
    let start := c.after v next
    let outcome := (Machine.runUnits (n+15) c.rest start).bindM (fun _ => Machine.drainJobs (n+15) (n+15))
    (next.cellAt c.result = some ⟨none, false⟩ → start.cellAt c.result = some ⟨some v, false⟩) ∧
    (∀ cell, cell ≠ c.result → start.cellAt cell = next.cellAt cell) ∧
    Machine.runProgram w d (n+15) p = outcome ∧ Machine.runProgram w d (n+15) q = outcome
  thrown : ∀ e next,
    MachineReply slot (n+4) (.host name (.prim .undef) [.handle slot] false) handed (.error e) next →
    Machine.runProgram w d (n+15) p = .throw e next ∧ Machine.runProgram w d (n+15) q = .throw e next

/-- Keep the canonical slot as executable data. Both links have already
proved the same continuation for every result, not just this host reply. -/
def retained {p q : Program} {d : Display} {c : MachineSites.Cut w n .lexical}
    {name : String} {a : Addr} {o : Obj}
    (left : Reached p d c) (right : Reached q d c)
    (callee : c.callee = .host name) (arg : c.argument = .obj a)
    (route : hostFallback c.atCall name a) (allocated : c.atCall.objAt a = some o) :
    Retained p q d c name a o := by
  let ⟨slot, handed, ⟨sent, held⟩⟩ := handoffWitness allocated
  have call := dispatch callee arg route sent
  have same := MachineCheckpoint.transfer (left.before.trans right.before.symm)
  refine ⟨slot, handed, sent, held, ?_, ?_⟩
  · intro v next reply
    refine ⟨?_, State.cellAt_assign_other next c.result v, ?_⟩
    · intro empty
      change (next.assign c.result v).cellAt c.result = _
      rw [State.cellAt_assign_self, empty]
      rfl
    rw [← same, MachineCheckpoint.finish, left.before, call, reply.converse]
    exact ⟨rfl, rfl⟩
  · intro e next reply
    rw [← same, MachineCheckpoint.finish, left.before, call, reply.converse]
    exact ⟨rfl, rfl⟩

end EsmSplit.Approaches.Operations.MachineDirectCall

end

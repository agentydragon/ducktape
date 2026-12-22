module

public import Operations.Machine.DirectCall
public import EsmSplit.CoreJS.Callback.CallbackHandle
public import EsmSplit.CoreJS.Footprint.Frame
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
  let ⟨slot, handed, ⟨sent, info⟩⟩ := CallbackHandle.send c.atCall a
  have held := info.holds allocated
  have call := dispatch callee arg route sent
  have same := MachineCheckpoint.transfer (left.before.trans right.before.symm)
  refine ⟨slot, handed, sent, held, ?_, ?_⟩
  · intro v next reply
    refine ⟨?_, ?_, ?_⟩
    · intro empty
      change (next.assign c.result v).cellAt c.result = _
      rw [State.cellAt_assign_self, empty]
      rfl
    · intro cell other
      change (next.assign c.result v).cellAt cell = _
      exact cellAt_modify next c.result _ cell other
    rw [← same, MachineCheckpoint.finish, left.before, call, reply.converse]
    exact ⟨rfl, rfl⟩
  · intro e next reply
    rw [← same, MachineCheckpoint.finish, left.before, call, reply.converse]
    exact ⟨rfl, rfl⟩

/-- Recover the actual callback and its canonical slot at a shared
registration. A native call that handles the object locally is not a handoff. -/
def checkRetained {p q : Program} {d : Display} {c : MachineSites.Cut w n .lexical}
    (left : Reached p d c) (right : Reached q d c) (name : String) :
    Except String (Σ a o, Retained p q d c name a o) := do
  let .isTrue callee := (inferInstance : Decidable (c.callee = .host name))
    | throw "the saved alias did not resolve to the registration host"
  match arg : c.argument with
  | .obj a =>
    let .isTrue route := (inferInstance : Decidable (hostFallback c.atCall name a = true))
      | throw "registration did not use the retained host route"
    match allocated : c.atCall.objAt a with
    | some o => return ⟨a, o, retained left right callee arg route allocated⟩
    | none => throw "the callback object was not live at registration"
  | _ => throw "registration did not receive an object"

end EsmSplit.Approaches.Operations.MachineDirectCall

end

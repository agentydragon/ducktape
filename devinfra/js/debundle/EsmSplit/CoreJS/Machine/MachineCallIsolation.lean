module

import EsmSplit.CoreJS.Machine.Frame.MachineEntryFrame
import EsmSplit.CoreJS.Machine.Frame.MachineResumeFrame
import EsmSplit.CoreJS.Machine.Frame.MachineUnwindFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineFrameRules
public import EsmSplit.CoreJS.Machine.Frame.MachineInvocationFrame

@[expose] public section

namespace CoreJS.Machine

/-- Complete frames for all mutually recursive machine entries. -/
theorem machineFrames {W : World} {G r R A} (n : Nat) (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) : MachineFramed W G r R A n :=
  machineFrames_of_enter_resume n away objects cell intrinsic
    (fun k _ prev inner roots control safe _ _ =>
      enter_frame k prev away objects cell intrinsic inner roots control safe)
    (fun k _ prev _ roots => resume_frame away objects cell intrinsic k prev roots)

/-- A statement can change a binding's value (including inside a reentrant
call), but any returned state still has each previously writable binding.
The fresh row exists only to instantiate the machine frame. -/
theorem execStmt_preservesWritable {W : World} (n : Nat) (env : Env) (stmt : Stmt) (s : State W) :
    (execStmt n env stmt s).StateOutcome (fun t => ∀ a, Writable s a → Writable t a) := by
  obtain ⟨r, nz, outside, safe, access⟩ := existsUnusedRegion s env.nodes
  have away : Away r (fun _ => False) (fun node => node.addr.region ≠ r) :=
    ⟨fun _ h => h, fun _ _ h => h⟩
  have frames := machineFrames (W := W) (G := fun _ => True) n away
    (fun _ h => h.1) (fun _ h => h.1) (fun _ => Ne.symm nz)
  have statement := (frames.execute [] (by simp) (.stmt env stmt, []) ⟨safe, savedRoots_nil⟩).bind
    fun _ ok => ok.flow_frame
  exact (statement.preserves s access ⟨outside, trivial⟩).mapState fun _ h => h.writable

/-- Transport the destination guard across the actual successful prefix at
its own budget. No knowledge of the callee or the binding's new value is needed. -/
theorem runUnits_preservesWritable {W : World} {n : Nat} {pre : List LinkedUnit} {s t : State W}
    {a : Addr} (done : runUnits n pre s = .ok () t) (initial : Writable s a) : Writable t a := by
  induction pre generalizing s with
  | nil => cases done; exact initial
  | cons u us ih =>
    obtain ⟨_, _, first, rest⟩ := bind_ok done
    obtain ⟨mid, ran, rfl⟩ := inRegion_ok_state first
    have keeps := execStmt_preservesWritable n u.env u.stmt {s with region := u.id+1}
    rw [ran] at keeps
    exact ih rest (keeps a initial)

end CoreJS.Machine

end

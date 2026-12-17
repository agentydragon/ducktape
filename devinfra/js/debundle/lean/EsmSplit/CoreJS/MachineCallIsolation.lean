module

public import EsmSplit.CoreJS.CallIsolation
import EsmSplit.CoreJS.MachineEntryFrame
import EsmSplit.CoreJS.MachineResumeFrame
public import EsmSplit.CoreJS.MachineUnwindFrame
public import EsmSplit.CoreJS.PrivateReplay

@[expose] public section

namespace CoreJS.Machine

abbrev OutsideRow (r : Nat) := Unprotected r (fun _ => False)

theorem outside_iff (r : Nat) (node : HeapNode) :
    CallIsolation.outside r node = true ↔ OutsideRow r node := by
  cases node <;> simp [CallIsolation.outside, HeapNode.addr, OutsideRow, Unprotected]

/-- Complete frames for all mutually recursive machine entries. -/
theorem machineFrames {W : World} {G r R A} (n : Nat) (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) : MachineFramed W G r R A n :=
  machineFrames_of_enter_resume n away objects cell intrinsic
    (fun k _ prev inner roots control safe _ _ =>
      enter_frame k prev away objects cell intrinsic inner roots control safe)
    (fun k _ prev _ roots => resume_frame away objects cell intrinsic k prev roots)

/-- Both the initial call and every later job can allocate outside the
private row. Region zero must remain available for intrinsics. -/
theorem outsideRowFrames (W : World) {r : Nat} (nz : r ≠ 0) (n : Nat) :
    MachineFramed W (fun _ => True) r (fun _ => False) (OutsideRow r) n :=
  machineFrames n (unprotected_away r _) (fun _ h => h.1)
    (fun _ h => ⟨h.1, id⟩) (fun _ => Ne.symm nz)

/-- Keep the frame itself: its preservation law also transports allocation of
a public result cell through a reentrant call. -/
theorem isolatedCallFrame {W : World} {s : State W} {a : Addr}
    {roots : List (Option Addr)} {callee : Val} {args : List Val}
    (ok : CallIsolation.isolated s a roots callee args) (n : Nat) :
    let m := call (W := W) n callee .undef args
    FramesAt a.region (fun _ => False) m s ∧
    (m s).Accessible roots (OutsideRow a.region) (SafeVal (OutsideRow a.region)) := by
  simp only [CallIsolation.isolated, Bool.and_eq_true, bne_iff_ne, List.all_eq_true, outside_iff] at ok
  obtain ⟨⟨⟨⟨nz, region⟩, access⟩, fn⟩, arguments⟩ := ok
  have closed := accessOk_sound access
  simp only [outside_iff] at closed
  have framed := outsideRowFrames W nz n
  have f := framed.calls roots closed.supplied callee .undef args fn (by simp [SafeVal, Val.nodes]) arguments
  exact ⟨f.framesAt s closed ⟨region, trivial⟩, f.accessible s closed ⟨region, trivial⟩⟩

/-- A full dispatch may reenter through a host request. The frame at the
dispatch budget covers those calls as well as the returned or thrown value;
the job checkpoint is a separate computation. -/
theorem isolatedCall {W : World} {s : State W} {a : Addr}
    {roots : List (Option Addr)} {callee : Val} {args : List Val}
    (ok : CallIsolation.isolated s a roots callee args) (n : Nat)
    (value : Val) :
    let m := call (W := W) n callee .undef args
    m (s.assign a value) = PrivateFrame.replay a value (m s) ∧
    (m s).Accessible roots (OutsideRow a.region) (SafeVal (OutsideRow a.region)) ∧
    (m s).StateOutcome (fun t => t.cellAt a = s.cellAt a) := by
  obtain ⟨frame, access⟩ := isolatedCallFrame ok n
  obtain ⟨same, keep⟩ := frame.replayAssign a value
  exact ⟨same, access, keep⟩

end CoreJS.Machine

end

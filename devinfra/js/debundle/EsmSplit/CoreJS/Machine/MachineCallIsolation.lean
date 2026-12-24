module

public import EsmSplit.CoreJS.CallIsolation
import EsmSplit.CoreJS.Machine.Frame.MachineEntryFrame
import EsmSplit.CoreJS.Machine.Frame.MachineResumeFrame
import EsmSplit.CoreJS.Machine.Frame.MachineUnwindFrame
public import EsmSplit.CoreJS.Private.PrivateReplay
public import EsmSplit.CoreJS.Machine.Frame.MachineFrameRules
public import EsmSplit.CoreJS.Machine.Frame.MachineInvocationFrame

@[expose] public section

namespace CoreJS.Machine

abbrev OutsideRow (r : Nat) := Unprotected r (fun _ => False)

/-- A private row is never the realm's. -/
theorem outsideRow_realm {r : Nat} (nz : r ≠ 0) (node : HeapNode) (zero : node.addr.region = 0) : OutsideRow r node := by
  have away : node.addr.region ≠ r := zero ▸ nz.symm
  cases node with
  | obj => exact away
  | cell => exact ⟨away, not_false⟩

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

module

public import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Request.Frame
public import EsmSplit.CoreJS.Transition

public section

namespace CoreJS

variable {w : World}

/-- Running in a unit's allocation region commutes with replacing the hidden
rows. Only success resets the active region. Throws and unknowns retain their
own exit state; fuel and promise failures carry no state to restore. -/
theorem ReachFrame.inRegion_restore {α : Type} {G q R cells A} {P : α → Prop} {m : M w α}
    (frame : ReachFrame G q R cells A P m) {id : Nat} (runs : Runs G q (id + 1))
    {s : State w} (access : Access cells A s) (H C) :
    inRegion id m (s.put q H C) = (inRegion id m s).put q H C ∧
      (inRegion id m s).Accessible cells A P := by
  let entry := { s with region := id + 1 }
  have ready : Access cells A entry := access.withRegion _
  have same := frame.replace entry H C ready runs
  have keep := frame.accessible entry ready runs
  rw [inRegion_result, inRegion_result]
  dsimp only [entry] at same keep
  change m { s.put q H C with region := id + 1 } = _ at same
  rw [same]
  cases result : m { s with region := id + 1 } with
  | ok v t =>
    rw [result] at keep
    exact ⟨rfl, keep.1, keep.2.withRegion 0⟩
  | throw | unknown | fuel | violated =>
    rw [result] at keep
    exact ⟨rfl, keep⟩

namespace Machine

open LinkedBehavior

variable {q n : Nat} {u : LinkedUnit} {P : Flow → Prop} {s : State w}

/-- Restore both rows around the full machine result, including abrupt exits. -/
theorem unit_restore_of_frame (outside : u.id + 1 ≠ q)
    (frame : ReachFrame (fun _ => True) q (fun _ => False) [] (Outside q) P
      (execStmt n u.env u.stmt : M w Flow))
    (access : Access [] (Outside q) s) (H C) :
    inRegion u.id (execStmt n u.env u.stmt) (s.put q H C) =
      (inRegion u.id (execStmt n u.env u.stmt) s).put q H C ∧
      (inRegion u.id (execStmt n u.env u.stmt) s).Accessible [] (Outside q) P :=
  frame.inRegion_restore ⟨outside, trivial⟩ access H C

/-- The isolated statement only needs a frame for the free names it
captures. Scope agreement transports that frame to the linked environment. -/
theorem unit_restore (isolated : IsolatedUnit q u)
    (frame : ReachFrame (fun _ => True) q (fun _ => False) [] (Outside q) P
      (execStmt n (u.env.capture u.stmt.free) u.stmt : M w Flow))
    (scope : ∀ t : State w, execStmt n (u.env.capture u.stmt.free) u.stmt t = execStmt n u.env u.stmt t)
    (access : Access [] (Outside q) s) (H C) :
    inRegion u.id (execStmt n u.env u.stmt) (s.put q H C) =
      (inRegion u.id (execStmt n u.env u.stmt) s).put q H C ∧
      (inRegion u.id (execStmt n u.env u.stmt) s).Accessible [] (Outside q) P := by
  rw [funext scope] at frame
  exact unit_restore_of_frame (u := u) isolated.1 frame access H C

/-- Only rows in the prefix need a frame. The postcondition may vary
from unit to unit: the schedule discards the result of each statement. -/
structure IsolatedStep (w : World) (n q : Nat) (u : LinkedUnit) : Prop where
  isolated : IsolatedUnit q u
  framed : ∃ P, ReachFrame (fun _ => True) q (fun _ => False) [] (Outside q) P
    (execStmt n (u.env.capture u.stmt.free) u.stmt : M w Flow)
  scope : ∀ s : State w, execStmt n (u.env.capture u.stmt.free) u.stmt s = execStmt n u.env u.stmt s

/-- Restore before entering an arbitrary suffix, or in the exit state if
an earlier statement stopped. The suffix need not respect the exclusion:
it may immediately observe or overwrite either restored row. -/
theorem runUnits_restore (pre suffix : List LinkedUnit)
    (steps : ∀ u ∈ pre, IsolatedStep w n q u) (access : Access [] (Outside q) s) (H C) :
    runUnits n (pre ++ suffix) (s.put q H C) =
      ((runUnits n pre s).put q H C).bindM (fun _ => runUnits n suffix) ∧
    (runUnits n pre s).Accessible [] (Outside q) (fun _ => True) := by
  induction pre generalizing s with
  | nil => exact ⟨rfl, trivial, access⟩
  | cons u us ih =>
    have head := steps u List.mem_cons_self
    obtain ⟨_, frame⟩ := head.framed
    obtain ⟨same, keep⟩ := unit_restore head.isolated frame head.scope access H C
    obtain ⟨id, stmt, env⟩ := u
    simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at same keep
    simp only [List.cons_append, runUnits, M.bind_apply, same]
    cases h : inRegion id (execStmt n env stmt) s <;> rw [h] at keep
    case ok f t =>
      exact ih (fun v hv => steps v (List.mem_cons_of_mem _ hv)) keep.2
    all_goals exact ⟨rfl, keep⟩

/-- Recover the successful-completion criterion with the same final state
and budget in both directions. -/
theorem runUnits_restore_ok (pre suffix : List LinkedUnit)
    (steps : ∀ u ∈ pre, IsolatedStep w n q u) (access : Access [] (Outside q) s) (H C)
    (final : State w) :
    runUnits n (pre ++ suffix) (s.put q H C) = .ok () final ↔
      ∃ t, runUnits n pre s = .ok () t ∧ runUnits n suffix (t.put q H C) = .ok () final := by
  rw [(runUnits_restore pre suffix steps access H C).1]
  cases runUnits n pre s <;> simp [Res.put, Res.bindM]

end Machine

end CoreJS

end

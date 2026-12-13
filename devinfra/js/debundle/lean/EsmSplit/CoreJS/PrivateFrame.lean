module

public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.Scope

@[expose] public section

namespace CoreJS.PrivateFrame

variable {w : World} {s : State w} {a : Addr} {roots : List (Option Addr)}

abbrev Visible (r : Nat) := Unprotected r (fun _ => False)

/-- Check the free bindings of the actual linked unit, not its whole module.
Allocating into the private region is forbidden even for a constant. -/
def permits (r : Nat) (u : LinkedUnit) : Bool :=
  u.id + 1 != r && (u.env.capture u.stmt.free).nodes.all fun node => node.addr.region != r

def replay (a : Addr) (v : Val) {α : Type} : Res w α → Res w α
  | .ok x t => .ok x (t.assign a v)
  | .throw e t => .throw e (t.assign a v)
  | .unknown why t => .unknown why (t.assign a v)
  | .fuel => .fuel
  | .violated why => .violated why

/-- A complete binding observation at every public root agrees, including
initialization status and mutability. -/
theorem publicCell {t : State w} {b : Addr} (access : Access roots (Visible a.region) t)
    (publicRoot : some b ∈ roots) (v : Val) :
    (t.assign a v).cellAt b = t.cellAt b :=
  State.cellAt_assign_other _ _ _ _ fun h => (access.supplied b publicRoot).1 (congrArg Addr.region h)

private theorem patch (s t : State w) (a : Addr) (v : Val)
    (keep : Preserves a.region (fun _ => False) s t) :
    t.put a.region (s.heap[a.region]?.getD #[])
      ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }) =
      t.assign a v := by
  simp only [State.put, State.assign, ← keep.heap, ← keep.cells, set!_same rfl]
  rw [modify_eq_set! _ _ _ #[]]

private theorem unit {id st env} (nz : a.region ≠ 0)
    (access : Access roots (Visible a.region) s) (allowed : permits a.region (id, st, env))
    (v : Val) (n : Nat) :
    runUnit n env id st (s.assign a v) = replay a v (runUnit n env id st s) ∧
    (runUnit n env id st s).Accessible roots (Visible a.region) (fun _ => True) ∧
    (runUnit n env id st s).StateOutcome (fun t => t.cellAt a = s.cellAt a) := by
  simp only [permits, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, Bool.and_eq_true,
    bne_iff_ne, List.all_eq_true] at allowed
  have closed : Env.Safe (Visible a.region) (env.capture st.free) := by
    intro node mem
    have h := allowed.2 node mem
    cases node with
    | obj => exact h
    | cell => exact ⟨h, fun h => h⟩
  have frame := (evaluatorFrames w nz (R := fun _ => False) (fun _ _ h => h) n).stmt
    roots _ st closed
  rw [capture_faithful n env st st.free (fun _ h => h)] at frame
  let start := { s with region := id + 1 }
  have scope : Access roots (Visible a.region) start := access.withRegion _
  have runs : Runs (fun _ => True) a.region start.region := ⟨allowed.1, trivial⟩
  have eq := frame.replace start (start.heap[a.region]?.getD #[])
    ((start.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }) scope runs
  rw [patch start start a v (Preserves.refl _ _ _)] at eq
  have keep := frame.preserves start scope runs
  have safe := frame.accessible start scope runs
  have beginEq : { s.assign a v with region := id + 1 } = start.assign a v := rfl
  simp only [runUnit, inRegion_result, beginEq, eq]
  cases h : execStmt n env st start <;>
    simp only [h, Res.Preserves, Res.Accessible] at keep safe
  all_goals
    simp only [start] at *
    simp only [Res.put, replay, Res.Accessible, Res.StateOutcome, true_and, and_self]
  all_goals
    rw [patch _ _ a v keep]
    simp only [State.cellAt, keep.cells]
  · exact ⟨rfl, safe.2.withRegion _, trivial⟩
  · exact ⟨trivial, safe, trivial⟩
  · exact ⟨trivial, safe, trivial⟩

/-- Both runs have the same outcome tag. A normal or throwing run differs
only by the given assignment; thrown references remain in the visible graph.
No completion premise is needed. -/
theorem suffix (nz : a.region ≠ 0) (access : Access roots (Visible a.region) s)
    (us : List LinkedUnit) (allowed : us.all (permits a.region)) (v : Val) (n : Nat) :
    runUnits n us (s.assign a v) = replay a v (runUnits n us s) ∧
    (runUnits n us s).Accessible roots (Visible a.region) (fun _ => True) ∧
    (runUnits n us s).StateOutcome (fun t => t.cellAt a = s.cellAt a) := by
  induction us generalizing s with
  | nil => exact ⟨rfl, ⟨trivial, access⟩, rfl⟩
  | cons u us ih =>
    obtain ⟨id, st, env⟩ := u
    simp only [List.all_cons, Bool.and_eq_true] at allowed
    obtain ⟨eq, safe, kept⟩ := unit nz access allowed.1 v n
    simp only [runUnits, M.bind_apply, eq]
    cases h : runUnit n env id st s <;>
      simp only [h, Res.Accessible, Res.StateOutcome] at safe kept
    · obtain ⟨same, visible, untouched⟩ := ih safe.2 allowed.2
      rw [← kept]
      exact ⟨same, visible, untouched⟩
    all_goals exact ⟨rfl, safe, kept⟩

end CoreJS.PrivateFrame

end

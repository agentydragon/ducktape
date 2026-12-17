module

public import Operations.MixedSeedPivot
public import Operations.SeedReadRun
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.ThrowEquivalent

public section

namespace EsmSplit.Approaches.Operations.MixedSeedPivot
open CoreJS CoreJS.LinkedBehavior

/-- At depth three the numeric prefix of a padded read also finishes. -/
private theorem read (h : MachineMixedReads.Reads c u) (live : s.cellAt c = some ⟨some v,m⟩)
    (n : Nat) : unitStep (n+3) u (s : State w) = .ok .normal {s with region := 0} := by
  cases h with
  | bare id x env bound => exact SeedReadPivot.readRun bound live id (n+1)
  | padded id k x env bound =>
    have same : execStmt (n+3) env (.expr (.seq (.num k) (.var x))) =
        (execStmt (n+3) env (.expr (.var x)) : M w Flow) := by
      simp only [execStmt, evalExpr, pure_bind]
    change CoreJS.inRegion id _ s = _
    rw [same]
    exact SeedReadPivot.readRun bound live id (n+1)

private theorem window (n : Nat) (ws suffix : List LinkedUnit)
    (all : ∀ u ∈ ws, MachineMixedReads.Reads c u) (live : s.cellAt c = some ⟨some v,m⟩)
    (root : s.region = 0) :
    runUnits (n+3) (ws ++ suffix) (s : State w) = runUnits (n+3) suffix s := by
  induction ws with
  | nil => rfl
  | cons u us ih =>
    have keep : ({s with region := 0} : State w) = s := by cases s; simp_all
    rw [List.cons_append, runUnits_cons_apply, read (all u List.mem_cons_self) live n, keep]
    exact ih fun u hu => all u (List.mem_cons_of_mem _ hu)

theorem Rows.above (h : Rows s us vs) (w : World) (d : Display) (n : Nat) :
    runUnits (n+3) us (linkState w d s) = runUnits (n+3) vs (linkState w d s) := by
  cases h with
  | @swap seed id writer env x name v kind e c b first rest vs write cell reads away owned frame budget operand target =>
    rw [← runUnits_same (n+3) target.same]
    let mid := linkState w d (reached s c v)
    have live : mid.cellAt c = some ⟨some (.num v), b.mutable⟩ := by
      change (s.assign c (.num v)).cellAt c = _
      rw [State.cellAt_assign_self, cell]
      rfl
    let pivot : LinkedUnit := (id,.decl kind name e,env)
    have seedStep := SeedReadPivot.seedRun (s := linkState w d s) write seed (n+1) v
    simp only [List.cons_append, runUnits_cons_apply (n+3) (seed,.decl .const x (.num v),writer),
      unitStep, LinkedUnit.env, LinkedUnit.stmt, LinkedUnit.id, seedStep]
    change runUnits (n+3) ((first :: rest) ++ [pivot]) mid = runUnits (n+3) (pivot :: first :: rest) mid
    rw [window n _ [pivot] reads live rfl]
    simp only [runUnits_cons_apply (n+3) pivot]
    cases ran : unitStep (n+3) pivot mid with
    | ok f t =>
      obtain ⟨H,C,rfl⟩ := (localPivotOk_sound (W := w) owned (n+3)).inRegion_put ran
      let out : State w := {mid.put (id+1) H C with region := 0}
      have kept : out.cellAt c = mid.cellAt c := by
        change (mid.put (id+1) H C).cellAt c = _
        rw [State.cellAt_put, ite_eq_right away]
      change runUnits (n+3) [] out = runUnits (n+3) (first :: rest) out
      simpa only [List.append_nil] using (window n _ [] reads (kept.trans live) rfl).symm
    | _ => rfl

/-- Observations of non-fuel outcomes can be raised to the common read depth. -/
theorem Rows.holds {pair : CheckedProbePair p q}
    (h : Rows pair.before.ready (unitsOf pair.before.linked) (unitsOf pair.after.linked))
    (initial : pair.before.ready = pair.after.ready) (ps : List HostPromise) :
    Strength.upToStop.Holds (HostPromise.Worlds ps) p q := by
  apply pair.upToStop_of_above initial 3
  intro w _ d k
  dsimp only
  rw [h.above w d k]
  exact ⟨fun _ => Iff.rfl, fun _ _ _ _ => Iff.rfl, fun _ _ _ => Iff.rfl⟩

end EsmSplit.Approaches.Operations.MixedSeedPivot
end

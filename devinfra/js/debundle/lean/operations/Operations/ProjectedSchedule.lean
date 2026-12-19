module

public import Operations.ScheduleFrontier
public import Operations.SemanticCut
public import EsmSplit.CoreJS.Eval

public section

namespace EsmSplit.Approaches.Operations.ProjectedSchedule

open CoreJS SemanticCut ScheduleFrontier

/-- The validator checks the permutation and the supplied footprints.
The caller separately certifies source legality and exclusion of extra
dependencies on each candidate crossing. -/
structure Plan where
  source : List Nat
  target : List Nat
  effect : Nat → Effect
  rank : Nat → Nat
  edge : Nat → Nat → Prop
  accepted : Accepted effect rank source target
  legal : Legal edge (fun _ => False) source
  free : ∀ i ∈ source, ∀ j ∈ source, rank j < rank i → Independent (effect i) (effect j) → ¬edge i j

variable {w : World}

/-- Evidence for one bound and one semantics on the common occurrence map. -/
structure Cuts (a : Plan) (row : Nat → LinkedUnit) (run : List LinkedUnit → M w Unit)
    (s : State w) where
  I : (Nat → Prop) → State w → Prop
  initial : I (fun _ => False) s
  step : ∀ x ∈ a.source, ∀ E t u, Enabled a.edge E x → I E t →
    run [row x] t = .ok () u → I (add E x) u
  pair : ∀ i ∈ a.source, ∀ j ∈ a.source, a.rank j < a.rank i → Independent (a.effect i) (a.effect j) →
    ∀ E t, Enabled a.edge E i → Enabled a.edge E j → I E t →
      run [row i,row j] t = run [row j,row i] t

variable {a : Plan} {row : Nat → LinkedUnit} {run : List LinkedUnit → M w Unit} {s : State w}

/-- Carry membership as well as legality: preservation is needed only for
source occurrences, even though Closed quantifies over arbitrary lists. -/
theorem common (cuts : Cuts a row run s) (empty : run [] = pure ())
    (append : ∀ xs ys, run (xs ++ ys) = (run xs >>= fun _ => run ys)) :
    run (a.source.map row) s = run (a.target.map row) s := by
  let P := fun xs => a.source.Perm xs ∧ Legal a.edge (fun _ => False) xs ∧
    run (xs.map row) s = run (a.source.map row) s
  have closed : Closed a.effect a.rank P := by
    intro pre i j tail inv ind before
    refine ⟨before.1.trans (List.Perm.append_left pre (List.Perm.swap j i tail)), ?_⟩
    have hi : i ∈ a.source := before.1.mem_iff.mpr (List.mem_append_right pre List.mem_cons_self)
    have hj : j ∈ a.source := before.1.mem_iff.mpr (List.mem_append_right pre (List.mem_cons_of_mem i List.mem_cons_self))
    apply indexed row run append cuts.I empty pre tail cuts.initial (a.free i hi j hj inv ind)
      _ (cuts.pair i hi j hj inv ind) before.2
    intro x mem
    exact cuts.step x (before.1.mem_iff.mpr (List.mem_append_left _ mem))
  exact (transferOfScan a.accepted.perm a.accepted.ordered a.accepted.scanned
    closed ⟨.refl _, a.legal, rfl⟩).2.2.symm

theorem eval (fuel : Nat) (cuts : Cuts a row (runUnits fuel) s) :
    runUnits fuel (a.source.map row) s = runUnits fuel (a.target.map row) s :=
  common cuts rfl (OrderedRows.append _ (execStmt fuel) (fun _ _ => rfl) rfl)

theorem machine (fuel : Nat) (cuts : Cuts a row (Machine.runUnits fuel) s) :
    Machine.runUnits fuel (a.source.map row) s = Machine.runUnits fuel (a.target.map row) s :=
  common cuts rfl (OrderedRows.append _ (Machine.execStmt fuel) (fun _ _ => rfl) rfl)

end EsmSplit.Approaches.Operations.ProjectedSchedule

end

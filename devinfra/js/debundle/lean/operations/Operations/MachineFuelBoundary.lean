module

public import Operations.InstalledExact
public import EsmSplit.CoreJS.OrderedRunComparison
public import EsmSplit.CoreJS.ThrowEquivalent

namespace EsmSplit.Approaches.Operations.MachineFuelBoundary

open CoreJS CoreJS.LinkedBehavior

-- Each branch arm visits four literals and three comma operators. The
-- true arm nests one level deeper than the balanced false arm.
def two : Expr := .seq .null .null
def branch : Stmt := .expr (.cond (.var "live") (.seq (.seq two .null) .null) (.seq two two))
def write : Stmt := .decl .var "live" (.bool true)
def lastRow : Nat × Stmt := (2, .expr .null)
def names : List (Name × Name) := [("live", "live")]

public def source : Program :=
  ⟨"entry.mjs", [⟨"entry.mjs", [], [(0, branch), (1, write), lastRow], names⟩]⟩

-- Move just statement 1 into a module imported before the entry body.
public def moved : Program :=
  ⟨"entry.mjs", [⟨"entry.mjs", [⟨"write.mjs", names⟩], [(0, branch), lastRow], names⟩,
    ⟨"write.mjs", [], [(1, write)], names⟩]⟩

private theorem sortThree {α : Type} (a b c : α) (swap : Bool) :
    (if swap then [(1, b), (0, a), (2, c)] else [(0, a), (1, b), (2, c)]).mergeSort
      (fun (x y : Nat × α) => decide (x.1 ≤ y.1)) = [(0, a), (1, b), (2, c)] := by
  let input := if swap then [(1, b), (0, a), (2, c)] else [(0, a), (1, b), (2, c)]
  have perm : input.Perm [(0, a), (1, b), (2, c)] := by
    cases swap
    · exact .refl _
    · exact .swap _ _ _
  have hp := (List.mergeSort_perm input (fun x y => decide (x.1 ≤ y.1))).trans perm
  refine hp.eq_of_pairwise (le := fun x y => x.1 ≤ y.1) (fun x y hx hy h k => ?_) ?_ (by simp)
  · have hx' := hp.mem_iff.mp hx
    simp only [List.mem_cons, List.not_mem_nil, or_false] at hx' hy
    rcases hx' with rfl | rfl | rfl <;> rcases hy with rfl | rfl | rfl <;> first | rfl | contradiction
  · exact (List.pairwise_mergeSort (fun _ _ _ h k => by simp at h k ⊢; omega)
      (fun _ _ => by simp; omega) _).imp fun h => by simpa using h

def ready (w : World) (d : Display) : State w :=
  { initialState w 3 d with cells := #[#[], #[], #[⟨some .undef, true⟩], #[]] }

def entryEnv : Env := ⟨[("live", ⟨2, 0⟩)], .undef, none⟩

private theorem ids {w : World} :
    (checkIdentities [(0, branch), (1, write), lastRow] : M w Unit) = pure () := by
  simp [checkIdentities, lastRow]

public def left (w : World) (d : Display) : CheckedLink source w d := by
  refine ⟨[(source.modules[0], entryEnv)], ready w d, ?_⟩
  have tops : source.tops = [(0, branch), (1, write), lastRow] :=
    sortThree branch write lastRow.2 false
  simp only [link, linkUsingScopes, tops, ids, pure_bind, M.bind_apply]
  let linked : List (CoreJS.Module × Env) := [(source.modules[0], entryEnv)]
  have sorted : (unitsOf linked).mergeSort (fun x y => decide (x.id ≤ y.id)) =
      [(0, branch, entryEnv), (1, write, entryEnv), (2, lastRow.2, entryEnv)] :=
    sortThree (branch, entryEnv) (write, entryEnv) (lastRow.2, entryEnv) false
  change (do initFunctions ((unitsOf linked).mergeSort _); pure linked) _ = _
  rw [sorted]
  rfl

public def right (w : World) (d : Display) : CheckedLink moved w d := by
  refine ⟨[(moved.modules[1], entryEnv), (moved.modules[0], entryEnv)], ready w d, ?_⟩
  have tops : moved.tops = [(0, branch), (1, write), lastRow] :=
    sortThree branch write lastRow.2 true
  simp only [link, linkUsingScopes, tops, ids, pure_bind, M.bind_apply]
  let linked : List (CoreJS.Module × Env) := [(moved.modules[1], entryEnv), (moved.modules[0], entryEnv)]
  have sorted : (unitsOf linked).mergeSort (fun x y => decide (x.id ≤ y.id)) =
      [(0, branch, entryEnv), (1, write, entryEnv), (2, lastRow.2, entryEnv)] :=
    sortThree (branch, entryEnv) (write, entryEnv) (lastRow.2, entryEnv) true
  change (do initFunctions ((unitsOf linked).mergeSort _); pure linked) _ = _
  rw [sorted]
  rfl

def finalState (w : World) (d : Display) : State w :=
  { ready w d with cells := #[#[], #[], #[⟨some (.bool true), true⟩], #[]] }

/-- The machine takes sixteen ticks on either branch: reading the condition,
four literal visits and three comma operators, including their continuations.
The write and the common last statement each fit in the same per-unit fuel. -/
private theorem checkpoints (w : World) (d : Display) (n : Nat) :
    let result : Res w Unit := if n < 16 then .fuel else .ok () (finalState w d)
    beforeJobs w d n source = result ∧ beforeJobs w d n moved = result := by
  simp only [beforeJobs, M.bind_apply, (left w d).equation, (right w d).equation]
  rcases n with _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | _ | n <;>
    constructor <;> rfl

private theorem machine (ps : List HostPromise) : MachineFamily.CheckedFor (HostPromise.Worlds ps) source moved :=
  ⟨(CheckedProbePair.mk (left _ _) (right _ _)).sameExports rfl,
    fun w _ d n => (checkpoints w d n).1.trans (checkpoints w d n).2.symm⟩

private theorem publicCells : PreservesPublicExports source.modules source moved := by
  intro w d l r owner member cells found
  have hl := (Res.ok.inj (l.equation.symm.trans (left w d).equation)).1
  have hr := (Res.ok.inj (r.equation.symm.trans (right w d).equation)).1
  rcases List.mem_singleton.mp member with rfl
  refine ⟨cells, ?_, List.Perm.refl _⟩
  rw [hl] at found
  rw [hr]
  exact found

/-- At depth five the original takes the balanced branch before writing true;
the moved write selects the deeper branch and the same depth runs out. -/
private theorem mismatch {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w) :
    ¬ Strength.Holds .allOutcomes (HostPromise.Worlds ps) source moved := by
  intro same
  have eq := same w hw [] 5
  rw [run_after_link 5 (left _ _), run_after_link 5 (right _ _)] at eq
  change Res.ok () (finalState w []) = .fuel at eq
  cases eq

private theorem completes {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w) (d : Display) :
    StartupCompletes ps source d w referenceFuel := by
  refine ⟨hw, finalState w d, ?_⟩
  rw [MachineCheckpoint.finish, (checkpoints w d referenceFuel).1]
  rfl

/-- Both linked CoreJS programs finish on the suspending machine in the same
state at reference fuel. This still does not entail recursive all-outcomes.
The discrepancy is bounded: we claim neither acceptance by the checker
nor a difference in unbounded behavior. -/
public theorem counterexample {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w) (d : Display) :
    Nonempty (CheckedProbePair source moved) ∧
    (left w d).ready = (right w d).ready ∧
    InstalledExact ps source.modules source moved ∧
    StartupAt ps source moved d w referenceFuel ∧
    ¬ Strength.Holds .allOutcomes (HostPromise.Worlds ps) source moved := by
  let receipt : InstalledExact ps source.modules source moved := ⟨machine ps, publicCells⟩
  exact ⟨⟨⟨left _ _, right _ _⟩⟩, rfl, receipt, receipt.startup (completes hw d), mismatch hw⟩

/-- The pair lacks ordered links, which would supply the recursive proof. -/
public theorem notOrdered : ¬ HoistedFunctionLink.OrderedLinks source moved :=
  fun links => (counterexample (ps := []) (w := World.probe) (by simp [HostPromise.Worlds]) []).2.2.2.2
    (fun w _ => links.equalRuns w)

end EsmSplit.Approaches.Operations.MachineFuelBoundary

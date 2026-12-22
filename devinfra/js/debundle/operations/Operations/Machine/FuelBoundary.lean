module

public import Operations.Installed.Exact
public import EsmSplit.CoreJS.Modules.OrderedLinks

namespace EsmSplit.Approaches.Operations.MachineFuelBoundary

open CoreJS CoreJS.LinkedBehavior

-- The write selects a different arm. Each visits four literals and three comma operators.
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

public def finalState (w : World) (d : Display) : State w :=
  { ready w d with cells := #[#[], #[], #[⟨some (.bool true), true⟩], #[]] }

/-- The machine takes sixteen ticks on either branch: reading the condition,
four literal visits and three comma operators, including their continuations.
The write and the common last statement each fit in the same per-unit fuel. -/
public theorem checkpoints (w : World) (d : Display) (n : Nat) :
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

/-- The real links execute different active schedules: the imported write
runs first in the candidate. No budget or execution theorem is needed. -/
public theorem notOrdered : ¬ HoistedFunctionLink.OrderedLinks source moved := by
  rintro ⟨pair, _, _, _, same, _⟩
  have hl := (Res.ok.inj (pair.before.equation.symm.trans (left _ _).equation)).1
  have hr := (Res.ok.inj (pair.after.equation.symm.trans (right _ _).equation)).1
  have ids := sameUnit_ids same
  rw [hl, hr] at ids
  change [0, 1, 2] = [1, 0, 2] at ids
  contradiction

/-- Machine agreement and the original module's public cells for this pair
of linked programs. This does not certify any staged files. -/
public theorem installed (ps : List HostPromise) : InstalledExact ps source.modules source moved :=
  ⟨machine ps, publicCells⟩

/-- The same result survives the machine's FIFO drain at every budget. -/
public theorem runs (ps : List HostPromise) {w : World} (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat) :
    Machine.runProgram w d n source = Machine.runProgram w d n moved :=
  MachineCheckpoint.transfer ((installed ps).machine.before w hw d n)

/-- At reference fuel the source also finishes normally. Transfer that
separate witness to the candidate at this same world, display and bound. -/
public theorem startup {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w) (d : Display) :
    StartupAt ps source moved d w referenceFuel := by
  apply (installed ps).startup
  refine ⟨hw, finalState w d, ?_⟩
  rw [MachineCheckpoint.finish, (checkpoints w d referenceFuel).1]
  rfl

end EsmSplit.Approaches.Operations.MachineFuelBoundary

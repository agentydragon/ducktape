module

public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.SplitScopes

@[expose] public section

namespace CoreJS.CustomMoveExample

/-- Two top-level expression statements. The general syntax checker refuses the inversion. -/
def statements : List Stmt :=
  [.expr (.bool true), .expr (.bool false)]

theorem syntax_refuses : movesOk statements.toArray [1, 0] = false :=
  rfl

/-- Both schedules take the same number of ticks and preserve all
the same state through the final job drain. -/
theorem literal_steps_commute {W : World} (fuel : Nat) (env a b : Env) (s : State W) :
    Machine.runUnits fuel [(0, .expr (.bool true), env), (1, .expr (.bool false), env)] s =
      Machine.runUnits fuel [(1, .expr (.bool false), a), (0, .expr (.bool true), b)] s := by
  match fuel with
  | 0 | 1 | 2 | 3 | _ + 4 => rfl

private theorem rows {us : List LinkedUnit}
    (keys : us.map (fun u => (u.1, u.2.1)) =
      [(1, .expr (.bool false)), (0, .expr (.bool true))]) :
    ∃ a b, us = [(1, .expr (.bool false), a), (0, .expr (.bool true), b)] := by
  match us with
  | [(i, x, a), (j, y, b)] =>
    simp only [List.map_cons, List.map_nil, List.cons.injEq, Prod.mk.injEq] at keys
    obtain ⟨⟨rfl, rfl⟩, ⟨rfl, rfl⟩, _⟩ := keys
    exact ⟨a, b, rfl⟩
  | [] | [_] | _ :: _ :: _ :: _ => simp at keys

theorem swapped {W : World} {B : EsmSplit.UnitSummaries} {S : EsmSplit.ModuleAssignment} {P : EsmSplit.ModulePlan}
    (valid : EsmSplit.Valid B S P) (fp : FootprintsOfSyntax statements B)
    (order : P.execOrder = [1, 0]) (fuel : Nat) :
    Machine.runProgram W display fuel (.single statements) =
      Machine.runProgram W display fuel (splitProgram statements B P) := by
  obtain ⟨regions, tops⟩ := split_holds_statements (B := B) (valid_perm valid fp.1)
  unfold Machine.runProgram
  rw [← regions]
  refine congrFun (?_ : _ = _) _
  rw [link_bind, link_bind, ← tops]
  refine M.bind_congr rfl fun _ => M.bind_congr_ok fun s frames t h => ?_
  have allocated := declareTops_names _ h
  rw [single_tops] at allocated
  obtain ⟨linked, target, keys, _⟩ := split_units_agree valid fp allocated
  rw [order] at keys
  obtain ⟨a, b, paired⟩ := rows keys
  have original : (Program.single statements).scopes frames (Program.single statements).loaded =
      .ok [(bundleModule statements, bundleEnv statements frames)] := by
    rw [single_loaded]; rfl
  rw [original, target]
  let env := bundleEnv statements frames
  let left : List LinkedUnit := [(0, .expr (.bool true), env), (1, .expr (.bool false), env)]
  let execute (us : List LinkedUnit) : M W Unit := do
    initFunctions (us.mergeSort fun u v => decide (u.1 ≤ v.1))
    Machine.runUnits fuel us
    Machine.drainJobs fuel fuel
  change execute left t = execute (unitsOf linked) t
  rw [paired]
  unfold execute left
  simp only [List.mergeSort_pair]
  have steps : (Machine.runUnits fuel [(0, .expr (.bool true), env), (1, .expr (.bool false), env)] : M W Unit) =
      Machine.runUnits fuel [(1, .expr (.bool false), a), (0, .expr (.bool true), b)] :=
    funext (literal_steps_commute fuel env a b)
  rw [steps]
  rfl

end CoreJS.CustomMoveExample

end

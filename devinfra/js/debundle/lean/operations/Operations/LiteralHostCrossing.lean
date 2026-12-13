module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkedBehavior

public section

namespace EsmSplit.Approaches.Operations.LiteralHostCrossing

open CoreJS

private def logStmt : CoreJS.Stmt :=
  .expr (.callMethod (.prim (.globalRef "console") []) (.str "log") [.str "x"])

private def tagStmt : CoreJS.Stmt := .decl .const "tag" (.str "y")

private def order {α : Type} (advance : Bool) (a b : α) :=
  if advance then [b, a] else [a, b]

/-- Keep the unit identities and hence the cell addresses fixed. -/
def exampleProgram (advance : Bool) : Program :=
  ⟨"main", [⟨"main", [], order advance (0, logStmt) (1, tagStmt), []⟩]⟩

private theorem sorted {α : Type} (id : α → Nat) (a b : α) (lt : id a < id b) (advance : Bool) :
    (order advance a b).mergeSort (fun x y => decide (id x ≤ id y)) = [a, b] := by
  have perm : (order advance a b).Perm [a, b] := by
    cases advance
    · exact .refl _
    · exact .swap _ _ _
  have hp := (List.mergeSort_perm _ (fun x y => decide (id x ≤ id y))).trans perm
  refine hp.eq_of_pairwise (le := fun x y => id x ≤ id y) (fun x y hx hy h k => ?_) ?_ ?_
  · have := hp.mem_iff.mp hx
    simp only [List.mem_cons, List.not_mem_nil, or_false] at this hy
    rcases this with rfl | rfl <;> rcases hy with rfl | rfl <;> first | rfl | omega
  · exact (List.pairwise_mergeSort (fun _ _ _ h k => by simp at h k ⊢; omega)
      (fun _ _ => by simp; omega) _).imp fun h => by simpa using h
  · simp [Nat.le_of_lt lt]

private def env : Env := ⟨[("tag", ⟨2, 0⟩)], .undef, none⟩

private def units (advance : Bool) : List LinkedUnit :=
  order advance (0, logStmt, env) (1, tagStmt, env)

private def ready : State World.probe :=
  {initialState World.probe 2 [] with cells := #[#[], #[], #[⟨none, false⟩]]}

private theorem run (advance : Bool) :
    runProgram World.probe [] 4 (exampleProgram advance) = runUnits 4 (units advance) ready := by
  have tops : (exampleProgram advance).tops = [(0, logStmt), (1, tagStmt)] := by
    unfold Program.tops
    have body : (exampleProgram advance).loaded.flatMap (·.body) = order advance (0, logStmt) (1, tagStmt) := by
      cases advance <;> rfl
    rw [body, sorted Prod.fst _ _ (by decide)]
  have ids : (checkIdentities [(0, logStmt), (1, tagStmt)] : M World.probe Unit) = pure () := by
    simp [checkIdentities]
  have alloc : declareTops [(0, logStmt), (1, tagStmt)] (initialState World.probe 2 []) =
      .ok [(0, []), (1, env.vars)] ready := rfl
  let linked : List (CoreJS.Module × Env) := [(⟨"main", [], order advance (0, logStmt) (1, tagStmt), []⟩, env)]
  have scopes : (exampleProgram advance).scopes [(0, []), (1, env.vars)] (exampleProgram advance).loaded =
      .ok linked := by cases advance <;> rfl
  have linkedUnits : unitsOf linked = units advance := by cases advance <;> rfl
  have sortedUnits : (units advance).mergeSort (fun a b => decide (a.id ≤ b.id)) = units false :=
    sorted LinkedUnit.id (0, logStmt, env) (1, tagStmt, env) (by decide) advance
  have hoists : initFunctions (units false) ready = .ok () ready := rfl
  have regions : (exampleProgram advance).regions = 2 := by cases advance <;> rfl
  have ret {α : Type} (a : α) (s : State World.probe) : (pure a : M World.probe α) s = .ok a s := rfl
  unfold runProgram link linkUsingScopes
  simp only [tops, regions, ids, pure_bind, M.bind_apply, alloc, scopes, linkedUnits, sortedUnits, lift, ret, hoists]

/-- Observe just the declaration cell in the stop state. The outer option
excludes fuel, normal completion, other stops and a missing cell. -/
private def atConsole : Res World.probe Unit → Option (Option Val)
  | .unknown (.unansweredHostRef (.binding "console")) s => (s.cellAt ⟨2, 0⟩).map (·.value)
  | _ => none

/-- A normal reference run in a selected deployment cannot justify this
exchange over all worlds. The same unanswered read preserves different
states: the original tag is still in its temporal dead zone. -/
theorem notAllOutcomes :
    ¬ LinkedBehavior.ScheduleEquivalent .allOutcomes (HostPromise.Worlds []) (exampleProgram false) (exampleProgram true) := by
  intro exactRuns
  have h := congrArg atConsole (exactRuns World.probe (by simp [HostPromise.Worlds]) [] 4)
  rw [run, run] at h
  change some (none : Option Val) = some (some (.str "y")) at h
  contradiction

end EsmSplit.Approaches.Operations.LiteralHostCrossing

end

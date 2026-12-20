module

public import Operations.Host.StopCrossing
public import Operations.Machine.Checkpoint

public section

namespace EsmSplit.Approaches.Operations.LiteralHostCrossing

open CoreJS CoreJS.LinkedBehavior.JobObservation

private def hookStmt : CoreJS.Stmt :=
  .expr (.call (.prim (.globalRef "hook") []) [.str "x"])

private def tagStmt : CoreJS.Stmt := .decl .const "tag" (.str "y")

private def order {α : Type} (advance : Bool) (a b : α) :=
  if advance then [b, a] else [a, b]

/-- Keep the unit identities and hence the cell addresses fixed. -/
def exampleProgram (advance : Bool) : Program :=
  ⟨"main", [⟨"main", [], order advance (0, hookStmt) (1, tagStmt), []⟩]⟩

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
  order advance (0, hookStmt, env) (1, tagStmt, env)

private def ready (d : Display) : State World.probe :=
  {initialState World.probe 2 d with cells := #[#[], #[], #[⟨none, false⟩]]}

private theorem linked (advance : Bool) (d : Display) (fuel : Nat) :
    beforeJobs World.probe d fuel (exampleProgram advance) =
      Machine.runUnits fuel (units advance) (ready d) := by
  have tops : (exampleProgram advance).tops = [(0, hookStmt), (1, tagStmt)] := by
    unfold Program.tops
    have body : (exampleProgram advance).loaded.flatMap (·.body) = order advance (0, hookStmt) (1, tagStmt) := by
      cases advance <;> rfl
    rw [body, sorted Prod.fst _ _ (by decide)]
  have ids : (checkIdentities [(0, hookStmt), (1, tagStmt)] : M World.probe Unit) = pure () := by
    simp [checkIdentities]
  have alloc : declareTops [(0, hookStmt), (1, tagStmt)] (initialState World.probe 2 d) =
      .ok [(0, []), (1, env.vars)] (ready d) := rfl
  let linked : List (CoreJS.Module × Env) := [(⟨"main", [], order advance (0, hookStmt) (1, tagStmt), []⟩, env)]
  have scopes : (exampleProgram advance).scopes [(0, []), (1, env.vars)] (exampleProgram advance).loaded =
      .ok linked := by cases advance <;> rfl
  have linkedUnits : unitsOf linked = units advance := by cases advance <;> rfl
  have sortedUnits : (units advance).mergeSort (fun a b => decide (a.id ≤ b.id)) = units false :=
    sorted LinkedUnit.id (0, hookStmt, env) (1, tagStmt, env) (by decide) advance
  have hoists : initFunctions (units false) (ready d) = .ok () (ready d) := rfl
  have regions : (exampleProgram advance).regions = 2 := by cases advance <;> rfl
  have ret {α : Type} (a : α) (s : State World.probe) : (pure a : M World.probe α) s = .ok a s := rfl
  unfold beforeJobs link linkUsingScopes
  simp only [tops, regions, ids, pure_bind, M.bind_apply, alloc, scopes, linkedUnits, sortedUnits, lift, ret, hoists]

/-- Both layouts stop in the hook unit. The tag cell exists in both
states and is initialized only if the declaration ran first. -/
def stopped (advance : Bool) (d : Display) : State World.probe :=
  { initialState World.probe 2 d with
    region := 1
    cells := #[#[], #[], #[⟨if advance then some (.str "y") else none, false⟩]] }

/-- The hook takes a statement step, a call step and three steps for
the global binding. There is no host reply to resume. A literal declaration
needs four ticks of its own per-unit budget. -/
theorem run (advance : Bool) (d : Display) (fuel : Nat) :
    Machine.runProgram World.probe d fuel (exampleProgram advance) =
      if fuel < 5 then .fuel else
        .unknown (.unansweredHostRef (.binding "hook")) (stopped advance d) := by
  rw [MachineCheckpoint.finish, linked]
  match fuel with
  | 0 | 1 | 2 | 3 | 4 => cases advance <;> rfl
  | n+5 =>
    rw [ite_eq_right (by omega)]
    cases advance <;> rfl

/-- The host cannot observe the tag through this stop. No callback has
escaped and the queue is empty. The two budgets need not agree. -/
theorem sameStop (d : Display) (i j : Nat) :
    ∃ obs, Observes (Machine.runProgram World.probe d (i+5) (exampleProgram false)) .stop obs ∧
      Observes (Machine.runProgram World.probe d (j+5) (exampleProgram true)) .stop obs := by
  rw [run, run, ite_eq_right (by omega), ite_eq_right (by omega)]
  exact ⟨_, ⟨rfl, HostStopCrossing.quietSnapshot (s := stopped false d) rfl rfl rfl⟩,
    ⟨rfl, HostStopCrossing.quietSnapshot (s := stopped true d) rfl rfl rfl⟩⟩

/-- Equal stop observations do not imply equal machine results. The
source still has an uninitialized tag when resolving the hook. -/
theorem notAllOutcomes :
    ¬ Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds [])
      (exampleProgram false) (exampleProgram true) := by
  refine HostStopCrossing.notAllOutcomes (w := World.probe) (display := []) (fuel := 5)
    (name := "hook") (cell := ⟨2, 0⟩) (initial := .tdz) (published := .string "y")
    (by simp [HostPromise.Worlds]) ?_ ?_
  · rw [run] <;> rfl
  · rw [run] <;> rfl

/-- Increasing the offset cannot make the pre-drain schedules agree. -/
theorem noCutoff (cutoff : Nat) :
    ¬ SameScheduleFrom cutoff (exampleProgram false) (exampleProgram true) := by
  intro same
  have eq := same.run World.probe [] (fuel := cutoff + 5) (by omega)
  rw [run, run, ite_eq_right (by omega)] at eq
  have cells := congrArg (fun s => (s : State World.probe).cellAt ⟨2, 0⟩) (Res.unknown.inj eq).2
  change some (⟨none, false⟩ : CoreJS.Binding) = some ⟨some (.str "y"), false⟩ at cells
  cases cells

end EsmSplit.Approaches.Operations.LiteralHostCrossing

end

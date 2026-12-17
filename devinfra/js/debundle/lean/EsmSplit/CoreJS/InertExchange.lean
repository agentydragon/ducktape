module

public import EsmSplit.CoreJS.InertStep
public import EsmSplit.CoreJS.MoveLocal

public section

namespace CoreJS

variable {W : World}

theorem inert_unit {n id : Nat} {env : Env} {st : Stmt} (hst : st.inert = true) {u s' : State W}
    {f : Flow} (h : runUnit n env id st u = .ok f s') :
    f = .normal ∧
      s' = { u with region := 0 } ∧
      ∀ x : State W, runUnit n env id st x = .ok .normal { x with region := 0 } := by
  obtain ⟨u0, hu0, rfl⟩ := runUnit_ok h
  cases n with
  | zero =>
    unfold execStmt at hu0; cases hu0
  | succ
    n =>
    have hrun : ∀ x : State W, execStmt (n + 1) env st x = .ok .normal x := execStmt_inert hst n
    rw [hrun] at hu0
    cases hu0
    exact ⟨rfl, rfl, fun x => runUnit_of (s := x) (u := { x with region := id + 1 }) (hrun _)⟩

theorem commute_inert {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} (h2 : st2.inert = true) :
    Commute (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) := by
  intro s u s' a b ha hb
  obtain ⟨rfl, rfl, hall⟩ := inert_unit h2 hb
  refine ⟨_, hall s, ?_⟩
  rw [runUnit_region, ha]
  exact congrArg _ (runUnit_region_zero ha)

theorem inert_commute {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} (h1 : st1.inert = true) :
    Commute (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) := by
  intro s u s' a b ha hb
  obtain ⟨rfl, rfl, hall⟩ := inert_unit h1 ha
  rw [runUnit_region] at hb
  refine ⟨s', hb, ?_⟩
  rw [hall s']
  exact congrArg _ (runUnit_region_zero hb).symm

end CoreJS

end

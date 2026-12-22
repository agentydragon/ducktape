module

public import Operations.Source.Advance
public import Operations.Arithmetic.Exchange

public section

namespace EsmSplit.Approaches.Operations.ArithmeticCoverage

open CoreJS CoreJS.LinkedBehavior ScheduleFrontier ArithmeticPlacement

private theorem readExact (env : Env) (e : Expr) : ∀ ks, ArithmeticScan.reads env e = some ks →
    ks = (ArithmeticFrame.operands env e).map ScalarSchedule.key ∧ ArithmeticFrame.inner env e = [] := by
  fun_induction ArithmeticScan.reads env e
  case case1 => simp [ArithmeticFrame.operands, ArithmeticFrame.inner]
  case case2 x =>
    cases h : env.vars.lookup x <;> simp [ArithmeticFrame.operands, ArithmeticFrame.inner, h]
  case case3 l r ihl ihr =>
    cases hl : ArithmeticScan.reads env l <;> cases hr : ArithmeticScan.reads env r <;>
      simp_all [ArithmeticFrame.operands, ArithmeticFrame.inner]
  case case4 l r ihl ihr =>
    cases hl : ArithmeticScan.reads env l <;> cases hr : ArithmeticScan.reads env r <;>
      simp_all [ArithmeticFrame.operands, ArithmeticFrame.inner]
  case case5 => simp_all

/-- The scan and the replay derivation use the same ordered key lists,
including repetitions when names resolve to the same cell. -/
theorem exactKeys {u : LinkedUnit} {acc} (hit : ArithmeticScan.footprint u = some acc) :
    acc.reads = (ArithmeticFrame.reads u).map ScalarSchedule.key ∧
    acc.writes = (ArithmeticFrame.writes u).map ScalarSchedule.key := by
  obtain ⟨id,stmt,env⟩ := u
  cases stmt <;> try contradiction
  case decl kind name rhs =>
    by_cases hoisted : kind = .var
    · subst kind; cases hit
    cases dest : env.vars.lookup name <;> cases kind <;> try contradiction
    all_goals simp [ArithmeticScan.footprint, guard, dest] at hit
    all_goals
      split at hit
      · rename_i x e
        cases loc : env.vars.lookup x <;> cases rd : ArithmeticScan.reads env e <;> simp [loc, rd] at hit
        subst acc
        simp [ArithmeticFrame.reads, ArithmeticFrame.writes, ArithmeticFrame.operands, ArithmeticFrame.inner,
          loc, dest, (readExact _ _ _ rd).1]
      · cases rd : ArithmeticScan.reads env rhs <;> simp [rd] at hit
        subst acc
        simp [ArithmeticFrame.reads, ArithmeticFrame.writes, (readExact _ _ _ rd).1,
          (readExact _ _ _ rd).2, dest]

theorem cover (row : Nat → LinkedUnit) (n : Nat) (before : Nat → State World.probe) :
    ArithmeticAdvance.Covers (ArithmeticAdvance.traceOf before row) (ArithmeticScan.effects row n) := by
  intro i acc hit
  obtain ⟨r,w⟩ := exactKeys (ArithmeticScan.hitRow hit)
  exact ⟨fun _ h => r ▸ List.mem_map_of_mem h, fun _ h => w ▸ List.mem_map_of_mem h⟩

end EsmSplit.Approaches.Operations.ArithmeticCoverage

module

public import Operations.MachineRegExpDirect
public import Operations.StableRead

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {s t : State World.probe} {w : World}

/-- Use the descriptor and allocation checked on the original row.
The evaluator needs three ticks for the constructor expression, one for the literal. -/
private theorem Source.eval {e : Expr} {data : RegExpData} {native : Bool}
    {r u : State w} {a : Addr} (source : Source ps e data native)
    (hw : HostPromise.Worlds ps w) (made : alloc (regexpObject data) r = .ok a u)
    (env : Env) (n : Nat) :
    evalExpr n env e r = if n < (if native then 3 else 1) then .fuel else .ok (.obj a) u := by
  cases source with
  | literal =>
    match n with
    | 0 => rfl
    | k+1 =>
      change (alloc (regexpObject _) >>= fun addr => pure (Val.obj addr)) r = _
      rw [M.bind_apply, made]
      rfl
  | native read valid =>
    rw [StableRead.regexp_eq (read w hw) valid]
    match n with
    | 0 | 1 | 2 => rfl
    | k+3 =>
      change (alloc (regexpObject _) >>= fun addr => pure (Val.obj addr)) r = _
      rw [M.bind_apply, made]
      rfl

private theorem Write.run {unit : LinkedUnit} {native : Bool} (step : Write ps s unit native t)
    (hw : HostPromise.Worlds ps w) (d : Display) (fuel : Nat) :
    unitStep fuel unit (linkState w d s) =
      if fuel < (if native then 4 else 2) then .fuel else .ok .normal (linkState w d t) := by
  cases step with
  | @put id env x e data native dest a old mid source bound made live =>
    have linked := wi_alloc (display := d) w (regexpObject data) {s with region := id+1}
    rw [made, transportResult] at linked
    have wrote := SharedPrefix.writeLive (s := linkState w d mid) (old := old) bound live (.obj a)
    match fuel with
    | 0 => cases native <;> rfl
    | n+1 =>
      have value := source.eval hw linked env n
      change evalExpr n env e {linkState w d s with region := id+1} = _ at value
      have cost : n+1 < (if native then 4 else 2) ↔ n < (if native then 3 else 1) := by
        cases native <;> simp <;> omega
      by_cases low : n < (if native then 3 else 1)
      · rw [ite_eq_left low] at value
        rw [ite_eq_left (cost.mpr low)]
        simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
          inRegion_result, execStmt, M.bind_apply, value]
      · rw [ite_eq_right low] at value
        rw [ite_eq_right (mt cost.mp low)]
        simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
          inRegion_result, execStmt, M.bind_apply, value, wrote]
        rfl

/-- The first short row exhausts the pair, even if the other order
finishes the literal before reaching the constructor. -/
theorem Writes.run {us : List LinkedUnit} (steps : Writes ps s us t)
    (hw : HostPromise.Worlds ps w) (d : Display) (fuel : Nat) :
    runUnits fuel us (linkState w d s) =
      if fuel < 4 then .fuel else .ok () (linkState w d t) := by
  cases steps with
  | @pair a b mid t first second left right different =>
    rw [runUnits_cons_apply, left.run hw]
    by_cases short : fuel < (if first then 4 else 2)
    · rw [ite_eq_left short, ite_eq_left (by split at short <;> omega)]
    rw [ite_eq_right short]
    change runUnits fuel [b] (linkState w d mid) = _
    rw [runUnits_cons_apply, right.run hw]
    have cost : fuel < (if second then 4 else 2) ↔ fuel < 4 := by
      cases first <;> cases second <;> simp_all <;> omega
    by_cases low : fuel < 4
    · rw [ite_eq_left (cost.mpr low), ite_eq_left low]
    · rw [ite_eq_right (mt cost.mp low), ite_eq_right low]
      rfl

/-- Compare the saved intermediate writes without replaying the projection checker. -/
theorem DirectSwap.runs {us vs : List LinkedUnit} (swap : DirectSwap ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨_, left, right⟩ := swap.rows
  intro w hw d n
  rw [left.run hw, right.run hw]

end EsmSplit.Approaches.Operations.MachineRegExp

end

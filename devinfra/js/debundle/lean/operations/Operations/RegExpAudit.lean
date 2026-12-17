module

public import Operations.MachineRegExpDirect
public import Operations.StableProjectionAudit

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

theorem Write.run {unit : LinkedUnit} {native : Bool} (step : Write ps s unit native t)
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

/-- Each linked row receives the original fuel. Its successor starts
in the reached state only if the first row finished normally. -/
theorem runWithHead {a : LinkedUnit} {tail : List LinkedUnit} {r m u : State w}
    {fuel first rest : Nat}
    (left : unitStep fuel a r = if fuel < first then .fuel else .ok .normal m)
    (right : runUnits fuel tail m = if fuel < rest then .fuel else .ok () u) :
    runUnits fuel (a :: tail) r =
      if fuel < max first rest then .fuel else .ok () u := by
  rw [runUnits_cons_apply, left]
  by_cases short : fuel < first
  · rw [ite_eq_left short, ite_eq_left (by omega)]
  rw [ite_eq_right short]
  change runUnits fuel tail m = _
  rw [right]
  by_cases low : fuel < rest
  · rw [ite_eq_left low, ite_eq_left (by omega)]
  · rw [ite_eq_right low, ite_eq_right (by omega)]

theorem runPair {a b : LinkedUnit} {r m u : State w} {fuel first second : Nat}
    (left : unitStep fuel a r = if fuel < first then .fuel else .ok .normal m)
    (right : unitStep fuel b m = if fuel < second then .fuel else .ok .normal u) :
    runUnits fuel [a,b] r =
      if fuel < max first second then .fuel else .ok () u := by
  apply runWithHead left
  rw [runUnits_cons_apply, right]
  by_cases low : fuel < second
  · rw [ite_eq_left low, ite_eq_left low]
  · rw [ite_eq_right low, ite_eq_right low]
    rfl

/-- One constructor and one literal require four ticks in either order. -/
theorem Writes.run {us : List LinkedUnit} (steps : Writes ps s us t)
    (hw : HostPromise.Worlds ps w) (d : Display) (fuel : Nat) :
    runUnits fuel us (linkState w d s) =
      if fuel < 4 then .fuel else .ok () (linkState w d t) := by
  cases steps with
  | @pair a b mid t first second left right different =>
    have cost : max (if first then 4 else 2) (if second then 4 else 2) = 4 := by
      cases first <;> cases second <;> simp_all
    rw [runPair (left.run hw d fuel) (right.run hw d fuel), cost]

/-- Compare the saved intermediate writes without replaying the projection checker. -/
theorem DirectSwap.runs {us vs : List LinkedUnit} (swap : DirectSwap ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨_, left, right⟩ := swap.rows
  intro w hw d n
  rw [left.run hw, right.run hw]

end EsmSplit.Approaches.Operations.MachineRegExp

end

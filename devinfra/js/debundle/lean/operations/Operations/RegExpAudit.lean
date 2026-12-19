module

public import Operations.MachineRegExpDirect
public import Operations.StableProjectionAudit
import Operations.LexicalWriteAudit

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
  | scalar r value => exact LexicalExchange.postWrite r (kind := .const) (by decide) value w d fuel
  | @put id env x e data native dest a kind mid source bound made target =>
    have linked := wi_alloc (display := d) w (regexpObject data) {s with region := id+1}
    rw [made, transportResult] at linked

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
        cases kind <;> simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
          inRegion_result, execStmt, M.bind_apply, value]
      · rw [ite_eq_right low] at value
        rw [ite_eq_right (mt cost.mp low)]
        cases target with
        | @mutable old live =>
          have wrote := SharedPrefix.writeLive (s := linkState w d mid) (old := old) bound live (.obj a)
          simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
            inRegion_result, execStmt, M.bind_apply, value, wrote]
          rfl
        | constant _ | localLet _ =>
          simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
            inRegion_result, execStmt, M.bind_apply, value, initVar, bound]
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
    rw [runUnits_atCost_pair (left.run hw d fuel) (right.run hw d fuel), cost]

/-- Compare the saved intermediate writes without replaying the projection checker. -/
theorem DirectSwap.runs {us vs : List LinkedUnit} (swap : DirectSwap ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨_, left, right⟩ := swap.rows
  intro w hw d n
  rw [left.run hw, right.run hw]

end EsmSplit.Approaches.Operations.MachineRegExp

end

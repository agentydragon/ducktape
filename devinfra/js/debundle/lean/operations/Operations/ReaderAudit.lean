module

public import Operations.MachineObject
public import EsmSplit.CoreJS.ExactProjectedSwap

public section

namespace EsmSplit.Approaches.Operations.MachineObject

open CoreJS CoreJS.LinkedBehavior

/-- The recursive declaration needs four ticks: statement, object,
property and key/value. Neither order invokes the stored function. -/
theorem Reader.run {s t : State World.probe} {unit : LinkedUnit} (step : Reader s unit t)
    (w : World) (d : Display) (fuel : Nat) :
    unitStep fuel unit (linkState w d s) =
      if fuel < 4 then .fuel else .ok .normal (linkState w d t) := by
  cases step with
  | @stored id x env text f t saved =>
    cases saved with
    | put made own fields =>
      cases fields with
      | init hit fn created tail =>
        cases tail with
        | done written =>
          have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] }
            {s with region := id+1}
          rw [made, transportResult] at linked
          change alloc { proto := some objectProto, props := [] }
            {linkState w d s with region := id+1} = _ at linked
          have ret {α : Type} (v : α) (r : State w) : (pure v : M w α) r = .ok v r := rfl
          have closure := makeFunc_from_probe (fn f rfl) w d
          have defined := createData_from_probe own created w d
          have stored := written w d
          rw [ite_eq_left (by rfl)] at stored
          match fuel with
          | 0 | 1 => rfl
          | 2 | 3 | _+4 =>
            simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, inRegion_result,
              execStmt, evalExpr, evalProps, M.bind_apply, linked, ret, closure, stringKey hit,
              defined, stored] <;> first | rfl | (rw [ite_eq_right (by omega)]; rfl)

end EsmSplit.Approaches.Operations.MachineObject

end

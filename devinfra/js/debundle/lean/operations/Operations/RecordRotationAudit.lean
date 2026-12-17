module

public import Operations.RecordRotation
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.RecordInitializer
public import EsmSplit.CoreJS.Schedule
public import EsmSplit.CoreJS.StableIntrinsic
public import EsmSplit.CoreJS.EvalLiteralValue

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

private theorem returned {w : World} {α} (x : α) (s : State w) :
    (pure x : M w α) s = .ok x s := rfl

theorem ReachedRecord.Built.eval {s u next a} (built : ReachedRecord.Built s u next a) (w : World)
    (d : Display) (fuel : Nat) : unitStep fuel u (linkState w d s) =
      if fuel < 4 then .fuel else .ok .normal (linkState w d next) := by
  cases built with
  | @field id env name dest a key rhs v allocated defined linked lit made own set =>
    have allocW := wi_alloc (display := d) w { proto := some objectProto, props := [] } {s with region := id+1}
    rw [made, transportResult] at allocW
    change alloc _ ({linkState w d s with region := id+1} : State w) = .ok a (linkState w d allocated) at allocW
    have wrote := createData_from_probe own set w d
    match fuel with
    | 0 | 1 => rfl
    | 2 | 3 =>
      simp only [unitStep, runUnit, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
        modifyState, M.bind_apply, execStmt, evalExpr, allocW, evalProps]
      rfl
    | k+4 =>
      have props : evalProps (k+2) env a [.init (.str (.text key)) rhs] (linkState w d allocated) =
          .ok () (linkState w d defined) := by
        rw [RecordInitializer.evalCons (text := .text key) (name := key) rfl, evalExpr_literalValue lit, pure_bind]
        simp only [M.bind_apply, wrote]
        rfl
      simp only [unitStep, runUnit, LinkedUnit.id, LinkedUnit.env, CoreJS.inRegion,
        modifyState, M.bind_apply, execStmt, evalExpr, allocW, props,
        initVar, linked, show ¬k+4 < 4 by omega, ↓reduceIte]
      rfl

namespace RecordRotation

private theorem Value.eval {ps s a env e v m} (f : Value ps s a env e v m)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (id k : Nat) :
    let t : State w := {linkState w d s with region := id+1}
    evalExpr (k+3) env e t = .ok v t := by
  intro t
  cases f with
  | literal hit => exact congrFun (evalExpr_literalValue hit (k+2) env) t
  | host member direct => exact congrFun (StableIntrinsic.evalRead_ok (HostPromise.intrinsics_worlds hw _ member) direct env k) t
  | @field root key addr _ f =>
    obtain ⟨mutability, live⟩ := f.binding
    obtain ⟨o,wr,en,cfg,found,plain,prop⟩ := f.descriptor
    have read : readVar env root t = .ok (.obj addr) t := by
      have l : t.cellAt f.cell = _ := live
      simp only [readVar, f.linked, M.bind_apply, getState, l]; rfl
    have get := getProp_ownData (s := t) (callFn (k+2)) found plain prop
    simp only [evalExpr, readProperty, M.bind_apply, returned, read, get]
  | @scale x cell c n writable bound live =>
    have read : readVar env x t = .ok (.num n) t := by
      have l : t.cellAt cell = _ := live
      simp only [readVar, bound, M.bind_apply, getState, l]; rfl
    simp only [evalExpr, pure_bind, M.bind_apply, returned, read]; rfl

private theorem Rows.eval {ps a s us next} (r : Rows ps a s us next)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (k : Nat) :
    runUnits (k+4) us (linkState w d s) = .ok () (linkState w d next) := by
  induction r with
  | nil => rfl
  | @cons s id env x e dest v m us next bound value tail ih =>
    have step := value.eval w hw d id k
    rw [runUnits_cons_apply]
    simp only [unitStep, runUnit, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
      modifyState, M.bind_apply, execStmt, step, initVar, bound]
    exact ih

theorem Comparison.runs {ps s us vs} (c : Comparison ps s us vs) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n, runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  induction c with
  | backwards _ ih => exact fun w hw d n => (ih w hw d n).symm
  | rotate built source target ordered =>
    intro w hw d n
    rw [← runUnits_same n ordered.same, runUnits_cons_apply, runUnits_cons_apply, built.eval]
    match n with
    | 0 | 1 | 2 | 3 => rfl
    | k+4 =>
      simp only [show ¬k+4 < 4 by omega, ↓reduceIte, source.eval w hw d k, target.eval w hw d k]

end RecordRotation
end EsmSplit.Approaches.Operations

end

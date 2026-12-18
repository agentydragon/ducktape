module

public import Operations.RecordRotation
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.RecordInitializer
public import EsmSplit.CoreJS.StableIntrinsic
public import EsmSplit.CoreJS.EvalLiteralValue

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

private theorem returned {w : World} {α} (x : α) (s : State w) :
    (pure x : M w α) s = .ok x s := rfl

private theorem ReachedRecord.Definitions.eval {env a s ps t} (defs : ReachedRecord.Definitions env a s ps t)
    (own : a.region ≠ 0) (w : World) (d : Display) (n : Nat) :
    evalProps n env a ps (linkState w d s) =
      if n < ps.length+1 then .fuel else .ok () (linkState w d t) := by
  induction defs generalizing n with
  | nil => cases n <;> rfl
  | @cons s mid t text key rhs v ps decoded input wrote rest ih =>
    match n with
    | 0 => rfl
    | 1 => simp only [evalProps, evalExpr, M.bind_apply, List.length_cons, show 1 < ps.length+1+1 by omega, ↓reduceIte]; rfl
    | k+2 =>
      have step : evalExpr (k+1) env rhs (linkState w d s) = .ok v (linkState w d s) := by
        cases input with
        | literal hit => exact congrFun (evalExpr_literalValue hit k env) _
        | binding read => exact read w d
      rw [RecordInitializer.evalCons decoded]
      simp only [M.bind_apply, step, createData_from_probe own wrote w d, ih (k+1), List.length_cons]
      simp only [show k+2 < ps.length+1+1 ↔ k+1 < ps.length+1 by omega]

theorem ReachedRecord.Built.eval {s u next a} (built : ReachedRecord.Built s u next a) (w : World)
    (d : Display) (fuel : Nat) : runUnit fuel u.env u.id u.stmt (linkState w d s) =
      if fuel < ReachedRecord.width u + 3 then .fuel else .ok .normal (linkState w d next) := by
  cases built with
  | @record id env kind name dest a p ps allocated defined made own defs pub =>
    have allocW := wi_alloc (display := d) w { proto := some objectProto, props := [] } {s with region := id+1}
    rw [made, transportResult] at allocW
    change alloc _ ({linkState w d s with region := id+1} : State w) = .ok a (linkState w d allocated) at allocW
    match fuel with
    | 0 | 1 => rw [ite_eq_left (by omega)] <;> cases kind <;> rfl
    | k+2 =>
      have props := defs.eval own w d k
      have stored := pub w d
      cases kind <;>
        (first | change writeVar env name (.obj a) (linkState w d defined) = _ at stored
               | change initVar env name (.obj a) (linkState w d defined) = _ at stored) <;>
        simp only [runUnit, LinkedUnit.id, LinkedUnit.env, CoreJS.inRegion,
          modifyState, M.bind_apply, execStmt, evalExpr, allocW, props, ReachedRecord.width] <;>
        by_cases low : k < (p :: ps).length + 1 <;>
        simp only [low, show k+2 < (p :: ps).length+3 ↔ k < (p :: ps).length+1 by omega, ↓reduceIte,
          returned, stored] <;> rfl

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
    simp only [runUnits, runUnit, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
      modifyState, M.bind_apply, execStmt, step, initVar, bound]
    exact ih

theorem Comparison.runs {ps s us vs} (c : Comparison ps s us vs) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n, runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  induction c with
  | backwards _ ih => exact fun w hw d n => (ih w hw d n).symm
  | @rotate u read peers vs mid a next built source target ordered =>
    intro w hw d n
    rw [← runUnits_same n ordered.same]
    obtain ⟨id, stmt, env⟩ := u
    simp only [runUnits, M.bind_apply, built.eval]
    have positive := built.nonempty
    by_cases low : n < ReachedRecord.width (id,stmt,env) + 3
    · simp only [low, ↓reduceIte]
    · obtain ⟨k,rfl⟩ : ∃ k, n = k+4 := ⟨n-4, by omega⟩
      simp only [low, ↓reduceIte]
      exact (source.eval w hw d k).trans (target.eval w hw d k).symm

end RecordRotation
end EsmSplit.Approaches.Operations

end

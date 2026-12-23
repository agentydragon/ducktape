module

public import Checker.Machine.ClassWorld
public import EsmSplit.CoreJS.Machine.ReadEval

public section

namespace Debundle.Checker.MachineClassStatic

open CoreJS CoreJS.LinkedBehavior

/-- All fields run in order with the same nested budget, so the
threshold is the maximum of their individual costs. -/
private def fields? (env : Env) (c : Addr) (own : c.region ≠ 0) (s : State World.probe) :
    (xs : List (Option PropertyKey × Expr)) → Option ((ticks : Nat) ×' {t : State World.probe //
      ∀ w d n, evalStaticInitializers ((Machine.hooks w n).expr env) c xs (linkState w d s) =
        if n < ticks then .fuel else .ok () (linkState w d t)})
  | [] => some ⟨0, s, by intro w d n; simp [evalStaticInitializers] <;> rfl⟩
  | (none, _) :: _ => none
  | (some key, init) :: rest => do
    let item ← Machine.ReadEval.check? s env init
    match made : createData c key item.value s with
    | .ok () u =>
      let some ⟨ticks, t, tail⟩ := fields? env c own u rest | none
      return ⟨max (item.cost + 1) ticks, t, by
        intro w d n
        simp only [evalStaticInitializers, M.bind_apply, (item.exactRun (linkState w d s) (fun _ _ => rfl)).result]
        by_cases short : n < (item.cost + 1)
        · simp [short, show n < max (item.cost + 1) ticks by omega]
        · simp [short, createData_from_probe own made w d, tail, show n < max (item.cost + 1) ticks ↔ n < ticks by omega]⟩
    | _ => none

private def install (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (ms : List ClassMember) (c : Addr) (closed : Env) (keys : List (Bool × PropertyKey)) :
    M w Unit := do
  let perInstance := (keys.zip (fieldInits ms)).filterMap fun ((static, k), init) =>
    if static then none else some (k, init)
  modifyObj c fun o => { o with code := some (.closure ctor closed perInstance) }
  initSelf env self name.spelling (.obj c)

private theorem installWorld (w : World) (d : Display) (env : Env) (name : DisplayName)
    (self : Bool) (ctor : Func) (ms : List ClassMember) (c : Addr) (closed : Env)
    (keys : List (Bool × PropertyKey)) :
    WorldIndependent w d (install env name self ctor ms c closed keys)
      (install env name self ctor ms c closed keys) := by
  unfold install
  apply WorldIndependent.bind (fun _ => rfl)
  exact fun _ => wi_initSelf w _ _ _ _

private theorem finish (w : World) (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (ms : List ClassMember) (c : Addr) (closed : Env) (keys : List (Bool × PropertyKey)) (n : Nat) :
    Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys =
      (do
        install env name self ctor ms c closed keys
        evalStaticInitializers ((Machine.hooks w n).expr {env with this := .obj c, home := some c})
          c (staticInitializers ms keys)
        pure (.obj c)) := by
  simp only [Machine.baseClassFinish, install, bind_assoc]

/-- Check the actual instance field list, self binding and ordered static
writes. Every field needs a key; static blocks have no expression budget. -/
def check? (s : State World.probe) (env : Env) (name : DisplayName) (self : Bool)
    (ctor : Func) (ms : List ClassMember) (c : Addr) (closed : Env)
    (keys : List (Bool × PropertyKey)) (own : c.region ≠ 0) :
    Option ((ticks : Nat) ×' {t : State World.probe //
      ∀ w d n, Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys
        (linkState w d s) = if n < ticks then .fuel else .ok (.obj c) (linkState w d t)}) := do
  guard (keys.length == (fieldInits ms).length)
  match made : install env name self ctor ms c closed keys s with
  | .ok () u =>
    let some ⟨ticks, t, writes⟩ := fields? {env with this := .obj c, home := some c}
      c own u (staticInitializers ms keys) | none
    return ⟨ticks, t, by
      intro w d n
      have ready := installWorld w d env name self ctor ms c closed keys s
      rw [made, transportResult] at ready
      simp only [finish, M.bind_apply, ready, writes]
      by_cases low : n < ticks <;> simp only [low, ↓reduceIte] <;> rfl⟩
  | _ => none

end Debundle.Checker.MachineClassStatic

end

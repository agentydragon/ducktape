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

/-- Both class forms install their constructor code before initializing the
class name. Static initializers then see that binding and the constructor. -/
private def checkWith? (s : State World.probe) (env : Env) (name : DisplayName) (self : Bool)
    (ms : List ClassMember) (c : Addr) (keys : List (Bool × PropertyKey)) (own : c.region ≠ 0)
    (install : ∀ w, M w Unit) (independent : ∀ w d, WorldIndependent w d (install .probe) (install w))
    (finish : ∀ w, Nat → M w Val)
    (step : ∀ w n, finish w n = do
      install w
      initSelf env self name.spelling (.obj c)
      evalStaticInitializers ((Machine.hooks w n).expr {env with this := .obj c, home := some c})
        c (staticInitializers ms keys)
      pure (.obj c)) :
    Option ((ticks : Nat) ×' {t : State World.probe //
      ∀ w d n, finish w n (linkState w d s) =
        if n < ticks then .fuel else .ok (.obj c) (linkState w d t)}) := do
  guard (keys.length == (fieldInits ms).length)
  match made : (install .probe >>= fun _ => initSelf env self name.spelling (.obj c)) s with
  | .ok () u =>
    let some ⟨ticks, t, writes⟩ := fields? {env with this := .obj c, home := some c}
      c own u (staticInitializers ms keys) | none
    return ⟨ticks, t, by
      intro w d n
      have ready := ((independent w d).bind fun _ => wi_initSelf w env self name.spelling (.obj c)) s
      rw [made, transportResult] at ready
      rw [step, ← bind_assoc]
      rw [M.bind_apply, ready]
      simp only [M.bind_apply, writes]
      by_cases low : n < ticks <;> simp only [low, ↓reduceIte] <;> rfl⟩
  | _ => none

private def instanceFields (ms : List ClassMember) (keys : List (Bool × PropertyKey)) :=
  (keys.zip (fieldInits ms)).filterMap fun ((static, k), init) =>
    if static then none else some (k, init)

def check? (s : State World.probe) (env : Env) (name : DisplayName) (self : Bool)
    (ctor : Func) (ms : List ClassMember) (c : Addr) (closed : Env)
    (keys : List (Bool × PropertyKey)) (own : c.region ≠ 0) :
    Option ((ticks : Nat) ×' {t : State World.probe //
      ∀ w d n, Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys
        (linkState w d s) = if n < ticks then .fuel else .ok (.obj c) (linkState w d t)}) :=
  checkWith? s env name self ms c keys own
    (fun _ => modifyObj c fun o => {o with code := some (.closure ctor closed (instanceFields ms keys))})
    (fun _ _ _ => rfl) (fun w n => Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys)
    (fun _ _ => rfl)

def derived? (s : State World.probe) (env : Env) (name : DisplayName) (self : Bool)
    (ctor : Option (List Stmt × SuperCall × Func)) (ms : List ClassMember) (c : Addr) (closed : Env)
    (keys : List (Bool × PropertyKey)) (own : c.region ≠ 0) :
    Option ((ticks : Nat) ×' {t : State World.probe //
      ∀ w d n, Machine.derivedClassFinish (Machine.hooks w n).expr env name self ms ctor c closed keys
        (linkState w d s) = if n < ticks then .fuel else .ok (.obj c) (linkState w d t)}) :=
  let fields := instanceFields ms keys
  checkWith? s env name self ms c keys own
    (fun _ => if fields.isEmpty then pure () else
      modifyObj c fun o => {o with code := some (derivedCtorCode closed ctor fields).1})
    (by intro w d; split <;> exact fun _ => rfl)
    (fun w n => Machine.derivedClassFinish (Machine.hooks w n).expr env name self ms ctor c closed keys)
    (fun _ _ => rfl)

end Debundle.Checker.MachineClassStatic

end

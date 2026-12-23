module

public import Checker.Machine.ClassWorld
public import EsmSplit.CoreJS.Machine.MachineExpression

public section

namespace Debundle.Checker.MachineClassStatic

open CoreJS CoreJS.LinkedBehavior

private theorem literal {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (w : World) (env : Env) (n : Nat) (s : State w) :
    (Machine.hooks w n).expr env e s = if n < 2 then .fuel else .ok v s := by
  cases n with
  | zero => rfl
  | succ n =>
    change ((Machine.run (n+1) (.expr env e, []) >>= Machine.Ret.val?) s) = _
    rw [Machine.literalStep hit]
    cases n <;> rfl

private structure Initializer (e : Expr) where
  value : Val
  ticks : Nat
  run : ∀ w (env : Env) n (s : State w),
    (Machine.hooks w n).expr env e s = if n < ticks then .fuel else .ok value s

private def initializer? (e : Expr) : Option (Initializer e) := do
  if let some v := e.literalValue?.attach then
    return ⟨v.val, 2, literal v.property⟩
  match eq : e with
  | .unary .not (.num x) =>
    return ⟨.bool (!(!(x == 0.0 || x.isNaN))), 4, by
      subst e
      intro w env n s
      match n with
      | 0 | 1 | 2 | 3 | _+4 => rfl⟩
  | _ => none

/-- All fields run in order with the same nested budget, so the
threshold is the maximum of their individual costs. -/
private def fields? (env : Env) (c : Addr) (own : c.region ≠ 0) (s : State World.probe) :
    (xs : List (Option PropertyKey × Expr)) → Option ((ticks : Nat) ×' {t : State World.probe //
      ∀ w d n, evalStaticInitializers ((Machine.hooks w n).expr env) c xs (linkState w d s) =
        if n < ticks then .fuel else .ok () (linkState w d t)})
  | [] => some ⟨0, s, by intro w d n; simp [evalStaticInitializers] <;> rfl⟩
  | (none, _) :: _ => none
  | (some key, init) :: rest => do
    let item ← initializer? init
    match made : createData c key item.value s with
    | .ok () u =>
      let some ⟨ticks, t, tail⟩ := fields? env c own u rest | none
      return ⟨max item.ticks ticks, t, by
        intro w d n
        simp only [evalStaticInitializers, M.bind_apply, item.run]
        by_cases short : n < item.ticks
        · simp [short, show n < max item.ticks ticks by omega]
        · simp [short, createData_from_probe own made w d, tail, show n < max item.ticks ticks ↔ n < ticks by omega]⟩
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
writes. Every field needs a key; static blocks have no literal budget. -/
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

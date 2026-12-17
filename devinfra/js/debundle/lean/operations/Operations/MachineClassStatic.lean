module

public import Operations.MachineClassWorld
public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.PrimitiveLiteral

public section

namespace EsmSplit.Approaches.Operations.MachineClassStatic

open CoreJS CoreJS.LinkedBehavior

private theorem literal {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (w : World) (env : Env) (n : Nat) (s : State w) :
    (Machine.hooks w n).expr env e s = if n < 2 then .fuel else .ok v s := by
  match n with
  | 0 | 1 =>
    cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;>
      subst hit <;> rfl
  | k + 2 =>
    rw [ite_eq_right (by omega)]
    cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;>
      subst hit <;> rfl

/-- Each field uses the same nested budget. At zero and one tick the
first literal exhausts it; an empty sequence needs no expression tick. -/
private def fields? (env : Env) (c : Addr) (own : c.region ≠ 0) (s : State World.probe) :
    (xs : List (Option PropertyKey × Expr)) → Option {t : State World.probe //
      ∀ w d n, evalStaticInitializers ((Machine.hooks w n).expr env) c xs (linkState w d s) =
        if n < 2 ∧ xs.isEmpty = false then .fuel else .ok () (linkState w d t)}
  | [] => some ⟨s, by intro w d n; simp [evalStaticInitializers] <;> rfl⟩
  | (none, _) :: _ => none
  | (some key, init) :: rest => do
    let some v := init.literalValue?.attach | none
    match made : createData c key v.val s with
    | .ok () u =>
      let some ⟨t, tail⟩ := fields? env c own u rest | none
      return ⟨t, by
        intro w d n
        simp only [evalStaticInitializers, M.bind_apply, literal v.property]
        by_cases short : n < 2
        · simp [short]
        · simp [short, createData_from_probe own made w d, tail]⟩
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
    Option {t : State World.probe //
      (∀ w d n, Machine.baseClassFinish (Machine.hooks w (n+2)).expr env name self ctor ms c closed keys
        (linkState w d s) = .ok (.obj c) (linkState w d t)) ∧
      ∀ w d n, n < 2 →
        Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys
          (linkState w d s) = .fuel ∨
        Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys
          (linkState w d s) = .ok (.obj c) (linkState w d t)} := do
  guard (keys.length == (fieldInits ms).length)
  match made : install env name self ctor ms c closed keys s with
  | .ok () u =>
    let some ⟨t, writes⟩ := fields? {env with this := .obj c, home := some c}
      c own u (staticInitializers ms keys) | none
    return ⟨t, by
      have ran (w : World) (d : Display) (n : Nat) :
          Machine.baseClassFinish (Machine.hooks w n).expr env name self ctor ms c closed keys
            (linkState w d s) =
          if n < 2 ∧ (staticInitializers ms keys).isEmpty = false then .fuel
          else .ok (.obj c) (linkState w d t) := by
        have ready := installWorld w d env name self ctor ms c closed keys s
        rw [made, transportResult] at ready
        simp only [finish, M.bind_apply, ready, writes]
        by_cases low : n < 2 ∧ (staticInitializers ms keys).isEmpty = false <;>
          simp only [low, ↓reduceIte] <;> rfl
      constructor
      · intro w d n
        rw [ran, ite_eq_right (by omega)]
      · intro w d n _
        rw [ran]
        split <;> simp⟩
  | _ => none

end EsmSplit.Approaches.Operations.MachineClassStatic

end

module

public import Operations.MachineDeclaration

public section

namespace EsmSplit.Approaches.Operations.MachineDeclaration

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

private def startClass (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) :
    M w (Env × Addr × Addr × Env) := do
  let inner ← selfScope env self name.spelling
  let (proto, c, closed) ← baseClassStart inner name ctor []
  return (inner, proto, c, closed)

private theorem startWorld (w : World) (d : Display) (env : Env) (name : DisplayName)
    (self : Bool) (ctor : Func) :
    WorldIndependent w d (startClass env name self ctor) (startClass env name self ctor) := by
  unfold startClass
  apply (wi_selfScope w env self name.spelling).bind
  intro inner
  simp only [baseClassStart, bind_assoc, pure_bind]
  apply (wi_alloc w _).bind
  intro proto
  apply (wi_alloc w _).bind
  intro c
  exact (wi_initializeObj w _ _).bind fun _ => wi_pure _ _

/-- With no members there are no keys to evaluate or initializers to run. -/
private def finishClass (env : Env) (name : DisplayName) (self : Bool) (ctor : Func)
    (c : Addr) (closed : Env) : M w Val := do
  modifyObj c fun o => { o with code := some (.closure ctor closed []) }
  initSelf env self name.spelling (.obj c)
  return .obj c

private theorem finishWorld (w : World) (d : Display) (env : Env) (name : DisplayName)
    (self : Bool) (ctor : Func) (c : Addr) (closed : Env) :
    WorldIndependent w d (finishClass env name self ctor c closed)
      (finishClass env name self ctor c closed) := by
  unfold finishClass
  apply WorldIndependent.bind (fun _ => rfl)
  exact fun _ => (wi_initSelf w _ _ _ _).bind fun _ => wi_pure _ _

private theorem classRun {w : World} {s t u : State w} {env inner closed : Env}
    {name : DisplayName} {self : Bool} {ctor : Func} {proto c dest : Addr} {x : Name} {v : Val}
    (bound : env.vars.lookup x = some dest)
    (start : startClass env name self ctor s = .ok (inner, proto, c, closed) t)
    (finish : finishClass inner name self ctor c closed t = .ok v u) (n : Nat) :
    Machine.execStmt (n+2) env (.decl .let_ x (.cls name self ctor [])) s =
      if n < 4 then .fuel else .ok .normal (u.assign dest v) := by
  let enter : M w Next := do
    let env' ← selfScope env self name.spelling
    let (a, b, scope) ← baseClassStart env' name ctor []
    pure (.members env' a b [], [.baseClassMembers env' name self ctor [] b scope])
  have made : enter s = .ok (.members inner proto c [],
      [.baseClassMembers inner name self ctor [] c closed]) t := by
    have build : enter = (startClass env name self ctor >>= fun (e,a,b,scope) =>
        pure (.members e a b [], [.baseClassMembers e name self ctor [] b scope])) := by
      simp only [enter, startClass, bind_assoc, pure_bind]
    rw [build, M.bind_apply, start]
    rfl
  change ((Next.over [.declStmt env .let_ x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  match n with
  | 0 | 1 => rfl
  | k + 2 =>
    change ((Next.over [.declStmt env .let_ x] <$> guarded (do
      give (.val (← finishClass inner name self ctor c closed)))) >>=
        Machine.run k >>= Ret.flow?) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, finish]
    cases k with
    | zero => rfl
    | succ k =>
      change ((Next.over [] <$> guarded (do
        initVar env x v
        give (.flow .normal))) >>= Machine.run k >>= Ret.flow?) u = _
      simp only [initVar, bound]
      cases k <;> rfl

/-- Keep the entire post-state, including the class self binding and
the constructor/prototype cycle. Failed allocations cannot justify a budget. -/
def emptyClass? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl .let_ x (.cls name self ctor []), env) => do
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    match start : startClass env name self ctor {s with region := id+1} with
    | .ok (inner, proto, c, closed) t =>
      match finish : finishClass inner name self ctor c closed t with
      | .ok v u =>
        return ⟨6, {u.assign dest.val v with region := 0}, by
          intro fuel w _ d
          match fuel with
          | 0 | 1 => rfl
          | n + 2 =>
            have begun := startWorld w d env name self ctor {s with region := id+1}
            have done := finishWorld w d inner name self ctor c closed t
            rw [start, transportResult] at begun
            rw [finish, transportResult] at done
            have ran := classRun dest.property begun done n
            change Machine.execStmt (n+2) env (.decl .let_ x (.cls name self ctor []))
              {linkState w d s with region := id+1} = _ at ran
            simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
              modifyState, M.bind_apply, ran, show n+2 < 6 ↔ n < 4 by omega]
            by_cases low : n < 4 <;> simp only [low, ↓reduceIte] <;> rfl⟩
      | _ => none
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineDeclaration

end

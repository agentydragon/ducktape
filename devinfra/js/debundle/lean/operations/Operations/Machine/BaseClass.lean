module

public import Operations.Machine.ClassMembers
public import Operations.Machine.ClassStatic
public import Operations.Machine.Declaration
public import Operations.Machine.Object

public section

namespace EsmSplit.Approaches.Operations.MachineDeclaration

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

private def startClass (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (ms : List ClassMember) :
    M w (Env × Addr × Addr × Env) := do
  let inner ← selfScope env self name.spelling
  let (proto, c, closed) ← baseClassStart inner name ctor ms
  return (inner, proto, c, closed)

private theorem startWorld (w : World) (d : Display) (env : Env) (name : DisplayName)
    (self : Bool) (ctor : Func) (ms : List ClassMember) :
    WorldIndependent w d (startClass env name self ctor ms) (startClass env name self ctor ms) := by
  unfold startClass
  apply (wi_selfScope w env self name.spelling).bind
  intro inner
  simp only [baseClassStart, bind_assoc, pure_bind]
  apply (wi_alloc w _).bind
  intro proto
  apply (wi_alloc w _).bind
  intro c
  exact (wi_initializeObj w _ _).bind fun _ => wi_pure _ _

private theorem finishRun {w : World} {env inner closed : Env} {name : DisplayName}
    {self : Bool} {ctor : Func} {c dest : Addr} {x : Name} {s t : State w}
    {ms : List ClassMember} {keys : List (Bool × PropertyKey)}
    {kind : DeclKind}
    (stored : (if kind == .var then writeVar env x (.obj c) else initVar env x (.obj c)) t =
      .ok () (t.assign dest (.obj c)))
    (high : ∀ n, baseClassFinish (hooks w (n+2)).expr inner name self ctor ms c closed keys s =
      .ok (.obj c) t)
    (low : ∀ n, n < 2 → baseClassFinish (hooks w n).expr inner name self ctor ms c closed keys s =
      .fuel ∨ baseClassFinish (hooks w n).expr inner name self ctor ms c closed keys s = .ok (.obj c) t)
    (n : Nat) :
    (Machine.run n (.ret (.keys keys), [.baseClassMembers inner name self ctor ms c closed,
      .declStmt env kind x]) >>= Ret.flow?) s =
      if n < 3 then .fuel else .ok .normal (t.assign dest (.obj c)) := by
  cases n with
  | zero => rfl
  | succ k =>
    change ((Next.over [.declStmt env kind x] <$> guarded (do
      give (.val (← baseClassFinish (hooks w k).expr inner name self ctor ms c closed keys)))) >>=
        Machine.run k >>= Ret.flow?) s = _
    by_cases short : k < 2
    · rcases low k short with exhausted | done
      · rw [ite_eq_left (by omega)]
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, exhausted]
      · simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, done]
        match k with
        | 0 => rfl
        | 1 =>
          change ((Next.over [] <$> guarded (do
            if kind == .var then writeVar env x (.obj c) else initVar env x (.obj c)
            give (.flow .normal))) >>= Machine.run 0 >>= Ret.flow?) t = _
          by_cases mutable : (kind == .var) = true
          · rw [ite_eq_left mutable] at stored ⊢
            simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
            rfl
          · rw [ite_eq_right mutable] at stored ⊢
            simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
            rfl
        | k+2 => omega
    obtain ⟨j, rfl⟩ : ∃ j, k = j+2 := ⟨k-2, by omega⟩
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, high]
    change ((Next.over [] <$> guarded (do
      if kind == .var then writeVar env x (.obj c) else initVar env x (.obj c)
      give (.flow .normal))) >>= Machine.run (j+1) >>= Ret.flow?) t = _
    by_cases mutable : (kind == .var) = true
    · rw [ite_eq_left mutable] at stored ⊢
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
      rfl
    · rw [ite_eq_right mutable] at stored ⊢
      simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, stored]
      rfl

private theorem classRun {G : World → Prop} {w : World} (hw : G w) {d : Display} {s : State w} {t u : State World.probe}
    {env inner closed : Env} {name : DisplayName} {self : Bool} {ctor : Func}
    {kind : DeclKind} {proto c dest : Addr} {x : Name} {ms : List ClassMember}
    (start : startClass env name self ctor ms s = .ok (inner, proto, c, closed) (linkState w d t))
    (members : MachineClassMembers.Budget G inner proto c t ms)
    (finish : ∀ k,
      (Machine.run k (.ret (.keys members.keys), [.baseClassMembers inner name self ctor ms c closed,
        .declStmt env kind x]) >>= Ret.flow?) (linkState w d members.next) =
        if k < 3 then .fuel else .ok .normal ((linkState w d u).assign dest (.obj c))) (n : Nat) :
    Machine.execStmt (n+2) env (.decl kind x (.cls name self ctor ms)) s =
      if n < members.ticks + 3 then .fuel else .ok .normal ((linkState w d u).assign dest (.obj c)) := by
  let enter : M w Next := do
    let env' ← selfScope env self name.spelling
    let (a, b, scope) ← baseClassStart env' name ctor ms
    pure (.members env' a b ms, [.baseClassMembers env' name self ctor ms b scope])
  have made : enter s = .ok (.members inner proto c ms,
      [.baseClassMembers inner name self ctor ms c closed]) (linkState w d t) := by
    have build : enter = (startClass env name self ctor ms >>= fun (e,a,b,scope) =>
        pure (.members e a b ms, [.baseClassMembers e name self ctor ms b scope])) := by
      simp only [enter, startClass, bind_assoc, pure_bind]
    rw [build, M.bind_apply, start]
    rfl
  change ((Next.over [.declStmt env kind x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  change (Machine.run n (.members inner proto c ms, [.baseClassMembers inner name self ctor ms c closed,
    .declStmt env kind x]) >>= Ret.flow?) (linkState w d t) = _
  by_cases low : n < members.ticks
  · rw [M.bind_apply, members.short w hw d _ n low, ite_eq_left (by omega)]
  obtain ⟨k, rfl⟩ : ∃ k, n = k + members.ticks := ⟨n - members.ticks, by omega⟩
  rw [M.bind_apply, members.run w hw, ← M.bind_apply, finish]
  simp only [show (k + members.ticks < members.ticks + 3) ↔ k < 3 by omega]

/-- A class declaration uses two ticks to enter the class expression,
a budget for the members, then three ticks to finish and publish. -/
def baseClassFor? (G : World → Prop) (stable : Option (PLift (MachineClassMembers.SymbolRead G)))
    (s : State World.probe) : (u : LinkedUnit) → Option (BudgetFor G s u)
  | (id, .decl kind x (.cls name self ctor ms), env) => do
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    match start : startClass env name self ctor ms {s with region := id+1} with
    | .ok (inner, proto, c, closed) t =>
      let .isTrue own := (inferInstance : Decidable (c.region ≠ 0)) | none
      let members ← MachineClassMembers.check? stable inner proto c t ms
      let ⟨u, done⟩ ← MachineClassStatic.check? members.next inner name self ctor ms c closed members.keys own
      let ⟨_,written⟩ ← MachineObject.publish? u kind env x dest.val (.obj c) dest.property
      return ⟨members.ticks + 5, {u.assign dest.val (.obj c) with region := 0}, by
        intro fuel w hw d
        match fuel with
        | 0 | 1 => rw [ite_eq_left (by omega)] <;> rfl
        | n + 2 =>
          have begun := startWorld w d env name self ctor ms {s with region := id+1}
          rw [start, transportResult] at begun
          have ran := classRun (u := u) hw begun members
            (finishRun (written w d) (done.1 w d) (done.2 w d)) n
          change Machine.execStmt (n+2) env (.decl kind x (.cls name self ctor ms))
            {linkState w d s with region := id+1} = _ at ran
          simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
            modifyState, M.bind_apply, ran, show n+2 < members.ticks + 5 ↔ n < members.ticks + 3 by omega]
          by_cases low : n < members.ticks + 3 <;> simp only [low, ↓reduceIte] <;> rfl⟩
    | _ => none
  | _ => none

def baseClass? := baseClassFor? (fun _ => True) none

end EsmSplit.Approaches.Operations.MachineDeclaration

end

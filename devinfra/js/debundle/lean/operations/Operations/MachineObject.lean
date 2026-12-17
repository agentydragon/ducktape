module

public import Operations.MachineClassWorld
public import Operations.MachineDeclaration
public import Operations.MachineProjection

public section

namespace EsmSplit.Approaches.Operations.MachineObject

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World} {env : Env} {a : Addr} {s t : State w} {text : JSString}
    {key : String} {rhs : Expr} {v : Val}

/-- Enter the property, evaluate its name, and resume propKey. -/
private theorem keyStep (hit : text.toString? = some key) (env : Env) (a : Addr)
    (rhs : Expr) (ps : List PropDef) (k : List Frame) (s : State w) (n : Nat) :
    Machine.run (n+3) (.props env a (.init (.str text) rhs :: ps), k) s =
      Machine.run n (.expr env rhs, .propValue a (.str key) :: .propsRest env a ps :: k) s := by
  change ((Next.over (.propsRest env a ps :: k) <$> guarded (resume (hooks w n) (.val (.str text))
    (.propKey env a (.init (.str text) rhs)))) >>= Machine.run n) s = _
  simp only [resume, Ret.val?, pure_bind, stringKey hit]
  rfl

/-- The write consumes one tick, and returning through propsRest another.
Even at the short bound the write must succeed before the machine can exhaust. -/
private theorem writeStep (made : createData a (.str key) v s = .ok () t)
    (env : Env) (ps : List PropDef) (k : List Frame) (n : Nat) :
    Machine.run (n+1) (.ret (.val v), .propValue a (.str key) :: .propsRest env a ps :: k) s =
      Machine.run n (.ret .unit, .propsRest env a ps :: k) t := by
  change ((Next.over (.propsRest env a ps :: k) <$> guarded (do
    createData a (.str key) v
    give .unit)) >>= Machine.run n) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

private theorem initStep (hit : text.toString? = some key) (lit : rhs.literalValue? = some v)
    (made : createData a (.str key) v s = .ok () t)
    (env : Env) (ps : List PropDef) (k : List Frame) (n : Nat) :
    Machine.run n (.props env a (.init (.str text) rhs :: ps), k) s =
      if n < 6 then .fuel else Machine.run (n-6) (.props env a ps, k) t := by
  match n with
  | 0 | 1 | 2 => rfl
  | 3 => rw [keyStep hit]; rfl
  | 4 => rw [keyStep hit, MachineProjection.Reads.literal lit]; rfl
  | 5 => rw [keyStep hit, MachineProjection.Reads.literal lit, writeStep made]; rfl
  | n+6 =>
    rw [ite_eq_right (by omega), keyStep hit, MachineProjection.Reads.literal lit, writeStep made]
    rfl

/-- Check each write against the object left by the preceding property.
The empty tail consumes four ticks: props, objectDone, the declaration and return. -/
private def properties? (env : Env) (x : Name) (dest a : Addr)
    (bound : env.vars.lookup x = some dest) (own : a.region ≠ 0) (s : State World.probe) :
    (ps : List PropDef) → Option {t : State World.probe //
      ∀ w d n, (Machine.run n (.props env a ps, [.objectDone a, .declStmt env .const x]) >>=
        Ret.flow?) (linkState w d s) =
        if n < ps.length * 6 + 4 then .fuel else .ok .normal (linkState w d t)}
  | [] => some ⟨s.assign dest (.obj a), by
      intro w d n
      match n with
      | 0 | 1 | 2 => rfl
      | k + 3 =>
        change ((Next.over [] <$> guarded (do
          initVar env x (.obj a)
          give (.flow .normal))) >>= Machine.run k >>= Ret.flow?) (linkState w d s) = _
        simp only [initVar, bound]
        cases k <;> rfl⟩
  | .init (.str text) rhs :: ps => do
    let some key := text.toString?.attach | none
    let some value := rhs.literalValue?.attach | none
    match made : createData a (.str key.val) value.val s with
    | .ok () mid =>
      let some ⟨t, tail⟩ := properties? env x dest a bound own mid ps | none
      return ⟨t, by
        intro w d n
        have written := createData_from_probe own made w d
        rw [M.bind_apply, initStep key.property value.property written]
        simp only [List.length_cons]
        by_cases short : n < 6
        · rw [ite_eq_left short, ite_eq_left (by omega)]
        rw [ite_eq_right short, ← M.bind_apply, tail]
        simp only [show n-6 < ps.length * 6 + 4 ↔ n < (ps.length + 1) * 6 + 4 by omega]⟩
    | _ => none
  | _ => none

private theorem objectRun {ps : List PropDef} {x : Name}
    (made : alloc { proto := some objectProto, props := [] } s = .ok a t) (n : Nat) :
    Machine.execStmt (n+2) env (.decl .const x (.obj ps)) s =
      (Machine.run n (.props env a ps, [.objectDone a, .declStmt env .const x]) >>= Ret.flow?) t := by
  let enter : M w Next := do
    let addr ← alloc { proto := some objectProto, props := [] }
    pure (.props env addr ps, [.objectDone addr])
  change ((Next.over [.declStmt env .const x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [enter, map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- Two entry ticks, six per property and four for the final continuation. -/
def check? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl .const x (.obj ps), env) => do
    let some dest := (env.vars.lookup x).attach | none
    guard (s.cellAt dest.val).isSome
    match made : alloc { proto := some objectProto, props := [] } {s with region := id+1} with
    | .ok a t =>
      let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
      let ⟨u, done⟩ ← properties? env x dest.val a dest.property own t ps
      return ⟨ps.length * 6 + 6, {u with region := 0}, by
        intro fuel w _ d
        match fuel with
        | 0 | 1 => rw [ite_eq_left (by omega)] <;> rfl
        | n + 2 =>
          have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] }
            {s with region := id+1}
          rw [made, transportResult] at linked
          have ran := objectRun (env := env) (ps := ps) (x := x) linked n
          rw [done] at ran
          change Machine.execStmt (n+2) env (.decl .const x (.obj ps))
            {linkState w d s with region := id+1} = _ at ran
          simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
            modifyState, M.bind_apply, ran, show n+2 < ps.length * 6 + 6 ↔ n < ps.length * 6 + 4 by omega]
          by_cases low : n < ps.length * 6 + 4 <;> simp only [low, ↓reduceIte] <;> rfl⟩
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineObject

end

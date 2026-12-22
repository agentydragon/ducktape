module

public import Operations.Machine.Initializer

public section

namespace EsmSplit.Approaches.Operations.MachineStringAppend

open CoreJS CoreJS.Machine

/-- [ApplyStringOrNumericBinaryOperator](https://tc39.es/ecma262/#sec-applystringornumericbinaryoperator)
on two primitive text strings has no conversion hooks. After reading the
live binding and evaluating the literal, the write and return cost the
same three ticks as an ordinary PutValue. -/
theorem appendString {env : Env} {x : Name} {c : Addr} {a : String} {s : State w}
    (linked : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some (.str (.text a)), true⟩)
    (b : String) (fuel : Nat) :
    Machine.execStmt fuel env (.expr (.assignOp (.var x) .add (.str (.text b)))) s =
      if fuel < 8 then .fuel else .ok .normal (s.assign c (.str (.text (a ++ b)))) := by
  have read : readVar env x s = .ok (.str (.text a)) s := by
    simp only [readVar, linked, M.bind_apply, getState, live]
    rfl
  let next (old : Val) : Next :=
    (.expr env (.str (.text b)), [.assignOpRhs env (.name x) .add old])
  match fuel with
  | 0 | 1 | 2 | 3 => rfl
  | n+4 =>
    change ((Next.over [.exprStmt] <$> guarded (readVar env x >>= fun old => pure (next old))) >>=
      Machine.run n >>= Ret.flow?) s = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
    cases n with
    | zero => rfl
    | succ n =>
      have done := SharedPrefix.finishPut linked live (.str (.text (a ++ b))) n
      simp only [M.bind_apply] at done
      simp only [show n+1+4 < 8 ↔ n < 3 by omega]
      cases n <;> exact done

/-- Facts shared with clients that interpret the resolved write at another
budget. The value uses the text read from this exact binding. -/
inductive Resolved (s : State w) : LinkedUnit → Addr → Val → Prop where
  | append {id : Nat} {env : Env} {x : Name} {c : Addr} {a b : String}
      (reached : ReachedString s env x c a) :
      Resolved s (id, .expr (.assignOp (.var x) .add (.str (.text b))), env) c (.str (.text (a ++ b)))

/-- Both the reached-state exchange and the prefix budget use the same
resolved write. Transport requires the complete live binding, not just
its string value. -/
structure Write (s : State w) (u : LinkedUnit) where
  cell : Addr
  value : Val
  resolved : Resolved s u cell value
  run : ∀ {w' : World} (t : State w'), t.cellAt cell = s.cellAt cell → ∀ fuel,
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) t =
      if fuel < 8 then .fuel else .ok .normal {t.assign cell value with region := 0}

def write? (s : State w) : (u : LinkedUnit) → Option (Write s u)
  | (id, .expr (.assignOp (.var x) .add (.str (.text b))), env) => do
    match linked : env.vars.lookup x with
    | some c =>
      match live : s.cellAt c with
      | some ⟨some (.str (.text a)), true⟩ =>
        let reached : ReachedString s env x c a := ⟨linked, live⟩
        return ⟨c, .str (.text (a ++ b)), .append reached, by
          intro w' t same fuel
          change CoreJS.inRegion id (Machine.execStmt fuel env _) t = _
          have hit := reached.atState {t with region := id+1} same
          rw [inRegion_result, appendString hit.linked hit.live]
          by_cases low : fuel < 8 <;> simp only [low, ↓reduceIte] <;> rfl⟩
      | _ => none
    | none => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineStringAppend

end

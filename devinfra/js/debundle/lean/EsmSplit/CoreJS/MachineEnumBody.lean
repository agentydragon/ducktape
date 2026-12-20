module

public import EsmSplit.CoreJS.EnumFirstWrite
public import EsmSplit.CoreJS.MachineExpression

public section

namespace CoreJS.OrdinaryEnum

open Machine

variable {w : World} {env : Env} {s : State w} {param : Name} {a c : Addr}

def Body.cost : Body → Nat
  | .receiver => 1
  | .field .. => 9
  | .numeric .. => 17
  | .seq left right => left.cost + right.cost + 2

private theorem numericWrites {key : String} {value : Float}
    (live : readVar env param s = .ok (.obj a) s)
    (forward : ∀ n, setProp (Machine.call n) (.obj a) (.str key) (.num value) s =
      .ok () (s.withOwnData a key (.num value)))
    (reverse : ∀ n, setProp (Machine.call n) (.obj a) (.str (Num.toString value)) (.str key)
      (s.withOwnData a key (.num value)) =
        .ok () ((s.withOwnData a key (.num value)).withOwnData a (Num.toString value) (.str key))) :
    Evaluates s env ((Body.numeric key value).expr param) 17 (.str key)
      ((Body.numeric key value).update a s) := by
  let index := Expr.assign (.member (.var param) (.str (.text key))) (.num value)
  have read := Evaluates.named live
  have inner : Evaluates s env index 9 (.num value) (s.withOwnData a key (.num value)) :=
    Evaluates.assignMember read (j := 1) (fun _ _ => rfl) forward
  intro k n
  change Machine.run (n+14+1) (.expr env (.var param),
    .targetBase env index :: .assignTarget env (.str (.text key)) :: k) s = _
  rw [read]
  change Machine.run (n+4+9) (.expr env index,
    .targetKey (.obj a) :: .assignTarget env (.str (.text key)) :: k) s = _
  rw [inner]
  change ((Next.over k <$> guarded (do
    setProp (Machine.call n) (.obj a) (.str (Num.toString value)) (.str key)
    give (.val (.str key)))) >>= Machine.run n) (s.withOwnData a key (.num value)) = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, reverse n]
  rfl

/-- Replay the comma tree on the same fresh receiver. Numeric members
first assign the number and use that result as the reverse key. -/
theorem Body.evaluates (b : Body) (bound : env.vars.lookup param = some c)
    (s : State w) (rest : List String) (keys : OpenKeys s a c (b.keys ++ rest))
    (distinct : (b.keys ++ rest).Nodup) :
    Evaluates s env (b.expr param) b.cost (b.result a) (b.update a s) ∧
      OpenKeys (b.update a s) a c rest := by
  have read {s : State w} {xs : List String} (h : OpenKeys s a c xs) : readVar env param s = .ok (.obj a) s := by
    simp [readVar,bound,M.bind_apply,getState,h.cell]; rfl
  induction b generalizing rest s with
  | receiver => exact ⟨Evaluates.named (read keys),keys⟩
  | field key value =>
    change (key :: rest).Nodup at distinct
    have first := (List.nodup_cons.mp distinct).1
    exact ⟨Evaluates.assignMember (Evaluates.named (read keys)) (j := 1) (fun _ _ => rfl)
      (fun n => (keys.write first (.str value) (Machine.call n)).1),
      (keys.write first (.str value) (Machine.call 0)).2⟩
  | numeric key value =>
    change (key :: Num.toString value :: rest).Nodup at distinct
    obtain ⟨first,remaining⟩ := List.nodup_cons.mp distinct
    have next := (List.nodup_cons.mp remaining).1
    have kept := (keys.write first (.num value) (Machine.call 0)).2
    exact ⟨numericWrites (read keys) (fun n => (keys.write first (.num value) (Machine.call n)).1)
      (fun n => (kept.write next (.str key) (Machine.call n)).1),
      (kept.write next (.str key) (Machine.call 0)).2⟩
  | seq left right ihLeft ihRight =>
    simp only [Body.keys,List.append_assoc] at keys distinct
    obtain ⟨l,kept⟩ := ihLeft s (right.keys ++ rest) keys distinct
    have tail := distinct.sublist (List.sublist_append_right left.keys (right.keys ++ rest))
    obtain ⟨r,final⟩ := ihRight _ rest kept tail
    refine ⟨?_,final⟩
    intro k n
    rw [Body.cost,show n+(left.cost+right.cost+2) = n+right.cost+1+left.cost+1 by omega]
    change Machine.run (n+right.cost+1+left.cost)
      (.expr env (left.expr param),.seqLeft env (right.expr param) :: k) s = _
    rw [l]
    exact r k n

end CoreJS.OrdinaryEnum

end

module

public import Operations.Machine.Exchange

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarFrames

open CoreJS

variable {w : World} {a b : LinkedUnit}

abbrev Write := MachineExchange.Write

namespace Write

abbrev check? (u : LinkedUnit) : Option (Write u) := MachineExchange.write? u

def literal {id : Nat} {env : Env} {kind : DeclKind} {x : Name}
    {e : Expr} {v : Val} {dest : Addr} (lex : kind ≠ .var)
    (bound : env.vars.lookup x = some dest) (lit : e.literalValue? = some v) :
    Write (id, .decl kind x e, env) :=
  ⟨dest, v, ⟨kind, x, e, rfl, lex, bound, lit⟩, MachineExchange.literalPrimitive lit,
    fun _ n s => SharedPrefix.literalWrite (s := s) (id := id) lex bound lit n⟩

theorem machineStep (x : Write a) (w : World) (n : Nat) (s : State w) :
    Machine.runUnits n [a] s =
      if n < 4 then .fuel else .ok () {s.assign x.cell x.value with region := 0} := by
  obtain ⟨id, stmt, env⟩ := a
  match n with
  | 0 => rfl
  | 1 =>
    obtain ⟨kind, name, e, shape, _⟩ := x.resolved
    change stmt = _ at shape
    subst stmt
    rfl
  | k + 2 =>
    have step := x.budget w k s
    simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at step
    simp only [Machine.runUnits, M.bind_apply, step]
    by_cases small : k < 2
    · rw [ite_eq_left small, ite_eq_left (by omega)]
    · rw [ite_eq_right small, ite_eq_right (by omega)]
      rfl

/-- A guard on any other cell survives a normal step. This includes the
uninitialized status of a second destination at a reached cut. -/
theorem frame (x : Write a) {s t : State w} {n cost : Nat}
    (hit : (if n < cost then Res.fuel else
      Res.ok () {s.assign x.cell x.value with region := 0}) = .ok () t)
    (c : Addr) (other : c ≠ x.cell) : t.cellAt c = s.cellAt c := by
  split at hit
  · contradiction
  cases hit
  exact s.cellAt_assign_other x.cell x.value c other

theorem machineFrame (x : Write a) {fuel : Nat} {s t : State w}
    (hit : Machine.runUnits fuel [a] s = .ok () t)
    (c : Addr) (other : c ≠ x.cell) : t.cellAt c = s.cellAt c :=
  x.frame ((x.machineStep w fuel s).symm.trans hit) c other

theorem machine (x : Write a) (y : Write b) (distinct : x.cell ≠ y.cell)
    (fuel : Nat) (s : State w) : Machine.runUnits fuel [a,b] s = Machine.runUnits fuel [b,a] s := by
  match fuel with
  | 0 | 1 =>
    change Machine.runUnits _ ([a] ++ [b]) s = Machine.runUnits _ ([b] ++ [a]) s
    rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply,
      x.machineStep, y.machineStep]
    rfl
  | n + 2 => exact congrFun (MachineExchange.commute x y distinct [] [] n) s

end Write

end EsmSplit.Approaches.Operations.ScalarFrames

end

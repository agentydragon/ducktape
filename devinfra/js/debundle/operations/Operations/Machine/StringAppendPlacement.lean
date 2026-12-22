module

public import Operations.Machine.Region
public import Operations.Machine.Prefix
public import Operations.Machine.Segments
public import EsmSplit.CoreJS.ExchangeScript

public section

namespace EsmSplit.Approaches.Operations.MachineStringAppendPlacement

open CoreJS CoreJS.LinkedBehavior

/-- The opaque row retains functions without invoking their bodies. The
machine uses the same local initializer even when there is too little fuel
left to return. Locality only constrains its successful runs. -/
theorem retainedLocal (env : Env) (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) (fs : List (String × Nat × Bool)) (r : Nat) (w : World) (fuel : Nat)
    (owns : ∀ x ∈ decls.map (·.1), ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r (fun _ => False) (Machine.execStmt fuel env (.opaque code decls funs free (.closures fs)) : M w Flow) := by
  unfold Machine.execStmt
  apply Local.bind'
  · cases fuel with
    | zero => exact local_outOfFuel
    | succ n =>
      have h : MachineRegion.Uncaught w [] := by
        intro m err s v t
        cases m <;> intro done <;> cases done
      exact MachineRegion.advance (n := n) (next := fun _ => (.ret (.flow .normal), [])) h
        (local_initClosures code _ decls fs _ owns) fun _ _ => by
          cases n with
          | zero => exact local_outOfFuel
          | succ => exact local_pure _
  · intro v
    cases v <;> first | exact local_unknown _ | exact local_pure _

/-- Reuse the original append witness after a shared opaque prefix row.
The region law protects the whole live binding, including mutability. -/
theorem appendAfterRetained {s t : State w} {append : LinkedUnit} (write : MachineStringAppend.Write s append)
    (env : Env) (code : Nat) (decls : List (Name × DeclKind)) (funs : List OpaqueHoist)
    (free : List Name) (fs : List (String × Nat × Bool)) (id n : Nat)
    (owns : ∀ x ∈ decls.map (·.1), ∀ c, env.vars.lookup x = some c → c.region = id+1)
    (away : write.cell.region ≠ id+1)
    (done : CoreJS.inRegion id (Machine.execStmt n env (.opaque code decls funs free (.closures fs))) s = .ok f t) :
    ∀ fuel, CoreJS.inRegion append.id (Machine.execStmt fuel append.env append.stmt) t =
      if fuel < 8 then .fuel else .ok .normal {t.assign write.cell write.value with region := 0} := by
  obtain ⟨u, ran, rfl⟩ := inRegion_ok_state done
  obtain ⟨H, C, rfl, _⟩ := retainedLocal env code decls funs free fs (id+1) w n owns _ _ _ _ (Sees.refl rfl) ran
  apply write.run
  change (s.put (id+1) H C).cellAt write.cell = _
  simp only [State.cellAt_put, away, ↓reduceIte]

/-- Retained closures allocate in their owner's region without calling the host. -/
def retained? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .opaque code decls funs free (.closures fs), env) => do
    let .isTrue _ := (inferInstance : Decidable (decls.all
      (fun d => LinkedBehavior.inRegion (id+1) env d.1) = true)) | none
    let cells := opaqueCells env decls funs free
    match made : initClosures code cells env decls fs (funs.length+1) {s with region := id+1} with
    | .ok () mid =>
      return ⟨2, {mid with region := 0}, by
        intro fuel w _ d
        have hit := wi_initClosures (display := d) w code cells env decls fs (funs.length+1) {s with region := id+1}
        rw [made, transportResult] at hit
        change initClosures code cells env decls fs _ {linkState w d s with region := id+1} = _ at hit
        dsimp only [cells] at hit
        match fuel with
        | 0 => rfl
        | n+1 =>
          change CoreJS.inRegion id (Machine.execStmt (n+1) env _) _ = _
          rw [inRegion_result]
          simp only [Machine.execStmt, Machine.run, Machine.Config.stop?,
            Machine.Config.finished?, Machine.Config.pause?, Machine.step, Machine.enter, map_eq_pure_bind,
            Machine.guarded, attempt, M.bind_apply, hit]
          cases n <;> rfl⟩
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineStringAppendPlacement
end

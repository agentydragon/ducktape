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

private def row? (s : State World.probe) : (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl kind x (.func f), env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let ⟨b, _⟩ ← MachineDeclaration.lexicalFunction? s id lex env x f
    return b
  | (id, .decl .var x (.str a), env) => do
    let ⟨b, _⟩ ← MachineDeclaration.varBudget? s id env x (.str a)
    return b
  | (id, .decl kind x (.str a), env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let r ← SharedPrefix.resolve? env x (.str a)
    let ⟨b, _⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    return b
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
  | u => do
    let write ← MachineStringAppend.write? s u
    return ⟨8, {s.assign write.cell write.value with region := 0}, fun fuel w _ d =>
      write.run (linkState w d s) rfl fuel⟩

private def budget? (s : State World.probe) : (us : List LinkedUnit) → Option (MachinePrefix.PrefixBudget s us)
  | [] => some (.empty s)
  | u :: us => do
    let head ← row? s u
    return .prepend head (← budget? head.next us)

/-- Only move a closure across independent string initialization or append
rows. Replay the proposed positions and check the target syntax and scopes. -/
private def displaced? (units : List LinkedUnit) (crossed : Bool) : List Nat → Option (List LinkedUnit)
  | [] => if crossed then some units else none
  | index :: rest => do
    let cut ← ExchangeScript.position? units index
    let a := cut.left
    let b := cut.right
    let .decl _ name (.func _) := b.stmt | none
    let dest ← b.env.vars.lookup name
    guard (a.id != b.id && dest.region == b.id+1)
    let cell ← match a.stmt with
      | .decl _ x (.str _) => do
        let c ← a.env.vars.lookup x
        guard (c.region == a.id+1)
        pure c
      | .expr (.assignOp (.var x) .add (.str (.text _))) => a.env.vars.lookup x
      | _ => none
    guard (cell.region != b.id+1 && cell.region != 0)
    displaced? (cut.pre ++ b :: a :: cut.tail) (crossed || (a.stmt matches .expr _)) rest

abbrev MachineAt (s : State World.probe) (us vs : List LinkedUnit) (n : Nat) :=
  ∀ w d, Machine.runUnits n us (linkState w d s) = Machine.runUnits n vs (linkState w d s)

/-- Entire linked units must agree to reuse a row, including its environment. -/
private def identical : SyntaxMatch.MatchEq LinkedUnit
  | (i, stmt, env), (j, other, scope) => do
    let ⟨tag⟩ ← SyntaxMatch.scalarEq i j
    let ⟨code⟩ ← SyntaxMatch.stmtEq stmt other
    let ⟨same⟩ ← SyntaxMatch.scalarEq env scope
    return ⟨tag ▸ code ▸ same ▸ rfl⟩

private structure Window (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  runs : ∀ n, MachineAt s us vs n

/-- Moving a closure over a seed and its append changes a three-row window.
Check both orders at the reached state. After they join with equal budgets,
check the shared tail once; each unchanged prefix row is also checked once. -/
private def window? (s : State World.probe) : (index : Nat) → (us vs : List LinkedUnit) →
    Option (PLift (Window s us vs))
  | 0, u :: v :: w :: us, x :: y :: z :: vs => do
    guard (u.stmt matches .decl _ _ (.str _))
    guard (v.stmt matches .expr (.assignOp (.var _) .add (.str (.text _))))
    let ⟨sameTail⟩ ← SyntaxMatch.listEq identical us vs
    let left ← budget? s [u,v,w]
    let right ← budget? s [x,y,z]
    let ⟨_, placed⟩ ← MachinePrefix.compareBudgets? left right
    let tail ← budget? left.next us
    -- Keep the old final-state comparability gate even when the tail writes.
    let ⟨_⟩ ← StateMatch.probe tail.next tail.next
    return ⟨⟨by
      intro n world d
      subst vs
      change Machine.runUnits n ([u,v,w] ++ us) _ = Machine.runUnits n ([x,y,z] ++ us) _
      rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply, placed world trivial]⟩⟩
  | n+1, u :: us, v :: vs => do
    let ⟨sameHead⟩ ← identical u v
    let head ← row? s u
    let ⟨tail⟩ ← window? head.next n us vs
    return ⟨⟨by
      intro fuel world d
      subst v
      exact MachinePrefix.congrCons u (head.run fuel world trivial d) (tail.runs fuel world d)⟩⟩
  | _, _, _ => none

structure Comparison (s : State World.probe) (us vs : List LinkedUnit) : Type where
  machine (w : World) (d : Display) (fuel : Nat) :
    Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s)

private def compare? (retained : Bool) (s : State World.probe) (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (Comparison s us vs) := do
  guard ((us.any fun u => u.stmt matches .opaque ..) == retained)
  guard (us.any fun u => u.stmt matches .expr (.assignOp _ .add _))
  let script ← plan.get
  let out ← displaced? us false script
  let .ok _ := MachineExchange.checkOrdered out vs | none
  if let [first, second] := script then
    if first == second+1 then
      if let some ⟨hit⟩ := window? s second us vs then
        return ⟨fun w d n => hit.runs n w d⟩
  let left ← budget? s us
  let right ← budget? s vs
  let ⟨_, runs⟩ ← MachinePrefix.compareBudgets? left right
  return ⟨fun w => runs w trivial⟩

/-- Original unconditional startup input. -/
def check? := compare? false

/-- Compare the original rows including retained closure initializers. -/
def checkRetained? := compare? true

end EsmSplit.Approaches.Operations.MachineStringAppendPlacement
end

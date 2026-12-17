module

public import Operations.AppendExchangeMachine
public import Operations.MachineRegion
public import Operations.MachinePrefix
public import Operations.MachineSegments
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

/-- The machine supplies the actual cell write or closure allocation at each
row. Store these facts as proofs: clients can interpret the same rows without
repeating binding lookup or closure creation. -/
inductive Row (s : State World.probe) : LinkedUnit → State World.probe → Prop where
  | seed {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {a : JSString}
      (lex : kind ≠ .var) (r : SharedPrefix.ResolvedWrite env x (.str a)) {v : Val}
      (value : SharedPrefix.Source.Value s r.source v) :
      Row s (id, .decl kind x (.str a), env) {s.assign r.dest v with region := 0}
  | varSeed {id : Nat} {env : Env} {x : Name} {a : JSString} {t : State World.probe}
      (wrote : ∀ w d, inRegion id (writeVar env x (.str a) >>= fun _ => pure Flow.normal)
        (linkState w d s) = .ok .normal (linkState w d t)) :
      Row s (id, .decl .var x (.str a), env) t
  | closure {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {f : Func}
      {dest : Addr} {v : Val} {t : State World.probe} (lex : kind ≠ .var)
      (bound : env.vars.lookup x = some dest) (made : makeFunc env f f.display {s with region := id+1} = .ok v t) :
      Row s (id, .decl kind x (.func f), env) {t.assign dest v with region := 0}
  | retained {id : Nat} {env : Env} {code : Nat} {decls : List (Name × DeclKind)}
      {funs : List OpaqueHoist} {free : List Name} {fs : List (String × Nat × Bool)} {mid : State World.probe}
      (owned : ∀ x ∈ decls.map (·.1), ∀ c, env.vars.lookup x = some c → c.region = id+1)
      (made : initClosures code (opaqueCells env decls funs free) env decls fs (funs.length+1)
        {s with region := id+1} = .ok () mid) :
      Row s (id, .opaque code decls funs free (.closures fs), env) {mid with region := 0}
  | append {u cell value} (write : MachineStringAppend.Resolved s u cell value) :
      Row s u {s.assign cell value with region := 0}

inductive Trace : State World.probe → List LinkedUnit → State World.probe → Prop where
  | nil : Trace s [] s
  | cons (head : Row s u t) (tail : Trace t us last) : Trace s (u :: us) last

private def row? (s : State World.probe) : (u : LinkedUnit) →
    Option {b : MachineDeclaration.Budget s u // Row s u b.next}
  | (id, .decl kind x (.func f), env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let ⟨b, facts⟩ ← MachineDeclaration.lexicalFunction? s id lex env x f
    return ⟨b, by obtain ⟨dest, v, t, bound, made, eq⟩ := facts; rw [eq]; exact .closure lex bound made⟩
  | (id, .decl .var x (.str a), env) => do
    let ⟨b, cost⟩ ← MachineDeclaration.varBudget? s id env x (.str a)
    return ⟨b, .varSeed (by
      intro w d
      have ran := b.run 5 w trivial d
      rw [cost] at ran
      change inRegion id (Machine.execStmt (3+2) env (.decl .var x (.str a))) _ = .ok .normal _ at ran
      rw [OrderedMachine.literalTwo (v := .str a) rfl env .var x 3, SharedPrefix.finish env .var x (.str a) 0] at ran
      exact ran)⟩
  | (id, .decl kind x (.str a), env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let r ← SharedPrefix.resolve? env x (.str a)
    let ⟨b, _, facts⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    return ⟨b, by obtain ⟨v, value, eq⟩ := facts; rw [eq]; exact .seed lex r value⟩
  | (id, .opaque code decls funs free (.closures fs), env) => do
    let .isTrue localNames := (inferInstance : Decidable (decls.all
      (fun d => LinkedBehavior.inRegion (id+1) env d.1) = true)) | none
    let cells := opaqueCells env decls funs free
    match made : initClosures code cells env decls fs (funs.length+1) {s with region := id+1} with
    | .ok () mid =>
      return ⟨⟨2, {mid with region := 0}, by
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
          cases n <;> rfl⟩, .retained (by
          intro x member c found
          obtain ⟨decl, belongs, rfl⟩ := List.mem_map.mp member
          exact inRegion_owns (List.all_eq_true.mp localNames decl belongs) found) made⟩
    | _ => none
  | u => do
    let write ← MachineStringAppend.write? s u
    return ⟨⟨8, {s.assign write.cell write.value with region := 0}, fun fuel w _ d =>
      write.run (linkState w d s) rfl fuel⟩, .append write.resolved⟩

private def trace? (s : State World.probe) : (us : List LinkedUnit) →
    Option {b : MachinePrefix.PrefixBudget s us // Trace s us b.next}
  | [] => some ⟨MachinePrefix.PrefixBudget.empty s, .nil⟩
  | u :: us => do
    let ⟨head, row⟩ ← row? s u
    let ⟨tail, trace⟩ ← trace? head.next us
    return ⟨MachinePrefix.PrefixBudget.prepend head tail, .cons row trace⟩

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

@[expose] def rowDepth (u : LinkedUnit) : Nat :=
  if u.stmt matches .expr _ then 3 else if u.stmt matches .opaque .. then 1 else 2

@[expose] def depth : List LinkedUnit → Nat
  | [] => 0
  | u :: us => max (rowDepth u) (depth us)

abbrev MachineAt (s : State World.probe) (us vs : List LinkedUnit) (n : Nat) :=
  ∀ w d, Machine.runUnits n us (linkState w d s) = Machine.runUnits n vs (linkState w d s)

private theorem Trace.append (before : Trace s us mid) (after : Trace mid tail last) :
    Trace s (us ++ tail) last := by
  induction before with
  | nil => exact after
  | cons head _ ih => exact .cons head (ih after)

/-- Entire linked units must agree to reuse a row, including its environment. -/
private def identical : SyntaxMatch.MatchEq LinkedUnit
  | (i, stmt, env), (j, other, scope) => do
    let ⟨tag⟩ ← SyntaxMatch.scalarEq i j
    let ⟨code⟩ ← SyntaxMatch.stmtEq stmt other
    let ⟨same⟩ ← SyntaxMatch.scalarEq env scope
    return ⟨tag ▸ code ▸ same ▸ rfl⟩

private structure Window (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ next, Trace s us next ∧ Trace s vs next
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
    let ⟨left, before⟩ ← trace? s [u,v,w]
    let ⟨right, after⟩ ← trace? s [x,y,z]
    let ⟨same, placed⟩ ← MachinePrefix.compareBudgets? left right
    let ⟨tail, rest⟩ ← trace? left.next us
    -- Keep the old final-state comparability gate even when the tail writes.
    let ⟨_⟩ ← StateMatch.probe tail.next tail.next
    return ⟨⟨⟨tail.next, before.append rest, after.append (same ▸ sameTail ▸ rest)⟩, by
      intro n world d
      subst vs
      change Machine.runUnits n ([u,v,w] ++ us) _ = Machine.runUnits n ([x,y,z] ++ us) _
      rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply, placed]⟩⟩
  | n+1, u :: us, v :: vs => do
    let ⟨sameHead⟩ ← identical u v
    let ⟨head, row⟩ ← row? s u
    let ⟨tail⟩ ← window? head.next n us vs
    return ⟨⟨by subst v; obtain ⟨next, a, b⟩ := tail.rows; exact ⟨next, .cons row a, .cons row b⟩, by
      intro fuel world d
      subst v
      rw [MachinePrefix.runCons u us (head.run fuel world trivial d),
        MachinePrefix.runCons u vs (head.run fuel world trivial d), tail.runs]⟩⟩
  | _, _, _ => none

/-- The choice made by the production checker carries the machine proof it
actually uses. A single cut only needs the two short bounds from the rows. -/
inductive MachineProof (s : State World.probe) (us vs : List LinkedUnit) : Type where
  | cut (short : ∀ n, n < 2 → MachineAt s us vs n) (placed : ∀ n, MachineAt s us vs (n+2))
  | window (runs : ∀ n, MachineAt s us vs n)
  | rows (runs : ∀ n, MachineAt s us vs n)

structure Comparison (s : State World.probe) (us vs : List LinkedUnit) where
  rows : ∃ next, Trace s us next ∧ Trace s vs next
  sameDepth : depth us = depth vs
  proof : MachineProof s us vs

theorem Comparison.machine {s us vs} (c : Comparison s us vs) (w d n) :
    Machine.runUnits n us (linkState w d s) = Machine.runUnits n vs (linkState w d s) := by
  cases c.proof with
  | window runs | rows runs => exact runs n w d
  | cut short placed =>
    match n with
    | 0 => exact short 0 (by decide) w d
    | 1 => exact short 1 (by decide) w d
    | k+2 => exact placed k w d

private def compare? (retained : Bool) (s : State World.probe) (us vs : List LinkedUnit) (plan : Thunk (Option (List Nat))) :
    Option (Comparison s us vs) := do
  guard ((us.any fun u => u.stmt matches .opaque ..) == retained)
  guard (us.any fun u => u.stmt matches .expr (.assignOp _ .add _))
  let script ← plan.get
  let out ← displaced? us false script
  let .ok _ := MachineExchange.checkOrdered out vs | none
  let .isTrue cost := (inferInstance : Decidable (depth us = depth vs)) | none
  if let [first, second] := script then
    if first == second+1 then
      if let some ⟨hit⟩ := window? s second us vs then
        return ⟨hit.rows, cost, .window hit.runs⟩
  let ⟨left, before⟩ ← trace? s us
  let ⟨right, after⟩ ← trace? s vs
  let ⟨same, runs⟩ ← MachinePrefix.compareBudgets? left right
  let rows := And.intro before (same.symm ▸ after)
  if let [index] := script then
    if let some ⟨placed⟩ := AppendExchangeMachine.checkAt? s us vs index then
      if low : 2 ≤ left.threshold ∧ 2 ≤ right.threshold then
        return ⟨⟨left.next, rows⟩, cost, .cut (fun n hn w d => by
          rw [left.run, right.run, ite_eq_left (Nat.lt_of_lt_of_le hn low.1),
            ite_eq_left (Nat.lt_of_lt_of_le hn low.2)]) (fun n w d => placed w d n)⟩
  return ⟨⟨left.next, rows⟩, cost, .rows (fun n w d => runs w d n)⟩

/-- Original unconditional startup input. -/
def check? := compare? false

/-- The retained-prefix comparison supplies audit evidence for a bounded
script. Its machine equality must not replace that public startup route. -/
def checkRetained? := compare? true

end EsmSplit.Approaches.Operations.MachineStringAppendPlacement
end

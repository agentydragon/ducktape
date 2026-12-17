module

public import Operations.SharedPrefix

public section

namespace EsmSplit.Approaches.Operations.MachineDeclaration

open CoreJS CoreJS.LinkedBehavior

/-- Fuel is the absolute machine bound, including the final return. -/
structure BudgetFor (worlds : World → Prop) (s : State World.probe) (u : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, worlds w → ∀ d, CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
    if fuel < threshold then .fuel else .ok .normal (linkState w d next)

abbrev Budget := BudgetFor (fun _ => True)

/-- Keep the realized write as proof data, so an ordinary scalar budget
does not allocate a second description of the row. -/
def lexicalBudget? (s : State World.probe) (id : Nat) {env : Env} {kind : DeclKind}
    {x : Name} {e : Expr} (lexical : kind ≠ .var) (r : SharedPrefix.ResolvedWrite env x e) :
    Option {b : Budget s (id, .decl kind x e, env) //
      (s.cellAt r.dest).isSome = true ∧
      ∃ v, SharedPrefix.Source.Value s r.source v ∧ b.next = {s.assign r.dest v with region := 0}} := do
  let .isTrue present := (inferInstance : Decidable ((s.cellAt r.dest).isSome = true)) | none
  let ⟨next, value, step⟩ ← SharedPrefix.lexicalValue? s id lexical r
  return ⟨⟨4, next, by
    intro fuel w _ d
    match fuel with
    | 0 | 1 => rfl
    | n + 2 =>
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, show n+2 < 4 ↔ n < 2 by omega]
      exact step w d n⟩, present, value⟩

/-- Both a discarded scalar and a lexical declaration enter the expression,
produce the value, resume the statement frame and return. -/
def scalar? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl kind x e, env) => do
    let .isTrue lexical := (inferInstance : Decidable (kind ≠ .var)) | none
    let resolved ← SharedPrefix.resolve? env x e
    let ⟨budget, _⟩ ← lexicalBudget? s id lexical resolved
    return budget
  | (id, .expr e, env) => do
    let some value := e.literalValue?.attach | none
    return ⟨4, {s with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 => rfl
      | n + 2 =>
        have step : (Machine.execStmt (n+2) env (.expr e) : M w Flow) =
            (Machine.run n (.ret (.val value.val), [.exprStmt]) >>= Machine.Ret.flow?) :=
          congrArg (fun action : M w Machine.Ret => action >>= Machine.Ret.flow?)
            (OrderedMachine.literalStep value.property env [.exprStmt] n)
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, step]
        match n with
        | 0 | 1 | _ + 2 => rfl⟩
  | _ => none

open CoreJS.Machine

/-- Function creation produces its value in the expression tick. Keep
the full allocated state for the subsequent write to the live binding. -/
private theorem functionTwo {w : World} {s t : State w} {env : Env} {f : Func} {v : Val}
    (made : makeFunc env f f.display s = .ok v t) (kind : DeclKind) (x : Name) (n : Nat) :
    Machine.execStmt (n+2) env (.decl kind x (.func f)) s =
      (Machine.run n (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) t := by
  change ((Next.over [.declStmt env kind x] <$> guarded (do
    give (.val (← makeFunc env f)))) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- Capture the environment without reading the values of the free
variables. Check the actual destination after creating the function. -/
def varFunction? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl .var x (.func f), env) => do
    let some dest := (env.vars.lookup x).attach | none
    match made : makeFunc env f f.display {s with region := id+1} with
    | .ok v t =>
      match cell : t.cellAt dest.val with
      | some ⟨some old, true⟩ =>
        return ⟨4, {t.assign dest.val v with region := 0}, by
          intro fuel w _ d
          match fuel with
          | 0 | 1 => rfl
          | n + 2 =>
            have live : (linkState w d t).cellAt dest.val = some ⟨some old, true⟩ := by
              simpa [linkState, State.cellAt] using cell
            simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
              show n + 2 < 4 ↔ n < 2 by omega]
            exact SharedPrefix.varWrite (s := linkState w d s) (id := id)
              dest.property live n (functionTwo (makeFunc_from_probe made w d) .var x n)⟩
      | _ => none
    | _ => none
  | _ => none

/-- A lexical initializer publishes the function in the declaration's
uninitialized cell. Captured cells may themselves still be uninitialized. -/
def function? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl kind x (.func f), env) => do
    if lexical : kind ≠ .var then
      let some dest := (env.vars.lookup x).attach | none
      let some ⟨none, _⟩ := s.cellAt dest.val | none
      match made : makeFunc env f f.display {s with region := id+1} with
      | .ok v t =>
        return ⟨4, {t.assign dest.val v with region := 0}, by
          intro fuel w _ d
          match fuel with
          | 0 | 1 => rfl
          | n + 2 =>
            simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
              show n + 2 < 4 ↔ n < 2 by omega]
            exact SharedPrefix.lexicalWrite (s := linkState w d s) (id := id)
              lexical dest.property n (functionTwo (makeFunc_from_probe made w d) kind x n)⟩
      | _ => none
    else
      varFunction? s (id, .decl kind x (.func f), env)
  | _ => none

/-- A literal `var` initializer updates its existing mutable binding. Unlike
the exchange rule, this budget is for every fuel bound so it can compose with
the ordinary paired schedule checker. -/
def varLiteral? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl .var x e, env) => do
    let some dest := (env.vars.lookup x).attach | none
    let some value := e.literalValue?.attach | none
    match cell : s.cellAt dest.val with
    | some ⟨some old, true⟩ =>
      let next := {s.assign dest.val value.val with region := 0}
      return ⟨4, next, by
        intro fuel w _ d
        match fuel with
        | 0 | 1 => rfl
        | n + 2 =>
          have live : (linkState w d s).cellAt dest.val = some ⟨some old, true⟩ := by
            simpa [linkState, State.cellAt] using cell
          simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
            show n + 2 < 4 ↔ n < 2 by omega]
          have same : linkState w d next =
              {(linkState w d s).assign dest.val value.val with region := 0} := by
            rfl
          rw [same]
          exact SharedPrefix.varLiteral dest.property live value.property n⟩
    | _ => none
  | _ => none

/-- ObjectLiteral Evaluation allocates before evaluating the properties.
Even an empty list returns through objectDone before the binding frame. -/
private theorem emptyRun {w : World} {s t : State w} {env : Env} {x : Name} {a dest : Addr}
    (bound : env.vars.lookup x = some dest)
    (made : alloc { proto := some objectProto, props := [] } s = .ok a t) (n : Nat) :
    Machine.execStmt (n+2) env (.decl .const x (.obj [])) s =
      if n < 4 then .fuel else .ok .normal (t.assign dest (.obj a)) := by
  let enter : M w Next := do
    let addr ← alloc { proto := some objectProto, props := [] }
    pure (.props env addr [], [.objectDone addr])
  change ((Next.over [.declStmt env .const x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [enter, map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  match n with
  | 0 | 1 | 2 => rfl
  | k + 3 =>
    change ((Next.over [] <$> guarded (do
        initVar env x (.obj a)
        give (.flow .normal))) >>= Machine.run k >>= Ret.flow?) t = _
    simp only [initVar, bound]
    cases k <;> rfl

/-- A regexp literal allocates directly, without a global RegExp lookup.
The remaining two ticks initialize the binding and return. -/
private theorem regexpRun {w : World} {s t : State w} {env : Env} {x : Name} {a dest : Addr}
    (data : RegExpData) (bound : env.vars.lookup x = some dest)
    (made : alloc (regexpObject data) s = .ok a t) (n : Nat) :
    Machine.execStmt (n+2) env (.decl .const x (.regexp data)) s =
      if n < 2 then .fuel else .ok .normal (t.assign dest (.obj a)) := by
  let enter : M w Next := do
    give (.val (.obj (← alloc (regexpObject data))))
  change ((Next.over [.declStmt env .const x] <$> guarded enter) >>= Machine.run n >>= Ret.flow?) s = _
  simp only [enter, map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  cases n with
  | zero => rfl
  | succ k =>
    change ((Next.over [] <$> guarded (do
        initVar env x (.obj a)
        give (.flow .normal))) >>= Machine.run k >>= Ret.flow?) t = _
    simp only [initVar, bound]
    cases k <;> rfl

/-- Allocate in the declaration's region. A missing region stops the machine
on the second tick, so only a successful allocation supplies a budget.
The expression determines the cost after those first two ticks. -/
def allocation? (s : State World.probe) (id : Nat) (env : Env) (x : Name) (e : Expr)
    (o : Obj) (cost : Nat)
    (run : ∀ {w : World} {s t : State w} {a dest : Addr}, env.vars.lookup x = some dest →
      alloc o s = .ok a t → ∀ n, Machine.execStmt (n+2) env (.decl .const x e) s =
        if n < cost then .fuel else .ok .normal (t.assign dest (.obj a))) :
    Option (Budget s (id, .decl .const x e, env)) := do
  let some dest := (env.vars.lookup x).attach | none
  guard (s.cellAt dest.val).isSome
  match made : alloc o {s with region := id+1} with
  | .ok a t =>
    return ⟨cost+2, {t.assign dest.val (.obj a) with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 => rw [if_pos (by omega)] <;> rfl
      | n + 2 =>
        have linked : alloc o {linkState w d s with region := id+1} = .ok a (linkState w d t) := by
          simp only [alloc, linkState] at made ⊢
          cases found : s.heap[id+1]? <;> rw [found] at made <;> cases made
          rfl
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion,
          modifyState, M.bind_apply, run dest.property linked n, show n+2 < cost+2 ↔ n < cost by omega]
        by_cases low : n < cost <;> simp only [low, ↓reduceIte] <;> rfl⟩
  | _ => none

def literalObject? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl .const x (.obj []), env) =>
    allocation? s id env x (.obj []) { proto := some objectProto, props := [] } 4 emptyRun
  | (id, .decl .const x (.regexp data), env) =>
    allocation? s id env x (.regexp data) (regexpObject data) 2 (regexpRun data)
  | _ => none

end EsmSplit.Approaches.Operations.MachineDeclaration

end

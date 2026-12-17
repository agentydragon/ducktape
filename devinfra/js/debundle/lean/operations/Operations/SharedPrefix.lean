module

public import Operations.MachineInitializer
public import Operations.OrderedExecution
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.LinkWorld

public section

namespace EsmSplit.Approaches.Operations.SharedPrefix

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

/-- Finish the lexical declaration in the state left by its initializer. -/
theorem lexicalWrite {s t : State w} {id : Nat} {env : Env} {kind : DeclKind} {x : Name}
    {e : Expr} {v : Val} {dest : Addr} (lex : kind ≠ .var)
    (bound : env.vars.lookup x = some dest) (n : Nat)
    (value : Machine.execStmt (n+2) env (.decl kind x e) {s with region := id+1} =
      (Machine.run n (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) t) :
    inRegion id (Machine.execStmt (n+2) env (.decl kind x e)) s =
      if n < 2 then .fuel else .ok .normal {t.assign dest v with region := 0} := by
  simp only [CoreJS.inRegion, modifyState, M.bind_apply] at value ⊢
  rw [value]
  match n with
  | 0 => rfl
  | k+1 =>
    have step : (Machine.run (k+1) (.ret (.val v), [.declStmt env kind x]) : M w Ret) =
        ((Next.over [] <$> guarded (do initVar env x v; give (.flow .normal))) >>= Machine.run k) := by
      cases kind with
      | var => contradiction
      | let_ | «const» => rfl
    rw [step]
    simp only [initVar, bound]
    cases k <;> rfl

/-- Entering the declaration and producing its value cost two ticks.
A lexical write to a known cell needs two more, including the return. -/
theorem lexical {s : State w} {id : Nat} {env : Env} {kind : DeclKind} {x : Name}
    {e : Expr} {v : Val} {dest : Addr} (lex : kind ≠ .var)
    (bound : env.vars.lookup x = some dest) (n : Nat)
    (value : Machine.execStmt (n+2) env (.decl kind x e) {s with region := id+1} =
      (Machine.run n (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) {s with region := id+1}) :
    inRegion id (Machine.execStmt (n+2) env (.decl kind x e)) s =
      if n < 2 then .fuel else .ok .normal {s.assign dest v with region := 0} := by
  exact lexicalWrite (t := {s with region := id+1}) lex bound n value

/-- A primitive literal reads no cells, so the declaration law holds
even in an arbitrary state reached after suspension. -/
theorem literalWrite {s : State w} {id : Nat} {env : Env} {kind : DeclKind} {x : Name}
    {e : Expr} {v : Val} {dest : Addr} (lex : kind ≠ .var)
    (bound : env.vars.lookup x = some dest) (lit : e.literalValue? = some v) (n : Nat) :
    inRegion id (Machine.execStmt (n+2) env (.decl kind x e)) s =
      if n < 2 then .fuel else .ok .normal {s.assign dest v with region := 0} :=
  lexical lex bound n (congrFun (OrderedMachine.literalTwo lit env kind x n) _)

/-- At the minimum exchange budget we also record exact exhaustion,
since the family checker must compare the two prefixes below eight. -/
@[expose] def Step (s : State World.probe) (n id : Nat) (env : Env) (stmt : Stmt)
    (next : State World.probe) : Prop :=
  ∀ w d k, n+6 ≤ k ∨ n = 0 →
    inRegion id (Machine.execStmt (k+2) env stmt) (linkState w d s) =
      if k < 2 then .fuel else .ok .normal (linkState w d next)

/-- Resolution records the cell a lexical read depends on. Its value
can change before this declaration runs. -/
inductive Source (env : Env) : Expr → Type where
  | literal {e : Expr} (value : Val) (hit : e.literalValue? = some value) : Source env e
  | alias (name : Name) (addr : Addr) (linked : env.vars.lookup name = some addr) : Source env (.var name)

@[expose] def Source.reads {env : Env} {e : Expr} : Source env e → List Addr
  | .literal .. => []
  | .alias _ addr _ => [addr]

/-- The value of a resolved source in the state reached by this row.
A linked address alone says nothing about its initialization. -/
@[expose] def Source.Value {w : World} {env : Env} {e : Expr}
    (s : State w) (source : Source env e) (v : Val) : Prop :=
  match source with
  | .literal value _ => value = v
  | .alias _ addr _ => ∃ mutable, s.cellAt addr = some ⟨some v, mutable⟩

structure ResolvedWrite (env : Env) (x : Name) (e : Expr) where
  dest : Addr
  bound : env.vars.lookup x = some dest
  source : Source env e

def resolve? (env : Env) (x : Name) (e : Expr) : Option (ResolvedWrite env x e) := do
  let some dest := (env.vars.lookup x).attach | none
  let source ← resolveSource? env e
  return ⟨dest.val, dest.property, source⟩
where
  resolveSource? (scope : Env) : (rhs : Expr) → Option (Source scope rhs)
    | .var name => do
      let some addr := (scope.vars.lookup name).attach | none
      return .alias name addr.val addr.property
    | rhs => do
      let some v := rhs.literalValue?.attach | none
      return .literal v.val v.property

/-- Finish a var initializer in the state that produced its value.
Function creation can allocate before reaching this write. -/
theorem varWrite {s t : State w} {id : Nat} {env : Env} {x : Name} {e : Expr}
    {v : Val} {dest : Addr} {old : Val} (bound : env.vars.lookup x = some dest)
    (live : t.cellAt dest = some ⟨some old, true⟩) (n : Nat)
    (value : Machine.execStmt (n+2) env (.decl .var x e) {s with region := id+1} =
      (Machine.run n (.ret (.val v), [.declStmt env .var x]) >>= Ret.flow?) t) :
    inRegion id (Machine.execStmt (n+2) env (.decl .var x e)) s =
      if n < 2 then .fuel else .ok .normal {t.assign dest v with region := 0} := by
  simp only [CoreJS.inRegion, modifyState, M.bind_apply] at value ⊢
  rw [value]
  match n with
  | 0 => rfl
  | k+1 =>
    have step : (Machine.run (k+1) (.ret (.val v), [.declStmt env .var x]) : M w Ret) =
        ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>= Machine.run k) := by rfl
    rw [step]
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply,
      writeLive bound live v]
    cases k <;> rfl

/-- A literal `var` initializer writes an existing mutable binding. This is
the machine step used when a shared prefix seeds a later lexical read. -/
theorem varLiteral {s : State w} {id : Nat} {env : Env} {x : Name} {e : Expr}
    {v : Val} {dest : Addr} {old : Val} (bound : env.vars.lookup x = some dest)
    (live : s.cellAt dest = some ⟨some old, true⟩)
    (literal : e.literalValue? = some v) (n : Nat) :
    inRegion id (Machine.execStmt (n+2) env (.decl .var x e)) s =
      if n < 2 then .fuel else .ok .normal {s.assign dest v with region := 0} := by
  have value := congrFun (OrderedMachine.literalTwo literal env .var x n) {s with region := id+1}
  exact varWrite bound (t := {s with region := id+1}) live n value

/-- A literal or a live lexical read leaves the same value on the declaration
frame after two ticks. Read the cell in the state reached by earlier rows. -/
def lexicalValue? (s : State World.probe) (id : Nat) {env : Env} {kind : DeclKind}
    {x : Name} {e : Expr} (lex : kind ≠ .var) (resolved : ResolvedWrite env x e) :
    Option {next : State World.probe //
      (∃ v, Source.Value s resolved.source v ∧ next = {s.assign resolved.dest v with region := 0}) ∧
      ∀ w d k, inRegion id (Machine.execStmt (k+2) env (.decl kind x e)) (linkState w d s) =
        if k < 2 then .fuel else .ok .normal (linkState w d next)} :=
  match e, resolved with
  | _, ⟨dest, bound, .literal v lit⟩ =>
    some ⟨{s.assign dest v with region := 0}, ⟨v, rfl, rfl⟩, fun w d k =>
      literalWrite (s := linkState w d s) (id := id) lex bound lit k⟩
  | .var f, ⟨dest, bound, .alias _ src linked⟩ =>
    match cell : s.cellAt src with
    | some ⟨some v, mutable⟩ =>
      some ⟨{s.assign dest v with region := 0}, ⟨v, ⟨mutable, cell⟩, rfl⟩, by
        intro w d k
        let localState := {linkState w d s with region := id + 1}
        have live : readVar env f localState = .ok v localState := by
          have stored : localState.cellAt src = some ⟨some v, mutable⟩ := cell
          simp only [readVar, linked, M.bind_apply, getState, stored]
          rfl
        refine lexical (s := linkState w d s) (id := id) (kind := kind) (e := .var f)
          (v := v) lex bound k ?_
        let stack := [Frame.declStmt env kind x]
        change ((Next.over stack <$> guarded (do give (.val (← readVar env f)))) >>=
          Machine.run k >>= Ret.flow?) localState = _
        simp only [M.bind_apply, value_ok live] <;> rfl⟩
    | _ => none

def step? (s : State World.probe) (n id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // Step s n id env (.decl .const x e) next} := do
  match he : e with
  | .call (.var f) [] =>
    match bound : env.vars.lookup x with
    | none => none
    | some dest =>
      let write := fun v => {s.assign dest v with region := 0}
      match linked : env.vars.lookup f with
      | some src =>
        match cell : s.cellAt src with
        | some ⟨some (.obj a), _⟩ =>
          match found : s.objAt a with
          | some o =>
            match plain : o.proxy, code : o.code with
            | none, some (.closure (.mk _ .normal _ [] [.ret (.num value)] _) _ []) =>
              if enough : 8 ≤ n then
                return ⟨write (.num value), by
                  intro w d k h
                  have ge : 14 ≤ k := by omega
                  rw [he, ite_eq_right (show ¬ k < 2 by omega)]
                  let localState := {linkState w d s with region := id + 1}
                  have call := constantInitializer (s := localState) linked cell found plain code x (k-14)
                  rw [show k-14+16 = k+2 by omega] at call
                  unfold CoreJS.inRegion
                  simp only [M.bind_apply, modifyState]
                  rw [call]
                  simp only [initVar, bound]
                  rfl⟩
              else none
            | _, _ => none
          | _ => none
        | _ => none
      | _ => none
  | _ => do
    let resolved ← resolve? env x e
    let ⟨next, _, run⟩ ← lexicalValue? s id (kind := .const) (by decide) resolved
    return ⟨next, fun w d k _ => run w d k⟩

/-- A literal `var` can seed later lexical reads only from a live mutable cell. -/
def varStep? (s : State World.probe) (n id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // Step s n id env (.decl .var x e) next} := do
  let some dest := (env.vars.lookup x).attach | none
  let some value := e.literalValue?.attach | none
  match cell : s.cellAt dest.val with
  | some ⟨some old, true⟩ =>
    let next := {s.assign dest.val value.val with region := 0}
    return ⟨next, by
      intro w d k _
      have live : (linkState w d s).cellAt dest.val = some ⟨some old, true⟩ := by
        simpa [linkState, State.cellAt] using cell
      have run := varLiteral (s := linkState w d s) (id := id) dest.property live value.property k
      rw [run]
      by_cases short : k < 2
      · simp [short]
      · simp [short, next, linkState, State.assign]
    ⟩
  | _ => none

end EsmSplit.Approaches.Operations.SharedPrefix

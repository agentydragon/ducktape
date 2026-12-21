module

public import Operations.Machine.Initializer
public import Operations.Machine.Projection
public import Operations.Ordered.Execution
public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Modules.LinkWorld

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

abbrev IndexFor (env : Env) := {i : ScopeIndex // i.vars = env.vars}

/-- The direct and indexed paths produce the same lexical binding witness. -/
def binding? (env : Env) (index : Option (IndexFor env)) (name : Name) :
    Option {addr // env.vars.lookup name = some addr} := do
  let some ⟨i, vars⟩ := index | return ← (env.vars.lookup name).attach
  let addr ← (i.map[name]?).attach
  return ⟨addr.val, by rw [← vars, ← i.exact]; exact addr.property⟩

def resolveSource? (scope : Env) (rhs : Expr) (index : Option (IndexFor scope) := none) :
    Option (Source scope rhs) :=
  match rhs with
  | .var name => do
    let addr ← binding? scope index name
    return .alias name addr.val addr.property
  | e => do
    let some v := e.literalValue?.attach | none
    return .literal v.val v.property

def resolve? (env : Env) (x : Name) (e : Expr) (index : Option (IndexFor env) := none) :
    Option (ResolvedWrite env x e) := do
  let dest ← binding? env index x
  let source ← resolveSource? env e index
  return ⟨dest.val, dest.property, source⟩

/-- Look up a source only after the preceding rows have run. A live
binding with value undefined is distinct from an uninitialized cell. -/
def Source.value? {env : Env} {e : Expr} (s : State World.probe) :
    (source : Source env e) → Option {v // source.Value s v}
  | .literal v _ => some ⟨v, rfl⟩
  | .alias _ src _ =>
    match cell : s.cellAt src with
    | some ⟨some v, mutable⟩ => some ⟨v, mutable, cell⟩
    | _ => none

/-- The source returns its value to any frame in the current allocation region. -/
theorem Source.run {env : Env} {e : Expr} {s : State World.probe} {v : Val}
    (source : Source env e) (value : source.Value s v) (w : World) (d : Display) (id : Nat) :
    MachineProjection.Reads {linkState w d s with region := id+1} env e 1 v := by
  cases source with
  | literal a hit =>
    change a = v at value
    subst a
    exact MachineProjection.Reads.literal hit
  | alias name src linked =>
    change ∃ mutable, s.cellAt src = some ⟨some v, mutable⟩ at value
    obtain ⟨mutable, cell⟩ := value
    apply MachineProjection.Reads.named
    have stored : ({linkState w d s with region := id+1} : State w).cellAt src =
        some ⟨some v, mutable⟩ := cell
    simp only [readVar, linked, M.bind_apply, getState, stored]
    rfl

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

theorem Source.declaration {env : Env} {e : Expr} {s : State World.probe} {v : Val}
    (source : Source env e) (value : source.Value s v) (w : World) (d : Display) (id : Nat)
    (kind : DeclKind) (x : Name) (n : Nat) :
    Machine.execStmt (n+2) env (.decl kind x e) {linkState w d s with region := id+1} =
      (Machine.run n (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?)
        {linkState w d s with region := id+1} := by
  let t := {linkState w d s with region := id+1}
  change (Machine.run (n+1) (.expr env e, [.declStmt env kind x]) >>= Ret.flow?) t = _
  rw [M.bind_apply, source.run value w d id, ← M.bind_apply]

/-- A literal or a live lexical read leaves the same value on the declaration
frame after two ticks. Read the cell in the state reached by earlier rows. -/
def lexicalValue? (s : State World.probe) (id : Nat) {env : Env} {kind : DeclKind}
    {x : Name} {e : Expr} (lex : kind ≠ .var) (resolved : ResolvedWrite env x e) :
    Option {next : State World.probe //
      (∃ v, Source.Value s resolved.source v ∧ next = {s.assign resolved.dest v with region := 0}) ∧
      ∀ w d k, inRegion id (Machine.execStmt (k+2) env (.decl kind x e)) (linkState w d s) =
        if k < 2 then .fuel else .ok .normal (linkState w d next)} := do
    let ⟨v, hv⟩ ← resolved.source.value? s
    return ⟨{s.assign resolved.dest v with region := 0}, ⟨v, hv, rfl⟩, by
      intro w d k
      refine lexical (s := linkState w d s) (id := id) (v := v) lex resolved.bound k ?_
      exact resolved.source.declaration hv w d id kind x k⟩

/-- Resolve the return expression in the scope actually entered by the closure. -/
structure Callee (s : State u) (env : Env) (f : Name) extends SharedPrefix.ReturnCallee s env f where
  summary : MachineProjection.Intrinsic [] s {closed with this := .undef} body
  primitive : ∀ a, summary.value ≠ .obj a

def callee? (s : State u) (env : Env) (f : Name) : Option (Callee s env f) := do
  let c ← SharedPrefix.returnCallee? s env f
  let summary ← MachineProjection.intrinsic? [] s {c.closed with this := .undef} c.body
  if h : (summary.value matches .obj _) = false then
    return ⟨c, summary, fun a eq => by rw [eq] at h; contradiction⟩
  else none

/-- Replay this call in any store that preserves the closure and all reached cells. -/
theorem Callee.step {ready : State u} {env f} (c : Callee ready env f) {s : State w}
    {dest x} (target : env.vars.lookup x = some dest) (id fuel : Nat)
    (same : MachineProjection.Preserves ready (c.src :: c.summary.cells) s) (obj : s.objAt c.fn = some c.obj) :
    inRegion id (Machine.execStmt fuel env (.decl .const x (.call (.var f) []))) s =
      if fuel < c.summary.cost+12 then .fuel else .ok .normal {s.assign dest c.summary.value with region := 0} := by
  let active := {s with region := id+1}
  have read := c.summary.derivation.read (s := active) (by simp [StableIntrinsic.Worlds])
    (fun a mem => same a (List.mem_cons_of_mem _ mem))
  have run := callBudget (s := active) (cost := c.summary.cost+6) (by omega)
    c.linked ((same _ List.mem_cons_self).trans c.cell) .empty
    (returnCall obj c.plain c.code c.argsFree c.targetFree read) x fuel
  dsimp only [active] at run
  simp only [CoreJS.inRegion, modifyState, M.bind_apply, run, initVar, target]
  by_cases low : fuel < c.summary.cost+12 <;> simp only [low, ↓reduceIte] <;> rfl

def step? (s : State World.probe) (n id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // Step s n id env (.decl .const x e) next} := do
  match he : e with
  | .call (.var f) [] =>
    do
      let c ← callee? s env f
      let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
      guard (8 ≤ n)
      if enough : c.summary.cost+12 ≤ n+8 then
        return ⟨{s.assign dest c.summary.value with region := 0}, by
          intro w d k h
          rw [he, c.step (s := linkState w d s) bound id (k+2) (fun _ _ => rfl) c.found,
            ite_eq_right (by omega), ite_eq_right (by omega)]
          rfl⟩
      else none
  | _ => do
    let resolved ← resolve? env x e
    let ⟨next, _, run⟩ ← lexicalValue? s id (kind := .const) (by decide) resolved
    return ⟨next, fun w d k _ => run w d k⟩

/-- A var initializer reads its source before updating the live mutable
destination, even when both names refer to the same cell. -/
def varValue? (s : State World.probe) (id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // ∀ w d k, inRegion id (Machine.execStmt (k+2) env (.decl .var x e))
      (linkState w d s) = if k < 2 then .fuel else .ok .normal (linkState w d next)} := do
  let r ← resolve? env x e
  let ⟨v, hv⟩ ← r.source.value? s
  match cell : s.cellAt r.dest with
  | some ⟨some old, true⟩ =>
    return ⟨{s.assign r.dest v with region := 0}, by
      intro w d k
      let t := {linkState w d s with region := id+1}
      have live : t.cellAt r.dest = some ⟨some old, true⟩ := cell
      exact varWrite (s := linkState w d s) (t := t) (id := id) r.bound live k
        (r.source.declaration hv w d id .var x k)⟩
  | _ => none

def varStep? (s : State World.probe) (n id : Nat) (env : Env) (x : Name) (e : Expr) :
    Option {next // Step s n id env (.decl .var x e) next} := do
  let ⟨next, run⟩ ← varValue? s id env x e
  return ⟨next, fun w d k _ => run w d k⟩

/-- Both declarations hand the next row a reached state at the same
budget. The const rule alone admits a bounded constant call. -/
def exchangeStep? (s : State World.probe) (n id : Nat) (env : Env) :
    (stmt : Stmt) → Option {next // Step s n id env stmt next}
  | .decl .const x e => step? s n id env x e
  | .decl .var x e => varStep? s n id env x e
  | _ => none

end EsmSplit.Approaches.Operations.SharedPrefix

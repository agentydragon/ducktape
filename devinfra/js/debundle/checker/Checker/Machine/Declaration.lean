module

public import Checker.Machine.Projection
public import Checker.Machine.StringAppend
public import Checker.SharedPrefix
import EsmSplit.CoreJS.Machine.ReadEval

public section

namespace Debundle.Checker.MachineDeclaration

open CoreJS CoreJS.LinkedBehavior

/-- Fuel is the absolute machine bound, including the final return. -/
structure BudgetFor (worlds : World → Prop) (s : State World.probe) (u : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, worlds w → ∀ d, CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
    if fuel < threshold then .fuel else .ok .normal (linkState w d next)

abbrev Budget := BudgetFor (fun _ => True)

/-- One reached binding update, reusable at any display and world.
A lexical initialization need not read its destination. PutValue on a
var does: preserve that permission when replaying at another state. -/
structure Update (s : State u) (row : LinkedUnit) where
  cell : Addr
  value : Val
  reads : List Addr
  observes : Addr → Prop
  callee : Option Addr
  threshold : Nat
  replay : ∀ {w} (t : State w), CellsAgree (· ∈ reads) t s →
    (∀ a, observes a → t.objAt a = s.objAt a) → ∀ fuel,
      inRegion row.id (Machine.execStmt fuel row.env row.stmt) t =
        if fuel < threshold then .fuel else .ok .normal {t.assign cell value with region := 0}

def Update.budget {s : State World.probe} {row} (x : Update s row) : Budget s row :=
  ⟨x.threshold, {s.assign x.cell x.value with region := 0}, fun fuel w _ d =>
    x.replay (linkState w d s) (fun _ _ => rfl) (fun _ _ => rfl) fuel⟩

/-- The closure is an observed heap node. Its identity and the bindings
read by its checked return expression suffice in every replay state. -/
@[expose] def Update.call {s : State u} {env f} (c : SharedPrefix.Callee s env f)
    {dest x} (bound : env.vars.lookup x = some dest) (id : Nat) :
    Update s (id,.decl .const x (.call (.var f) []),env) :=
  ⟨dest,c.summary.value,c.src :: c.summary.cells,(· = c.fn),some c.src,c.summary.cost+12,
    fun _ same objects fuel => c.step bound id fuel same ((objects c.fn rfl).trans c.found)⟩

/-- [InitializeReferencedBinding](https://tc39.es/ecma262/#sec-initializereferencedbinding) and
[PutValue](https://tc39.es/ecma262/#sec-putvalue) use the same initializer
budget. Only PutValue adds the destination to the read set. -/
def Update.declaration {s : State u} {id} {env : Env} {kind x e dest}
    (bound : env.vars.lookup x = some dest) (access : MachineProjection.Access (s.cellAt dest) kind)
    (cells : List Addr) (observes : Addr → Prop) (value : Val) (cost : Nat)
    (replay : ∀ {w} (t : State w), CellsAgree (· ∈ cells) t s →
      (∀ a, observes a → t.objAt a = s.objAt a) → MachineProjection.Reads t env e cost value) :
    Update s (id, .decl kind x e, env) :=
  let reads := if kind == .var then dest :: cells else cells
  ⟨dest, value, reads, observes, none, cost + 3, by
    intro w t agree heap fuel
    have live : kind = .var → ∃ old, t.cellAt dest = some ⟨some old, true⟩ := by
      intro var
      rw [agree dest (by simp [reads, var])]
      exact access.live var
    have read := replay {t with region := id+1}
      (agree.mono fun c h => by unfold reads; split <;> simp [h]) heap
    exact MachineProjection.Reads.declarationBudget (s := t) (id := id) read bound live fuel⟩

/-- What a row may read of the heap: the objects of the program, and a key
that `Object.prototype` lacks if `absent` allows it. The page can change
`Object.prototype`, so such a key needs a host promise. -/
abbrev Readable (absent : String → Bool) : MachineProjection.Fact → Prop :=
  MachineProjection.Fact.within (fun a => a.region ≠ 0) (fun key => absent key = true)

def updateWith? (absent : String → Bool) (s : State u) :
    (row : LinkedUnit) → Option (Update s row)
  | (id, .decl .const x (.call (.var f) []), env) => do
    let c ← SharedPrefix.callee? s env f
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    guard (s.cellAt dest).isSome
    return Update.call c bound id
  | (id, .decl kind x e, env) => do
    let ⟨dest, bound, access⟩ ← MachineProjection.destination? s env x kind
    if let some rhs := Machine.ReadEval.check? s env e then
      return Update.declaration bound access rhs.reads (fun _ => False) rhs.value rhs.cost
        (fun t agree _ => (rhs.exactRun t agree).done)
    -- Projections also handle own data properties, including in selected arms.
    let rhs ← MachineProjection.derive? (Readable absent) [] s env e
    return Update.declaration bound access rhs.cells (fun _ => True) rhs.value rhs.cost
      (fun _ agree rows => rhs.derivation.replay (by simp [StableIntrinsic.Worlds]) agree
        fun f _ => f.same fun a => rows a trivial)
  | _ => none

def update? (s : State u) (row : LinkedUnit) : Option (Update s row) := updateWith? (fun _ => false) s row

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

/-- Expression statements can pause at await. A resolved scalar always
enters its expression with the ordinary discard frame. -/
private theorem enterScalar {env : Env} {e : Expr} (source : SharedPrefix.Source env e)
    (n : Nat) (w : World) :
    (Machine.execStmt (n+1) env (.expr e) : M w Flow) =
      (Machine.run n (.expr env e, [.exprStmt]) >>= Machine.Ret.flow?) := by
  cases source with
  | alias => rfl
  | literal _ hit => cases e <;> simp only [Expr.literalValue?, reduceCtorEq] at hit <;> rfl

/-- A simple assignment reads the RHS in the state reached by this row.
The destination must already be initialized and writable. -/
private def assignment? (s : State World.probe) (id : Nat) (env : Env) (x : Name) (rhs : Expr) :
    Option (Budget s (id, .expr (.assign (.var x) rhs), env)) := do
  let r ← SharedPrefix.resolve? env x rhs
  let ⟨v, value⟩ ← r.source.value? s
  match cell : s.cellAt r.dest with
  | some ⟨some old, true⟩ =>
    return ⟨8, {s.assign r.dest v with region := 0}, by
      intro fuel w _ d
      let t := {linkState w d s with region := id+1}
      have live : t.cellAt r.dest = some ⟨some old, true⟩ := cell
      change inRegion id (Machine.execStmt fuel env (.expr (.assign (.var x) rhs))) _ = _
      rw [inRegion_result, SharedPrefix.assignReadBudget r.bound live (r.source.run value w d id)]
      by_cases low : fuel < 8 <;> simp only [low, ↓reduceIte] <;> rfl⟩
  | _ => none

/-- A binding update or expression statement with a certified threshold. -/
def scalar? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl k name e, env) => (update? s (id, .decl k name e, env)).map (·.budget)
  | (id, .expr (.assign (.var x) rhs), env) => assignment? s id env x rhs
  | (id, .expr (.assignOp target op rhs), env) => do
    let write ← MachineStringAppend.write? s (id, .expr (.assignOp target op rhs), env)
    return ⟨8, {s.assign write.cell write.value with region := 0}, fun fuel w _ d =>
      write.run (linkState w d s) rfl fuel⟩
  | (id, .expr e, env) => do
    let source ← SharedPrefix.resolveSource? env e
    let ⟨v, hv⟩ ← source.value? s
    return ⟨4, {s with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 => rfl
      | n+1 =>
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, enterScalar source,
          CoreJS.inRegion, modifyState, M.bind_apply]
        match n with
        | 0 => rfl
        | k+1 =>
          rw [source.run hv w d id]
          match k with
          | 0 | 1 | _ + 2 => rfl⟩
  | _ => none

open CoreJS.Machine

/-- Function creation produces its value in the expression tick. Keep
the full allocated state for the subsequent write to the live binding. -/
theorem functionTwo {w : World} {s t : State w} {env : Env} {f : Func} {v : Val}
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

/-- A lexical closure's budget and the allocation and write that fix its
post-state. The audit can use the allocation without evaluating it again. -/
def lexicalFunction? (s : State World.probe) (id : Nat) {kind : DeclKind} (lexical : kind ≠ .var)
    (env : Env) (x : Name) (f : Func) :
    Option {b : Budget s (id, .decl kind x (.func f), env) //
      ∃ dest v t, env.vars.lookup x = some dest ∧
        makeFunc env f f.display {s with region := id+1} = .ok v t ∧
        b.next = {t.assign dest v with region := 0}} := do
  let some dest := (env.vars.lookup x).attach | none
  let some ⟨none, _⟩ := s.cellAt dest.val | none
  match made : makeFunc env f f.display {s with region := id+1} with
  | .ok v t =>
    return ⟨⟨4, {t.assign dest.val v with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 => rfl
      | n + 2 =>
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt,
          show n + 2 < 4 ↔ n < 2 by omega]
        exact SharedPrefix.lexicalWrite (s := linkState w d s) (id := id)
          lexical dest.property n (functionTwo (makeFunc_from_probe made w d) kind x n)⟩,
      dest.val, v, t, dest.property, made, rfl⟩
  | _ => none

def function? (s : State World.probe) : (u : LinkedUnit) → Option (Budget s u)
  | (id, .decl kind x (.func f), env) =>
    if lexical : kind ≠ .var then
      (lexicalFunction? s id lexical env x f).map Subtype.val
    else
      varFunction? s (id, .decl kind x (.func f), env)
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
      | 0 | 1 => rw [ite_eq_left (by omega)] <;> rfl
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

end Debundle.Checker.MachineDeclaration

end

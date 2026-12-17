module

public import Operations.EffectBridge
public import Operations.MachinePrefix
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.ExactProjectedSwap

public section

namespace EsmSplit.Approaches.Operations.LexicalExchange

open CoreJS CoreJS.LinkedBehavior

variable {w : World}

/-- A lexical initializer that copies a cell or writes a primitive literal.
At low fuel it cannot even finish the RHS. Otherwise its entire update is
determined by its declared inputs, including when copying a reference. -/
structure Step (u : LinkedUnit) where
  dest : Addr
  reads : List Addr
  short : ∀ {w} n (s : State w), n < 2 → unitStep n u s = .fuel
  finish : ∀ {w} n (s : State w),
    (∀ a ∈ reads, ∃ v, (s.cellAt a).bind Binding.value = some v) →
    ∃ v, ∀ t : State w, CellsAgree (· ∈ reads) t s →
      unitStep (n+2) u t = .ok .normal {t.assign dest v with region := 0}

private theorem write {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {e : Expr}
    (r : SharedPrefix.ResolvedWrite env x e) (lex : kind ≠ .var)
    {s : State w} {v : Val} (value : SharedPrefix.Source.Value s r.source v) (n : Nat) :
    unitStep (n+2) (id, .decl kind x e, env) s =
      .ok .normal {s.assign r.dest v with region := 0} := by
  obtain ⟨dest, target, rhs⟩ := r
  cases rhs with
  | literal a lit =>
    change a = v at value
    subst a
    cases kind with
    | var => contradiction
    | let_ | «const» =>
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
        execStmt, evalExpr_literalValue lit, pure_bind, initVar, target]
      rfl
  | alias input src source =>
    change ∃ mutable, s.cellAt src = some ⟨some v, mutable⟩ at value
    obtain ⟨mutable, cell⟩ := value
    have read : readVar env input {s with region := id+1} =
        .ok v {s with region := id+1} := by
      simp [readVar, source, getState, M.bind_apply, State.cellAt] at cell ⊢
      rw [cell]
      rfl
    cases kind with
    | var => contradiction
    | let_ | «const» =>
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit,
        CoreJS.inRegion, execStmt, evalExpr, M.bind_apply, modifyState, read, initVar, target]
      rfl

private theorem short {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {e : Expr}
    (n : Nat) (s : State w) (hn : n < 2) :
    unitStep n (id, .decl kind x e, env) s = .fuel := by
  match n with
  | 0 => rfl
  | 1 => cases kind <;> rfl
  | n+2 => omega

private def step? : (u : LinkedUnit) → Option (Step u)
  | (id, .decl kind x e, env) => do
    let .isTrue lexical := (inferInstance : Decidable (kind ≠ .var)) | none
    let ⟨dest, target, rhs⟩ ← SharedPrefix.resolve? env x e
    return ⟨dest, rhs.reads, fun n s h => short n s h, by
      intro w n s live
      cases rhs with
      | literal v lit =>
        exact ⟨v, fun t _ => write ⟨dest, target, .literal v lit⟩ lexical rfl n⟩
      | alias input src source =>
        obtain ⟨v, hv⟩ := live src (by simp [SharedPrefix.Source.reads])
        obtain ⟨⟨val, mutable⟩, found, value⟩ := Option.bind_eq_some_iff.mp hv
        cases val with
        | none => contradiction
        | some a =>
          cases value
          refine ⟨v, fun t same => write ⟨dest, target, .alias input src source⟩ lexical ?_ n⟩
          exact ⟨mutable, (same src (by simp [SharedPrefix.Source.reads])).trans found⟩⟩
  | _ => none

def Live (s : State w) (xs : List Addr) : Prop :=
  ∀ a ∈ xs, ∃ v, (s.cellAt a).bind Binding.value = some v

variable {a b : LinkedUnit}

/-- Equal updates also preserve the allocation region reset. -/
theorem commute (x : Step a) (y : Step b)
    (safe : x.dest ≠ y.dest ∧ y.dest ∉ x.reads ∧ x.dest ∉ y.reads)
    (n : Nat) (s : State w) (left : Live s x.reads) (right : Live s y.reads) :
    runUnits n [a,b] s = runUnits n [b,a] s := by
  match n with
  | 0 => rw [runUnits_cons_apply, runUnits_cons_apply 0 b, x.short 0 s (by decide), y.short 0 s (by decide)]
  | 1 => rw [runUnits_cons_apply, runUnits_cons_apply 1 b, x.short 1 s (by decide), y.short 1 s (by decide)]
  | n+2 =>
    obtain ⟨v, hx⟩ := x.finish n s left
    obtain ⟨u, hy⟩ := y.finish n s right
    obtain ⟨_, _, _⟩ := a
    obtain ⟨_, _, _⟩ := b
    exact commuteBindingWrites safe (fun t agree _ => hx t agree) (fun t agree _ => hy t agree)

/-- A lexical row checked against its live store by the machine also
supplies the evaluator's successful post-state. At lower recursive fuel
the declaration has not finished evaluating its right-hand side. -/
theorem postWrite {s : State World.probe} {id : Nat} {kind : DeclKind} {env : Env} {x : Name} {e : Expr}
    (r : SharedPrefix.ResolvedWrite env x e) (lex : kind ≠ .var)
    {v : Val} (value : SharedPrefix.Source.Value s r.source v) (w : World) (d : Display) (n : Nat) :
    unitStep n (id, .decl kind x e, env) (linkState w d s) =
      if n < 2 then .fuel else .ok .normal (linkState w d {s.assign r.dest v with region := 0}) := by
  match n with
  | 0 | 1 => exact short _ _ (by decide)
  | k + 2 =>
    rw [ite_eq_right (show ¬k+2 < 2 by omega)]
    have live : SharedPrefix.Source.Value (linkState w d s) r.source v := by
      cases r with
      | mk dest bound rhs => cases rhs <;> exact value
    exact write r lex live k

/-- Each write checked by the machine fixes the evaluator result. A
nonempty lexical prefix exhausts the evaluator below two ticks. -/
theorem lexicalRun {s last : State World.probe} {known out : List Addr}
    {us : List LinkedUnit} (h : MachinePrefix.Lexical s known us last out)
    (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) =
      if n < 2 ∧ us.isEmpty = false then .fuel else .ok () (linkState w d last) := by
  induction h with
  | nil => simp [runUnits] <;> rfl
  | @cons s known id kind x e env us next out v r lex _ _ value _ ih =>
    rw [runUnits_cons_apply, postWrite r lex value]
    by_cases small : n < 2
    · rw [ite_eq_left small, ite_eq_left ⟨small, rfl⟩]
    · simp only [small, false_and, ↓reduceIte] at ih ⊢
      exact ih

/-- Validate both footprints and discharge the TDZ obligations from the
current schedule. The equal result includes the prefix's abrupt states. -/
def check? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (ExactProjectedSwap.EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a]))) := do
  let left ← EffectBridge.derive? a.stmt
  let right ← EffectBridge.derive? b.stmt
  let x ← step? a
  let y ← step? b
  let ⟨safe⟩ ← EffectBridge.check? [left,right] 0 1 a b x.dest y.dest x.reads y.reads
  let budget ← MachinePrefix.lexicalBudget? ready pre
  if live : ∀ c ∈ x.reads ++ y.reads, c ∈ budget.known ∧
      ((budget.next.cellAt c).bind Binding.value).isSome then
    return ⟨by
      intro w display n
      simp only [runUnits_append, M.bind_apply]
      cases ran : runUnits n pre (linkState w display ready) with
      | ok _ s =>
        rw [lexicalRun budget.lexical] at ran
        split at ran <;> cases ran
        exact commute x y safe n _
          (fun c h => Option.isSome_iff_exists.mp (live c (List.mem_append_left _ h)).2)
          (fun c h => Option.isSome_iff_exists.mp (live c (List.mem_append_right _ h)).2)
      | _ => rfl⟩
  else none

end EsmSplit.Approaches.Operations.LexicalExchange

end

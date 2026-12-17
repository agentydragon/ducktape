module

public import Operations.EffectBridge
public import Operations.MachinePrefix
public import Operations.SharedPrefix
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
  rw [runUnits_cons_apply, runUnits_cons_apply n b]
  match n with
  | 0 => rw [x.short 0 s (by decide), y.short 0 s (by decide)]
  | 1 => rw [x.short 1 s (by decide), y.short 1 s (by decide)]
  | n+2 =>
    obtain ⟨v, hx⟩ := x.finish n s left
    obtain ⟨u, hy⟩ := y.finish n s right
    have kept (reads : List Addr) (cell : Addr) (value : Val) (free : cell ∉ reads) :
        CellsAgree (· ∈ reads) {s.assign cell value with region := 0} s := by
      intro addr member
      exact State.cellAt_assign_other s cell value addr (fun h => free (h ▸ member))
    have states :
        {({s.assign x.dest v with region := 0}).assign y.dest u with region := 0} =
          {({s.assign y.dest u with region := 0}).assign x.dest v with region := 0} := by
      simpa only [State.assign] using
        congrArg (fun t : State w => {t with region := 0}) (s.assign_comm x.dest y.dest v u safe.1)
    simp only [hx s (.refl _ _), hy s (.refl _ _), runUnits_cons_apply,
      hy _ (kept _ _ v safe.2.2), hx _ (kept _ _ u safe.2.1), states]

/-- Only successful evaluator runs need a postcondition. The machine
certificate supplies every write, independently of the fuel cutoff. -/
private theorem reached {s last : State World.probe} {known out : List Addr}
    {us : List LinkedUnit} (h : MachinePrefix.Lexical s known us last out)
    (d : Display) (n : Nat) (t : State w)
    (run : runUnits n us (linkState w d s) = .ok () t) : t = linkState w d last := by
  induction h with
  | nil => cases run; rfl
  | @cons s known id kind x e env us next out v r lex _ _ value _ ih =>
    rw [runUnits_cons_apply] at run
    by_cases small : n < 2
    · rw [short n _ small] at run; contradiction
    · obtain ⟨k, rfl⟩ : ∃ k, n = k + 2 := ⟨n-2, by omega⟩
      have observed : SharedPrefix.Source.Value (linkState w d s) r.source v := by
        cases r with
        | mk dest bound rhs => cases rhs <;> exact value
      rw [write (id := id) r lex observed k] at run
      exact ih run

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
        rw [reached budget.lexical display n s ran]
        exact commute x y safe n _
          (fun c h => Option.isSome_iff_exists.mp (live c (List.mem_append_left _ h)).2)
          (fun c h => Option.isSome_iff_exists.mp (live c (List.mem_append_right _ h)).2)
      | _ => rfl⟩
  else none

end EsmSplit.Approaches.Operations.LexicalExchange

end

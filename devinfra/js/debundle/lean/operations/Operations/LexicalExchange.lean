module

public import Operations.LexicalWriteAudit
public import Operations.MachinePrefix
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.LinkedImage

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

/-- Interpret a resolved write from the recorded lexical step. -/
@[expose] def ofWrite {id : Nat} {env : Env} {kind : DeclKind} {x : Name} {e : Expr}
    (r : SharedPrefix.ResolvedWrite env x e) (lexical : kind ≠ .var) :
    Step (id, .decl kind x e, env) :=
  ⟨r.dest, r.source.reads, fun n s h => short n s h, by
    intro w n s live
    obtain ⟨dest, target, rhs⟩ := r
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

def Live (s : State w) (xs : List Addr) : Prop :=
  ∀ a ∈ xs, ∃ v, (s.cellAt a).bind Binding.value = some v

theorem live_nil (s : State w) : Live s [] := fun _ mem => nomatch mem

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

/-- The accepted pair has equal runs in every world, including fuel
exhaustion in the prefix before either write can execute. -/
theorem runs {ready next : State World.probe} {pre : List LinkedUnit} {known : List Addr}
    (x : Step a) (y : Step b)
    (safe : x.dest ≠ y.dest ∧ y.dest ∉ x.reads ∧ x.dest ∉ y.reads)
    (prefixRun : MachinePrefix.Lexical ready [] pre next known)
    (live : ∀ c ∈ x.reads ++ y.reads, c ∈ known ∧ ((next.cellAt c).bind Binding.value).isSome)
    (w : World) (display : Display) (n : Nat) :
    runUnits n (pre ++ [a,b]) (linkState w display ready) =
      runUnits n (pre ++ [b,a]) (linkState w display ready) := by
  rw [runUnits_append, runUnits_append, M.bind_apply, M.bind_apply, lexicalRun prefixRun]
  by_cases low : n < 2 ∧ pre.isEmpty = false
  · rw [ite_eq_left low]
  · rw [ite_eq_right low]
    exact commute x y safe n _
      (fun c h => Option.isSome_iff_exists.mp (live c (List.mem_append_left _ h)).2)
      (fun c h => Option.isSome_iff_exists.mp (live c (List.mem_append_right _ h)).2)

end EsmSplit.Approaches.Operations.LexicalExchange

end

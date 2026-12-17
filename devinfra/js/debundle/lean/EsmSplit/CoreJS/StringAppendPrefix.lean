module

public import EsmSplit.CoreJS.ProgramLink

@[expose] public section

namespace CoreJS.StringAppendSwap

/-- Evidence from the linked prefix for a mutable cell's value. A local
unit in another region preserves it; a string declaration at the same
address establishes a new value if the declaration completes. -/
inductive Prefix (isLocal : LinkedUnit → Bool) (c : Addr) :
    Option Val → List LinkedUnit → Option Val → Prop where
  | nil : Prefix isLocal c v [] v
  | keep (ok : isLocal u = true) (away : c.region ≠ u.id + 1)
      (rest : Prefix isLocal c v us last) : Prefix isLocal c v (u :: us) last
  | init {id : Nat} {k : DeclKind} {x : Name} {a : JSString} {env : Env} (linked : env.vars.lookup x = some c)
      (rest : Prefix isLocal c (some (.str a)) us last) :
      Prefix isLocal c v ((id, .decl k x (.str a), env) :: us) last

def track (isLocal : LinkedUnit → Bool) (c : Addr) (v : Option Val) : (pre : List LinkedUnit) →
    Option (Σ value : Option Val, PLift (Prefix isLocal c v pre value))
  | [] => some ⟨v, ⟨.nil⟩⟩
  | u :: us => do
    if ok : isLocal u = true ∧ c.region ≠ u.id + 1 then
      let ⟨value, ⟨tail⟩⟩ ← track isLocal c v us
      return ⟨value, ⟨.keep ok.1 ok.2 tail⟩⟩
    else
      match hu : u with
      | (_, .decl _ x (.str a), env) =>
        if linked : env.vars.lookup x = some c then
          let ⟨value, ⟨tail⟩⟩ ← track isLocal c (some (.str a)) us
          return ⟨value, ⟨hu ▸ .init linked tail⟩⟩
        else none
      | _ => none

abbrev Has (s : State w) (c : Addr) (v : Option Val) :=
  s.cellAt c = some ⟨v, true⟩

/-- Replace the suffix at the reached cell value. A stopped prefix already
has the same result on both sides, including its exact state. The two
one-step obligations are the only evaluator-specific facts about the prefix. -/
theorem Prefix.congr {isLocal c v pre last} (tracked : Prefix isLocal c v pre last)
    (run : List LinkedUnit → M w Unit) (step : LinkedUnit → M w Flow)
    (cons : ∀ u us, run (u :: us) = (step u >>= fun _ => run us))
    (keep : ∀ {u s t f old}, isLocal u = true → c.region ≠ u.id + 1 →
      Has s c old → step u s = .ok f t → Has t c old)
    (init : ∀ {id k x a} {env : Env} {s t f old}, env.vars.lookup x = some c →
      Has s c old → step (id, .decl k x (.str a), env) s = .ok f t → Has t c (some (.str a)))
    {P : State w → Prop} (advance : ∀ u s t f, P s → step u s = .ok f t → P t)
    {left right : List LinkedUnit} (suffix : ∀ s, P s → Has s c last → run left s = run right s)
    {s} (start : P s) (known : Has s c v) : run (pre ++ left) s = run (pre ++ right) s := by
  induction tracked generalizing s with
  | nil => exact suffix s start known
  | keep ok away rest ih =>
    simp only [List.cons_append, cons, M.bind_apply]
    cases ran : step _ s with
    | ok f t => exact ih suffix (advance _ _ _ _ start ran) (keep ok away known ran)
    | _ => rfl
  | init linked rest ih =>
    simp only [List.cons_append, cons, M.bind_apply]
    cases ran : step _ s with
    | ok f t => exact ih suffix (advance _ _ _ _ start ran) (init linked known ran)
    | _ => rfl

end CoreJS.StringAppendSwap

end

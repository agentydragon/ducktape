module

public import Operations.MachineDeclaration
public import Operations.MachineDenseSpread
public import EsmSplit.CoreJS.StateMatch

public section

namespace EsmSplit.Approaches.Operations.MachinePrefix

open CoreJS CoreJS.LinkedBehavior

/-- Each statement starts with the same fuel. The first short statement
exhausts the prefix; otherwise the next statement sees its post-state. -/
structure PrefixBudget (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w d, Machine.runUnits fuel us (linkState w d s) =
    if fuel < threshold then .fuel else .ok () (linkState w d next)

/-- Each lexical read is supplied by a previous write, and its value
comes from the actual intermediate state. -/
inductive Lexical : State World.probe → List Addr → List LinkedUnit → State World.probe → List Addr → Prop where
  | nil (s : State World.probe) (known : List Addr) : Lexical s known [] s known
  | cons {s : State World.probe} {known : List Addr} {id : Nat} {kind : DeclKind}
      {x : Name} {e : Expr} {env : Env} {us : List LinkedUnit} {next : State World.probe}
      {out : List Addr} {v : Val} (r : SharedPrefix.ResolvedWrite env x e)
      (lex : kind ≠ .var) (present : (s.cellAt r.dest).isSome = true)
      (reads : ∀ a ∈ r.source.reads, a ∈ known)
      (value : SharedPrefix.Source.Value s r.source v)
      (tail : Lexical {s.assign r.dest v with region := 0} (r.dest :: known) us next out) :
      Lexical s known ((id, .decl kind x e, env) :: us) next out

structure LexicalBudget (s : State World.probe) (us : List LinkedUnit) (initial : List Addr := [])
    extends PrefixBudget s us where
  known : List Addr
  lexical : Lexical s initial us next known

private def empty (s : State World.probe) : PrefixBudget s [] :=
  ⟨0, s, by intro fuel w d; rw [ite_eq_right (Nat.not_lt_zero fuel)]; rfl⟩

private def prepend {s : State World.probe} {u : LinkedUnit} {us : List LinkedUnit}
    (first : MachineDeclaration.Budget s u) (rest : PrefixBudget first.next us) :
    PrefixBudget s (u :: us) :=
  ⟨max first.threshold rest.threshold, rest.next, by
    intro fuel w d
    rw [Machine.runUnits, M.bind_apply, first.run fuel w trivial]
    by_cases h : fuel < first.threshold
    · rw [ite_eq_left h, ite_eq_left (show fuel < max first.threshold rest.threshold by omega)]
    · rw [ite_eq_right h]
      change Machine.runUnits fuel us (linkState w d first.next) = _
      rw [rest.run fuel w]
      simp only [show (fuel < max first.threshold rest.threshold) ↔ fuel < rest.threshold by omega]⟩

/-- Only the lexical mode carries a list of initialized destinations. -/
private def Result (s : State World.probe) (us : List LinkedUnit) : Option (List Addr) → Type
  | none => PrefixBudget s us
  | some known => LexicalBudget s us known

private def fold? (nativeSpread : Bool) (s : State World.probe) :
    (us : List LinkedUnit) → (track : Option (List Addr)) → Option (Result s us track)
  | [], none => some (empty s)
  | [], some known => some (show LexicalBudget s [] known from ⟨empty s, known, .nil s known⟩)
  | u :: us, none => do
    let literalArray := match u.stmt with
      | .decl .const _ (.arr es) => es.all fun e => e.literalValue?.isSome
      | _ => false
    let first ← MachineDeclaration.scalar? s u <|> MachineDeclaration.emptyObject? s u <|>
      (if nativeSpread || literalArray then MachineDenseSpread.arrayBudget? s u else none)
    let rest ← fold? nativeSpread first.next us none
    return prepend first rest
  | (id, .decl kind x e, env) :: us, some known => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let r ← SharedPrefix.resolve? env x e
    let .isTrue reads := (inferInstance : Decidable (∀ a ∈ r.source.reads, a ∈ known)) | none
    let ⟨first, present, value⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    let rest : LexicalBudget first.next us (r.dest :: known) ←
      fold? nativeSpread first.next us (some (r.dest :: known))
    return ⟨prepend first rest.toPrefixBudget, rest.known, by
      obtain ⟨v, hit, eq⟩ := value
      refine Lexical.cons r lex present reads hit ?_
      rw [← eq]
      exact rest.lexical⟩
  | _ :: _, some _ => none

def prefixBudget? (s : State World.probe) (us : List LinkedUnit) (nativeSpread := true) :
    Option (PrefixBudget s us) :=
  fold? nativeSpread s us none

/-- Start with no known writes, even when the supplied state has live cells. -/
def lexicalBudget? (s : State World.probe) (us : List LinkedUnit) : Option (LexicalBudget s us) :=
  fold? false s us (some [])

/-- With equal thresholds even exhaustion agrees. At and above the threshold
compare the complete state, including the queue and allocation regions. -/
def compare? (s : State World.probe) (us vs : List LinkedUnit) (nativeSpread := true) :
    Option (PLift (∀ w d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let left ← prefixBudget? s us nativeSpread
  let right ← prefixBudget? s vs nativeSpread
  if matchBudget : left.threshold = right.threshold then
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨by
      intro w d fuel
      rw [left.run, right.run, matchBudget, same]⟩
  else none

end EsmSplit.Approaches.Operations.MachinePrefix

end

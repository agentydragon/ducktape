module

public import Operations.Machine.Declaration
public import Operations.Machine.LocalCall
public import Operations.Machine.DenseSpread
public import Operations.Machine.BaseClass
public import Operations.Machine.Object
public import Operations.Machine.Segments
public import Operations.Machine.LiteralBudget
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace EsmSplit.Approaches.Operations.MachinePrefix

open CoreJS CoreJS.LinkedBehavior

/-- Each statement starts with the same fuel. The first short statement
exhausts the prefix; otherwise the next statement sees its post-state. -/
structure PrefixBudgetFor (worlds : World → Prop) (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, worlds w → ∀ d, Machine.runUnits fuel us (linkState w d s) =
    if fuel < threshold then .fuel else .ok () (linkState w d next)

abbrev PrefixBudget := PrefixBudgetFor (fun _ => True)

/-- Preserve the threshold of the full prefix: if the common part exhausts
first, neither order reaches the crossing. -/
def PrefixBudgetFor.extend {worlds ready pre} (start : PrefixBudgetFor worlds ready pre)
    {rows} (tail : PrefixBudgetFor worlds start.next rows) :
    PrefixBudgetFor worlds ready (pre ++ rows) :=
  ⟨max start.threshold tail.threshold, tail.next, by
    intro fuel w hw d
    rw [MachineExchange.append, M.bind_apply, start.run fuel w hw d]
    by_cases short : fuel < start.threshold
    · rw [ite_eq_left short, ite_eq_left (show fuel < max start.threshold tail.threshold by omega)]
    · rw [ite_eq_right short]
      change Machine.runUnits fuel rows (linkState w d start.next) = _
      rw [tail.run fuel w hw d]
      simp only [show (fuel < max start.threshold tail.threshold) ↔ fuel < tail.threshold by omega]⟩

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
    extends toPrefixBudget : PrefixBudgetFor (fun _ => True) s us where
  known : List Addr
  lexical : Lexical s initial us next known

@[expose] def PrefixBudgetFor.empty {worlds} (s : State World.probe) : PrefixBudgetFor worlds s [] :=
  ⟨0, s, by intro fuel w _ d; rw [ite_eq_right (Nat.not_lt_zero fuel)]; rfl⟩

/-- Each row starts with the same fuel. A short head stops the whole
prefix; otherwise the tail starts in the head's actual post-state. -/
theorem runCons {w : World} {s mid : State w} {fuel : Nat} (u : LinkedUnit)
    (us : List LinkedUnit) {short : Prop} [Decidable short]
    (first : CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) s =
      if short then .fuel else .ok .normal mid) :
    Machine.runUnits fuel (u :: us) s = if short then .fuel else Machine.runUnits fuel us mid := by
  rw [Machine.runUnits, M.bind_apply, first]
  by_cases h : short <;> simp only [h, ↓reduceIte] <;> rfl

/-- An exchange behind the same row only needs equality at its reached store. -/
theorem congrCons {w : World} {s mid : State w} {fuel : Nat} (u : LinkedUnit)
    {us vs : List LinkedUnit} {short : Prop} [Decidable short]
    (first : CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) s =
      if short then .fuel else .ok .normal mid)
    (tail : Machine.runUnits fuel us mid = Machine.runUnits fuel vs mid) :
    Machine.runUnits fuel (u :: us) s = Machine.runUnits fuel (u :: vs) s := by
  rw [runCons u us first, runCons u vs first, tail]

@[expose] def PrefixBudgetFor.prepend {worlds} {s : State World.probe} {u : LinkedUnit} {us : List LinkedUnit}
    (first : MachineDeclaration.BudgetFor worlds s u) (rest : PrefixBudgetFor worlds first.next us) :
    PrefixBudgetFor worlds s (u :: us) :=
  ⟨max first.threshold rest.threshold, rest.next, by
    intro fuel w hw d
    rw [runCons u us (first.run fuel w hw d)]
    by_cases h : fuel < first.threshold
    · rw [ite_eq_left h, ite_eq_left (show fuel < max first.threshold rest.threshold by omega)]
    · rw [ite_eq_right h]
      rw [rest.run fuel w hw d]
      simp only [show (fuel < max first.threshold rest.threshold) ↔ fuel < rest.threshold by omega]⟩

@[expose] def pair {worlds s a b} (first : MachineDeclaration.BudgetFor worlds s a)
    (last : MachineDeclaration.BudgetFor worlds first.next b) : PrefixBudgetFor worlds s [a,b] :=
  .prepend first ⟨last.threshold, last.next, by
    intro fuel w hw d
    rw [runCons b [] (last.run fuel w hw d)]
    rfl⟩

def prefixBudgetFor? {worlds : World → Prop}
    (row : (s : State World.probe) → (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor worlds s u))
    (s : State World.probe) : (us : List LinkedUnit) → Option (PrefixBudgetFor worlds s us)
  | [] => some (.empty s)
  | u :: us => do
    let first ← row s u
    return .prepend first (← prefixBudgetFor? row first.next us)

/-- Keep direct lookup for one or two bindings. Build an index only when
the next row shares this scope; reuse it while the bindings stay equal. -/
private def lexicalIndex? (env : Env) (prev : Option ScopeIndex) (rest : List LinkedUnit) :
    Option (SharedPrefix.IndexFor env) := do
  let _ :: _ :: _ :: _ := env.vars | none
  let same (xs ys : List (Name × Addr)) : Decidable (xs = ys) :=
    withPtrEqDecEq withPtrEq (fun _ _ _ _ => rfl) xs ys (fun _ => inferInstance)
  if let some idx := prev then
    if let .isTrue h := same idx.vars env.vars then return ⟨idx, h⟩
  let next :: _ := rest | none
  let .isTrue _ := same env.vars next.env.vars | none
  return ScopeIndex.of env.vars none

/-- Only lexical mode tracks prior writes. Exchange mode checks const
rows at the caller's bound, including calls with a minimum budget. -/
private inductive Mode where
  | lexical (known : List Addr) (index : Option ScopeIndex)
  | exchange (n : Nat)

abbrev ExchangeBudget (s : State World.probe) (us : List LinkedUnit) (n : Nat) :=
  {next : State World.probe // ∀ w d k, n+6 ≤ k ∨ n = 0 →
    Machine.runUnits (k+2) us (linkState w d s) =
      if k < 2 ∧ us.isEmpty = false then .fuel else .ok () (linkState w d next)}

private def prependExchange {s mid : State World.probe} {n id : Nat} {env : Env}
    {stmt : Stmt} {us : List LinkedUnit}
    (first : SharedPrefix.Step s n id env stmt mid) (rest : ExchangeBudget mid us n) :
    ExchangeBudget s ((id, stmt, env) :: us) n :=
  ⟨rest.1, by
    intro w d k h
    rw [runCons (id, stmt, env) us (first w d k h)]
    by_cases short : k < 2
    · simp [short]
    · simpa only [short, false_and, ↓reduceIte] using rest.2 w d k h⟩

private def Result (s : State World.probe) (us : List LinkedUnit) : Mode → Type
  | .lexical known _ => LexicalBudget s us known
  | .exchange n => ExchangeBudget s us n

private def fold? (s : State World.probe) :
    (us : List LinkedUnit) → (mode : Mode) → Option (Result s us mode)
  | [], .lexical known _ => some (show LexicalBudget s [] known from ⟨PrefixBudgetFor.empty s, known, .nil s known⟩)
  | [], .exchange _ => some ⟨s, by
      intro w d k _
      simp [Machine.runUnits] <;> rfl⟩
  | (id, .decl kind x e, env) :: us, .lexical known prev => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let index := lexicalIndex? env prev us
    let r ← SharedPrefix.resolve? env x e index
    let .isTrue reads := (inferInstance : Decidable (∀ a ∈ r.source.reads, a ∈ known)) | none
    let ⟨first, present, value⟩ ← MachineDeclaration.lexicalBudget? s id lex r
    let rest : LexicalBudget first.next us (r.dest :: known) ←
      fold? first.next us (.lexical (r.dest :: known) (index.map Subtype.val))
    return ⟨PrefixBudgetFor.prepend first rest.toPrefixBudget, rest.known, by
      obtain ⟨v, hit, eq⟩ := value
      refine Lexical.cons r lex present reads hit ?_
      rw [← eq]
      exact rest.lexical⟩
  | (id, stmt, env) :: us, .exchange n => do
    let ⟨mid, first⟩ ← SharedPrefix.exchangeStep? s n id env stmt
    let rest : ExchangeBudget mid us n ← fold? mid us (.exchange n)
    return prependExchange first rest
  | _ :: _, .lexical _ _ => none

/-- A binary, conditional or own-property read depends on the bindings in the reached
state. Its derivation supplies the exact cost for every world and display. -/
def computed? (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl kind x e, env) => do
    guard (e matches .binary .. | .cond .. | .get ..)
    let ⟨dest, bound, access⟩ ← MachineProjection.destination? s env x kind
    if e matches .get .. then
      let path ← MachineProjection.path? (fun _ => True) s env e
      return ⟨MachineProjection.pathExtra e + 1 + 3, {s.assign dest path.value with region := 0}, by
        intro fuel w _ d
        have read := path.replay {linkState w d s with region := id+1} rfl (fun _ _ => rfl)
        exact MachineProjection.Reads.declarationBudget (s := linkState w d s) (id := id)
          read bound access.live fuel⟩
    let rhs ← MachineProjection.intrinsic? [] s env e
    return ⟨rhs.cost + 3, {s.assign dest rhs.value with region := 0}, by
      intro fuel w _ d
      have read := rhs.derivation.read (s := {linkState w d s with region := id+1})
        (by simp [StableIntrinsic.Worlds]) (fun _ _ => rfl)
      exact MachineProjection.Reads.declarationBudget (s := linkState w d s) (id := id)
        read bound access.live fuel⟩
  | _ => none

/-- Use the closure and captured cells at the point of the call. -/
def constantCall? (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .decl .const x (.call (.var f) []), env) => do
    let c ← SharedPrefix.callee? s env f
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    guard (s.cellAt dest).isSome
    return ⟨c.summary.cost+12, {s.assign dest c.summary.value with region := 0}, fun fuel w _ d =>
      c.step (s := linkState w d s) bound id fuel (fun _ _ => rfl) c.found⟩
  | _ => none

/-- Entering the conditional, reading the boolean and selecting the branch
consume three machine transitions before the chosen statement starts. -/
private def branch? (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .ite (.bool true) t _, env) => do
    let first ← MachineDeclaration.scalar? s (id, t, env)
    return ⟨first.threshold + 3, first.next, by
      intro fuel w hw d
      match fuel with
      | 0 | 1 | 2 => rfl
      | n+3 =>
        simp only [Nat.add_lt_add_iff_right]
        exact first.run n w hw d⟩
  | _ => none

/-- Exact row laws shared by linked prefixes and whole-order composition.
These require neither host promises nor permission to iterate a spread. -/
def sharedRow? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  MachineDeclaration.varLiteral? s u <|> MachineDeclaration.scalar? s u <|>
    MachineDeclaration.function? s u <|> MachineDeclaration.literalObject? s u <|>
    MachineObject.check? s u <|> computed? s u <|> constantCall? s u

def ordinary? (nativeSpread : Bool) (s : State World.probe) (u : LinkedUnit) :
    Option (MachineDeclaration.Budget s u) :=
  let ordinaryArray := match u.stmt with
    | .decl .const _ (.arr es) | .expr (.arr es) => es.all fun e => e.literalValue?.isSome || (e matches .var _ | .get .. | .binary ..)
    | _ => false
  sharedRow? s u <|> MachineLiteralBudget.check? s u <|>
    MachineDeclaration.baseClass? s u <|> MachineDenseSpread.sparseBudget? s u <|>
    (if nativeSpread || ordinaryArray then MachineDenseSpread.arrayBudget? s u else none)
    <|> branch? s u <|> MachineLocalCall.budget? s u

def prefixBudget? (s : State World.probe) (us : List LinkedUnit) (nativeSpread := true) :
    Option (PrefixBudget s us) :=
  prefixBudgetFor? (ordinary? nativeSpread) s us

/-- Start with no known writes, even when the supplied state has live cells. -/
def lexicalBudget? (s : State World.probe) (us : List LinkedUnit) : Option (LexicalBudget s us) :=
  fold? s us (.lexical [] none)

/-- Continue a lexical check using only writers certified by its prefix. -/
def LexicalBudget.continue? {s us} (first : LexicalBudget s us) (rows : List LinkedUnit) :
    Option (LexicalBudget first.next rows first.known) :=
  fold? first.next rows (.lexical first.known none)

/-- Static exchange prefixes must agree even below eight ticks when n is zero. -/
def checkBudget? (s : State World.probe) (n : Nat) (us : List LinkedUnit) :
    Option (ExchangeBudget s us n) :=
  fold? s us (.exchange n)

/-- Budget the original schedule and retain the state at its first swap.
Each row is checked once; the two certificates share the prefix steps. -/
def captureBudget? (n : Nat) (s : State World.probe) : (pre tail : List LinkedUnit) →
    Option (ExchangeBudget s (pre ++ tail) n × ExchangeBudget s pre n)
  | [], tail => do
    let all ← checkBudget? s n tail
    return (all, ⟨s, by intro w d k h; simp [Machine.runUnits]; rfl⟩)
  | (id, stmt, env) :: rest, tail => do
    let ⟨mid, first⟩ ← SharedPrefix.exchangeStep? s n id env stmt
    let (all, point) ← captureBudget? n mid rest tail
    return (prependExchange first all, prependExchange first point)

/-- With equal thresholds even exhaustion agrees. At and above the threshold
compare the complete state, including the queue and allocation regions. -/
def compareBudgets? {worlds} {s : State World.probe} {us vs : List LinkedUnit}
    (left : PrefixBudgetFor worlds s us) (right : PrefixBudgetFor worlds s vs) :
    Option (PLift (left.next = right.next ∧ ∀ w, worlds w → ∀ d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  if matchBudget : left.threshold = right.threshold then
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨same, by
      intro w hw d fuel
      rw [left.run fuel w hw d, right.run fuel w hw d, matchBudget, same]⟩
  else none

def compare? (s : State World.probe) (us vs : List LinkedUnit) (nativeSpread := true) :
    Option (PLift (∀ w d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let left ← prefixBudget? s us nativeSpread
  let right ← prefixBudget? s vs nativeSpread
  let ⟨_, runs⟩ ← compareBudgets? left right
  return ⟨fun w => runs w trivial⟩

end EsmSplit.Approaches.Operations.MachinePrefix

end

module

public import Checker.Machine.Declaration
public import Checker.Machine.LocalCall
public import Checker.Machine.DenseSpread
public import Checker.Machine.BaseClass
public import Checker.Machine.Object
public import Checker.Machine.OwnWrite
public import Checker.Machine.Segments
public import Checker.Machine.LiteralBudget
public import Checker.SharedPrefix
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace Debundle.Checker.MachinePrefix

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

/-- Checkpoint replay can reach a barrier after a large provider. Keep
only the current budget while checking whether the entire prefix runs. -/
def prefixBudgetFor? {worlds : World → Prop}
    (row : (s : State World.probe) → (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor worlds s u))
    (s : State World.probe) (us : List LinkedUnit) : Option (PrefixBudgetFor worlds s us) :=
  go (pre := []) us (.empty s)
where
  go {pre : List LinkedUnit} (remaining : List LinkedUnit) (base : PrefixBudgetFor worlds s pre) :
      Option (PrefixBudgetFor worlds s (pre ++ remaining)) :=
    match remaining with
    | [] => some ((List.append_nil pre).symm ▸ base)
    | u :: tail => do
      let head ← row base.next u
      let more := base.extend (.prepend head (.empty head.next))
      (List.append_assoc pre [u] tail) ▸ go (pre := pre ++ [u]) tail more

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

/-- Declaration instantiation already installed the function. Evaluating
the declaration itself does not allocate a second closure. -/
private def hoisted? (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.Budget s u)
  | (id, .funDecl fn, env) =>
    some ⟨2, {s with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 | _+2 => rfl⟩
  | _ => none

/-- Exact row laws shared by linked prefixes and whole-order composition.
These require neither host promises nor permission to iterate a spread. -/
def sharedRow? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  hoisted? s u <|> MachineDeclaration.scalar? s u <|>
    MachineDeclaration.function? s u <|> MachineDeclaration.literalObject? s u <|>
    MachineObject.check? s u <|> MachineOwnWrite.check? s u

def ordinary? (nativeSpread : Bool) (s : State World.probe) (u : LinkedUnit) :
    Option (MachineDeclaration.Budget s u) :=
  let ordinaryArray := match u.stmt with
    | .decl .const _ (.arr es) | .expr (.arr es) => es.all fun e => e.literalValue?.isSome || (e matches .var _ | .get .. | .binary ..)
    | _ => false
  sharedRow? s u <|> MachineLiteralBudget.check? s u <|>
    MachineDeclaration.baseClass? s u <|> MachineDeclaration.derivedClass? s u <|>
    MachineDenseSpread.sparseBudget? s u <|>
    (if nativeSpread || ordinaryArray then MachineDenseSpread.arrayBudget? s u else none)
    <|> branch? s u <|> MachineLocalCall.budget? s u

def prefixBudget? (s : State World.probe) (us : List LinkedUnit) (nativeSpread := true) :
    Option (PrefixBudget s us) :=
  prefixBudgetFor? (ordinary? nativeSpread) s us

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

end Debundle.Checker.MachinePrefix

end

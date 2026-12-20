module

public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.NormalExport

open CoreJS CoreJS.LinkedBehavior

def address (w : World) (p : Program) (name : String) : Option Addr :=
  (exports w p).bind (·.lookup name)

/-- The linker's analogue of ECMA-262 ResolveExport (#sec-resolveexport).
The same public spelling must resolve to the same live cell in both links. -/
def sharedAddress? (w : World) (a b : Program) (name : String) :
    Option { cell // address w a name = some cell ∧ address w b name = some cell } := do
  match left : address w a name with
  | none => none
  | some cell =>
    if right : address w b name = some cell then some ⟨cell, left, right⟩ else none

def value {w : World} (s : State w) (cell : Addr) : Option Val :=
  (s.cellAt cell).bind (·.value)

/-- Both completed machine runs, shared by all export and host-state checks.
The production runner drains the FIFO, including reactions scheduled by
Await (ECMA-262 #sec-await), before reporting normal completion. -/
structure Completed (w : World) (display : Display) (a b : Program) where
  left : State w
  right : State w
  leftEnd : Machine.Suspending.Ends w display a (.ok () left)
  rightEnd : Machine.Suspending.Ends w display b (.ok () right)

def observe? (w : World) (display : Display) (a b : Program) (fuel : Nat) :
    Option (Completed w display a b) :=
  match ha : Machine.runProgram w display fuel a, hb : Machine.runProgram w display fuel b with
  | .ok () left, .ok () right => some ⟨left, right, ⟨fuel, ha, by simp⟩, ⟨fuel, hb, by simp⟩⟩
  | _, _ => none

/-- A shared public binding with two initialized values at normal completion. -/
structure Refutation (worlds : World → Prop) (w : World) (display : Display)
    (a b : Program) (name : String) extends Completed w display a b where
  admitted : worlds w
  cell : Addr
  leftExport : address w a name = some cell
  rightExport : address w b name = some cell
  before : Val
  after : Val
  leftValue : value left cell = some before
  rightValue : value right cell = some after
  different : before ≠ after

variable {worlds : World → Prop} {w : World} {display : Display} {a b : Program} {name : String}

theorem Refutation.notSameNormal (r : Refutation worlds w display a b name) :
    ¬ Machine.Suspending.SameNormal worlds a b := by
  intro same
  have other := (same w r.admitted display r.left).mp r.leftEnd
  have states : r.left = r.right := (Res.ok.inj (other.unique r.rightEnd)).2
  apply r.different
  exact Option.some.inj (r.leftValue.symm.trans
    ((congrArg (fun s => value s r.cell) states).trans r.rightValue))

/-- Every machine strength preserves the full normal state, even when the
two executions need different step budgets. -/
theorem Refutation.notEquivalent (r : Refutation worlds w display a b name) (level : Strength) :
    ¬ Machine.Suspending.Equivalent level worlds a b :=
  fun same => r.notSameNormal same.endings.1

def refute? (hw : worlds w) (runs : Completed w display a b) (name : String) :
    Option (Refutation worlds w display a b name) := do
  let ⟨cell, leftExport, rightExport⟩ ← sharedAddress? w a b name
  match x : value runs.left cell, y : value runs.right cell with
  | some before, some after =>
    if ne : before ≠ after then
      return ⟨runs, hw, cell, leftExport, rightExport, before, after, x, y, ne⟩
    none
  | _, _ => none

end EsmSplit.Approaches.Operations.NormalExport

end

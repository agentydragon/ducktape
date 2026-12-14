module

public import EsmSplit.CoreJS.LinkedBehavior

public section

namespace EsmSplit.Approaches.Operations.NormalExport

open CoreJS CoreJS.LinkedBehavior

def address (w : World) (p : Program) (name : String) : Option Addr :=
  (exports w p).bind (·.lookup name)

def value {w : World} (s : State w) (cell : Addr) : Option Val :=
  (s.cellAt cell).bind (·.value)

/-- A shared public binding with two initialized values at normal completion. -/
structure Refutation (worlds : World → Prop) (w : World) (display : Display)
    (a b : Program) (name : String) where
  admitted : worlds w
  cell : Addr
  leftExport : address w a name = some cell
  rightExport : address w b name = some cell
  left : State w
  right : State w
  leftEnd : Ends w display a (.ok () left)
  rightEnd : Ends w display b (.ok () right)
  before : Val
  after : Val
  leftValue : value left cell = some before
  rightValue : value right cell = some after
  different : before ≠ after

variable {worlds : World → Prop} {w : World} {display : Display} {a b : Program} {name : String}

theorem Refutation.notNormalEquivalent (r : Refutation worlds w display a b name) :
    ¬ NormalEquivalent worlds a b := by
  intro same
  have other := (same w r.admitted display r.left).mp r.leftEnd
  have states : r.left = r.right := (Res.ok.inj (Ends.unique other r.rightEnd)).2
  apply r.different
  exact Option.some.inj (r.leftValue.symm.trans
    ((congrArg (fun s => value s r.cell) states).trans r.rightValue))

theorem Refutation.notAllOutcomes (r : Refutation worlds w display a b name) :
    ¬ ScheduleEquivalent .allOutcomes worlds a b :=
  fun exactRuns => r.notNormalEquivalent (ScheduleEquivalent.of_allOutcomes .normalCompletion exactRuns)

/-- The bound is only for finding both normal endings. Failure makes no claim. -/
def refute? (hw : worlds w) (display : Display) (a b : Program) (name : String) (fuel : Nat) :
    Option (Refutation worlds w display a b name) := do
  match leftExport : address w a name with
  | none => none
  | some cell => do
    if rightExport : address w b name = some cell then
      match ha : runProgram w display fuel a, hb : runProgram w display fuel b with
      | .ok () left, .ok () right =>
        match x : value left cell, y : value right cell with
        | some before, some after =>
          if ne : before ≠ after then
            return ⟨hw, cell, leftExport, rightExport, left, right,
              ⟨fuel, ha, by simp⟩, ⟨fuel, hb, by simp⟩, before, after, x, y, ne⟩
          none
        | _, _ => none
      | _, _ => none
    none

end EsmSplit.Approaches.Operations.NormalExport

end

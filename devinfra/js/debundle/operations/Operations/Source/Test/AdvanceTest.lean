module

import Operations.Source.Advance
import Operations.Test.Fixtures.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open ArithmeticAdvance ArithmeticPlacement ScheduleFrontier

-- Check the table entries only for the two slots in this fixture.
private def checkSlot (row : LinkedUnit) (e : Effect) :
    Except String (PLift (∀ b, e = some b → ArithmeticExchange.Covers row b)) :=
  match e with
  | none => throw "expected a known effect"
  | some b =>
    if h : ArithmeticExchange.Covers row b then
      .ok ⟨by intro d eq; cases eq; exact h⟩
    else throw "missing effect key"

/-- Slot 1 is enabled before slot 0. Feed the two actual source budgets
and the single checked table to the same step used by both runners. -/
private theorem firstStep (row : Nat → LinkedUnit) (s : Probe)
    (a : Budget s [row 0]) (b : Budget a.next [row 1])
    (idx : ScheduleIndex) (slots : idx.source = [0,1]) (inv : idx.rank 1 < idx.rank 0)
    (ok : idx.validate (ArithmeticScan.effects row 2) = true)
    (zero : ∀ d, ArithmeticScan.effects row 2 0 = some d → ArithmeticExchange.Covers (row 0) d)
    (one : ∀ d, ArithmeticScan.effects row 2 1 = some d → ArithmeticExchange.Covers (row 1) d) :
    let before := fun i => match i with | 0 => s | 1 => a.next | _ => b.next
    let P := Invariant (traceOf before row) idx.rank (ArithmeticScan.effects row 2)
    P (fun _ => False) s ∧ ArithmeticPrefix.Step P (fun _ => False) 1 (row 1) := by
  let before := fun i => match i with | 0 => s | 1 => a.next | _ => b.next
  let budgets : ∀ i, i < 2 → Budget (before i) [row i] := fun
    | 0, _ => a
    | 1, _ => b
    | i+2, h => False.elim (by omega)
  have next : ∀ i (h : i < 2), (budgets i h).next = before (i+1) := by
    intro i h
    have : i = 0 ∨ i = 1 := by omega
    rcases this with rfl | rfl <;> rfl
  refine ⟨initial (traceOf before row) _ _, sourceAdvance budgets next (by decide) ?_ ?_⟩
  · intro i acc hit
    match i with
    | 0 => exact zero _ hit
    | 1 => exact one _ hit
    | i+2 => simp [ArithmeticScan.effects] at hit
  · have pairs := scan_sound (ScheduleIndex.accepted ok).scanned
    rw [slots] at pairs
    have ind := (List.pairwise_cons.mp pairs).1 1 List.mem_cons_self inv
    refine ⟨fun h => h, ?_⟩
    rintro j ⟨lt, blocked⟩
    have : j = 0 := by omega
    subst j
    exact blocked.elim (Nat.not_le_of_gt inv) (fun h => h ind)

public def main (args : List String) : IO Unit := do
  let [path] := args | throw (IO.userError "expected arithmetic entry")
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs", List.range 7, ← IO.FS.readFile path)])
  let pair ← IO.ofExcept (checkProbePair p p)
  let lookup := AlignedScalarRows.indexedRow (AlignedScalarRows.rowIndex (AlignedScalarRows.sourceRows pair))
  let .ok () s := Machine.runUnits 12 ([0,1,3,4].map lookup) pair.before.ready | throw (IO.userError "prefix")
  let idx := ScheduleIndex.ofKeys [2,5] [5,2]
  let row := lookup ∘ ScheduleIndex.slot idx.sourceKeys
  let effects := ArithmeticScan.effects row 2
  let some a := ArithmeticPlacement.singleton? s (row 0) | throw (IO.userError "missing area budget")
  let some b := ArithmeticPlacement.singleton? a.next (row 1) | throw (IO.userError "missing posted budget")
  let ⟨zero⟩ ← IO.ofExcept (checkSlot (row 0) (effects 0))
  let ⟨one⟩ ← IO.ofExcept (checkSlot (row 1) (effects 1))
  let .isTrue slots := decEq idx.source [0,1] | throw (IO.userError "wrong source slots")
  if inv : idx.rank 1 < idx.rank 0 then
    if ok : idx.validate effects then
      have h := firstStep row s a b idx slots inv ok zero one
      have _reordered := h.2 s h.1
      pure ()
    else throw (IO.userError "independent schedule rejected")
  else throw (IO.userError "missing inversion")
  let posted := row 1
  let [balance,dest] := ArithmeticFrame.writes posted | throw (IO.userError "expected both destinations")
  unless a.next.cellAt balance == some ⟨some (.num 10),true⟩ && a.next.cellAt dest == some ⟨none,false⟩ do
    throw (IO.userError "wrong pre-assignment records")
  let changed := a.next.assign dest (.num 0)
  let reads := ArithmeticFrame.reads posted
  unless (ArithmeticFrame.agree? changed a.next reads).isSome &&
      (ArithmeticFrame.agree? changed a.next (reads ++ ArithmeticFrame.writes posted)).isNone do
    throw (IO.userError "missed changed destination")
  let .ok () t := Machine.runUnits 12 [posted] s | throw (IO.userError "earlier assignment failed")
  for last in [t,b.next] do
    unless last.cellAt balance == some ⟨some (.num 15),true⟩ && last.cellAt dest == some ⟨some (.num 15),false⟩ do
      throw (IO.userError "wrong post-assignment records")

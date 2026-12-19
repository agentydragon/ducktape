module

import Operations.ArithmeticPrefix
import Operations.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations ArithmeticPrefix AlignedScalarRows ArithmeticPlacement

/-- Instantiate the singleton-step API with an exact starting and ending
probe snapshot. This also exercises a dependent fact indexed by the new slot. -/
private theorem atNext {s row} (b : ArithmeticPlacement.Budget s [row]) {w d n k}
    {e m : State w} (eval : runUnits n [row] (linkState w d s) = .ok () e)
    (mach : Machine.runUnits k [row] (linkState w d s) = .ok () m) :
    e = linkState w d b.next ∧ m = linkState w d b.next := by
  let P := fun (E : Nat → Prop) (t : State World.probe) => (¬ E 0 → t = s) ∧ (E 0 → t = b.next)
  let D := fun _ : Nat => False
  have seed : P D s := ⟨fun _ => rfl, False.elim⟩
  have step : Step P D 0 row := by
    rintro t ⟨hs,_⟩
    obtain rfl := hs (fun h => h)
    exact ⟨b, fun h => (h (.inr rfl)).elim, fun _ => rfl⟩
  obtain ⟨_, ⟨_,eq⟩, rfl⟩ := evalStep step (ArithmeticPrefix.initial seed) eval
  obtain ⟨_, ⟨_,same⟩, rfl⟩ := machineStep step (ArithmeticPrefix.initial seed) mach
  rw [eq (.inr rfl), same (.inr rfl)]
  exact ⟨rfl,rfl⟩

public def main : IO Unit := do
  let src := "export let balance=10; export const posted=(balance=balance+5); export const after=balance; export const flag=true;"
  let p ← IO.ofExcept (AlignedScalarFixture.decode [("main.mjs",[0,1,2,3],src)])
  let pair ← IO.ofExcept (checkProbePair p p)
  let s := pair.before.ready
  let init := row pair 0
  let write := row pair 1
  let read := row pair 2
  if (singleton? s write).isSome then throw (IO.userError "accepted update before initialization")
  if (singleton? s read).isSome then throw (IO.userError "accepted read before initialization")
  let some b := singleton? s init | throw (IO.userError "missing initializer")
  let some upd := singleton? b.next write | throw (IO.userError "missing nested update")
  let some after := singleton? upd.next read | throw (IO.userError "missing post-update read")
  for name in ["balance", "posted", "after"] do
    let some cell := read.env.vars.lookup name | throw (IO.userError name)
    let some ⟨some (.num v),_⟩ := after.next.cellAt cell | throw (IO.userError name)
    unless v == 15 do throw (IO.userError s!"wrong {name}")
  if (singleton? after.next (row pair 3)).isSome then throw (IO.userError "accepted unsupported boolean")
  match he : runUnits 4 [write] (linkState World.probe [] b.next) with
  | .ok () _ =>
    match hm : Machine.runUnits 12 [write] (linkState World.probe [] b.next) with
    | .ok () _ => have _ := atNext upd he hm; pure ()
    | _ => throw (IO.userError "machine update failed")
  | _ => throw (IO.userError "evaluator update failed")
  let .fuel := Machine.runUnits 11 [write] b.next | throw (IO.userError "wrong machine boundary")
  let .fuel := runUnits 3 [write] b.next | throw (IO.userError "wrong evaluator boundary")

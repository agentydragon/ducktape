import EsmSplit.CoreJS.HoistedAdjacentSwap
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.StateMatch

/-! Check one adjacent swap of linked hoisted declarations with an unchanged suffix. -/

namespace CoreJS.IndexedHoistedSwap

open LinkedBehavior

/-- The linked source has two declaration steps first. Every corresponding
step agrees in syntax, identity, receiver and captured cells after the swap. -/
def LinkedSwap (before after : List LinkedUnit) : Prop :=
  ∃ (a b : Nat) (f g : Func) (envF envG : Env) (tail : List LinkedUnit),
    before = (a, .funDecl f, envF) :: (b, .funDecl g, envG) :: tail ∧
      SameUnits ((b, .funDecl g, envG) :: (a, .funDecl f, envF) :: tail) after

structure Behavior (source candidate : Program) : Prop where
  linked :
    ∀ w display,
      ∃ (before : CheckedLink source w display) (after : CheckedLink candidate w display),
        before.ready = after.ready ∧ LinkedSwap (unitsOf before.linked) (unitsOf after.linked)
  publicCells : SameExports source candidate
  allOutcomes : ∀ w display fuel, runProgram w display fuel source = runProgram w display fuel candidate

/-- Check both complete linker results; the probe world suffices because
linking does not call the host. No evaluation outcome is tested here. -/
def checkBehavior (source candidate : Program) :
    Except String (PLift (Behavior source candidate)) := do
  let pair ← checkProbePair source candidate
  match original : unitsOf pair.before.linked with
  | (a, .funDecl f, envF) :: (b, .funDecl g, envG) :: tail =>
    let some ⟨swapped⟩ :=
      sameUnits? ((b, .funDecl g, envG) :: (a, .funDecl f, envF) :: tail)
        (unitsOf
          pair.after.linked) | throw "candidate is not the adjacent transposition with identical statement captures"
    let some ⟨ready⟩ :=
      StateMatch.probe pair.before.ready pair.after.ready | throw "linked ready states differ"
    if exports : exportsMatchFrom pair.before pair.after = true then
      have readyFor (w : World) (display : Display) : (pair.before.forWorld w display).ready = (pair.after.forWorld w display).ready :=
        congrArg (linkState w display) ready
      return ⟨⟨fun w display =>
            ⟨pair.before.forWorld w display, pair.after.forWorld w display, readyFor w display, a, b, f, g, envF, envG,
              tail, original, swapped⟩,
            pair.sameExports exports, fun w display fuel =>
            HoistedAdjacentSwap.runProgram_eq fuel (pair.before.forWorld w display) (pair.after.forWorld w display)
              (readyFor w display) [] tail a b f g envF envG original swapped⟩⟩
    else
      throw "entry exports do not resolve to the same live cells"
  | _ =>
    throw "source does not begin with two function declarations"

end CoreJS.IndexedHoistedSwap

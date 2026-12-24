module

public import Checker.Machine.Exchange

public section

/-! Replay an explicit exchange script. Production derives its own steps. -/

namespace Debundle.Checker.MachineExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

def foldScript {R : List LinkedUnit → List LinkedUnit → Prop}
    {S : List LinkedUnit → List LinkedUnit → Prop}
    (done : ∀ {us vs}, Ordered us vs → R us vs)
    (next : ∀ {us mid vs}, S us mid → R mid vs → R us vs)
    (step : ∀ (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit),
      Option (PLift (S (pre ++ a :: b :: tail) (pre ++ b :: a :: tail))))
    (us vs : List LinkedUnit) (script : List Nat) : Except ExactProjectedSwap.ExchangeRefusal (PLift (R us vs)) :=
  foldPositions (R := fun a b => PLift (R a b)) (S := fun a b => PLift (S a b))
    (fun h => ⟨done h⟩) (fun a b => ⟨next a.down b.down⟩) step us vs (.ofList script)

/-- Each script position has one local obligation. The terminal check still
compares the resulting rows with the actual target, including captures. -/
def checkStepsFor {starts : (w : World) → State w → Prop}
    (step : ∀ pre a b, Option (PLift (PairAt starts pre a b)))
    (us vs : List LinkedUnit) (plan : Option (List Nat)) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w n (s : State w), starts w s →
      Machine.runUnits (n+2) us s = Machine.runUnits (n+2) vs s)) := do
  let some positions := plan | throw ("missing exchange plan" : ExactProjectedSwap.ExchangeRefusal)
  let runs := fun left right => ∀ w n (s : State w), starts w s →
    Machine.runUnits (n+2) left s = Machine.runUnits (n+2) right s
  foldScript (R := runs) (S := runs)
    (fun h w n s _ => congrFun (h.runs w n) s)
    (fun first rest w n s start => (first w n s start).trans (rest w n s start))
    (fun pre a b tail => do
      let ⟨pair⟩ ← step pre a b
      return ⟨by
        intro w n s start
        apply afterPrefix
        intro mid ran
        change Machine.runUnits _ ([a,b] ++ tail) mid = Machine.runUnits _ ([b,a] ++ tail) mid
        rw [append, append, M.bind_apply, M.bind_apply, pair w n s start mid ran]⟩)
    us vs positions

end Debundle.Checker.MachineExchange

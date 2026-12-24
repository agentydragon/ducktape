module

public import Checker.RotationObservation
public import Checker.JointDecision
import Checker.Host.Preservation

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {ps : List HostPromise} {s : State World.probe}

/-- Certify one specified adjacent exchange at the incoming state.
A law may describe either operand's effect. Both directions prove
the same requested pair with exactly the same prefix and tail. -/
private def crossing (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (s : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) (tail : List LinkedUnit) :
    Option (Rotation ps s (pre ++ a :: b :: tail) (pre ++ b :: a :: tail)) := do
  let ⟨cost,⟨step⟩⟩ ← frameLaw? work ps s pre [a] b <|>
    (frameLaw? work ps s pre [b] a).map fun ⟨cost,⟨h⟩⟩ =>
      ⟨cost,⟨fun w hw d n enough => (h w hw d n enough).symm⟩⟩
  return ⟨cost,⟨by
    intro w hw d n enough
    have h := (step w hw d n enough).append tail
    simpa only [List.append_assoc,List.cons_append,List.nil_append] using h⟩⟩

def trans {xs ys zs : List LinkedUnit} (l : Rotation ps s xs ys) (r : Rotation ps s ys zs) :
    Rotation ps s xs zs :=
  ⟨max l.1 r.1,⟨fun w hw d n enough =>
    (l.2.down w hw d n (by omega)).trans (r.2.down w hw d n (by omega))⟩⟩

private def laws (work : MachineFamily.Prepared p q) (ps : List HostPromise) (s : State World.probe) :
    JointDecision.Laws ps s (Rotation ps s) where
  lift _ h := ⟨0,⟨by
    intro w hw d n _
    rw [h w (fun _ => hw) d n]
    exact .refl _⟩⟩
  trans := trans
  append h tail := ⟨h.1, ⟨fun w hw d n enough => (h.2.down w hw d n enough).append tail⟩⟩
  pair pre a b tail _ := crossing work ps s pre a b tail

def batch? (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (cuts : Compose.Cuts ps work.pair.before.ready work.left work.right) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) :=
  finish? work ps (reordered? work ps cuts fun s xs ys => do
    let some slots := Schedule.inventory? xs ys
      | throw ("invalid residual occurrences" : ExactProjectedSwap.ExchangeRefusal)
    JointDecision.close (laws work ps s) [] xs ys slots)

end Debundle.Checker.HostRotation
end

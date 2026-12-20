module

public import Operations.ConstantCallPlacement
public import Operations.Ordered.Execution

public section

namespace EsmSplit.Approaches.Operations.ReachedCallCut

open CoreJS CoreJS.LinkedBehavior

/-- Pair premise for the frontier at a reached state. Both rows use their
linked scopes (including the callee's actual closure in the probe store).
At fuel one the original first machine step matters in *both* orders. -/
theorem pair {s : State World.probe} {a b : LinkedUnit}
    (cert : ConstantCallPlacement.Runs s [a,b] [b,a])
    (ab : OrderedMachine.pureStart [a,b] = true) (ba : OrderedMachine.pureStart [b,a] = true)
    {w : World} {d : Display} {t : State w} (atCut : t = linkState w d s) (fuel : Nat) :
    Machine.runUnits fuel [a,b] t = Machine.runUnits fuel [b,a] t := by
  subst t
  exact OrderedMachine.runUnits_from_two (us := [a,b]) (vs := [b,a]) rfl (cert.machine w d) fuel
    (fun _ => by simp [OrderedMachine.sameStart, ab, ba])

/-- Restore the common hoist to the full source and target before comparing
zero and one tick. The saved exchange checks prefix writes in their reached
stores, so its statement is not conditioned on any one successful startup. -/
theorem full {s : State World.probe} (root : s.region = 0)
    {a b : LinkedUnit} {us vs : List LinkedUnit}
    (cert : ConstantCallPlacement.Runs s (OrderedMachine.activeRows (a :: us))
      (OrderedMachine.activeRows (b :: vs)))
    (start : OrderedMachine.sameStart (a :: us) (b :: vs) = true)
    (w : World) (d : Display) (fuel : Nat) :
    Machine.runUnits fuel (a :: us) (linkState w d s) = Machine.runUnits fuel (b :: vs) (linkState w d s) := by
  have atRoot : (linkState w d s).region = 0 := root
  apply OrderedMachine.runUnits_from_two (us := a :: us) (vs := b :: vs) rfl _ fuel (fun _ => start)
  intro n
  rw [OrderedMachine.filter_inert n (a :: us) _ atRoot, OrderedMachine.filter_inert n (b :: vs) _ atRoot]
  exact cert.machine w d n

end EsmSplit.Approaches.Operations.ReachedCallCut

end

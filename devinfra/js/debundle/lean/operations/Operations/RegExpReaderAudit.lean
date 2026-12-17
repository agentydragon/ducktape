module

public import Operations.MachineRegExpReader
public import Operations.ReaderAudit
public import Operations.RegExpAudit

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {M : Middle} {s : State World.probe} {us vs : List LinkedUnit}

/-- Equal evaluator runs at the original fuel, including the interval
where the literal has completed but the reader or call has not. -/
theorem ReaderSwap.runs (swap : ReaderSwap ps M s us vs) (cost : Nat)
    (run : ∀ {r u t}, M r u t → ∀ w, HostPromise.Worlds ps w → ∀ d n,
      unitStep n u (linkState w d r) =
        if n < cost then .fuel else .ok .normal (linkState w d t)) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs := by
  obtain ⟨a,b,c,x,y,z,l,m,r,q,t,rfl,rfl,first,mid,lit,moved,again,last⟩ := swap.rows
  intro w hw d n
  rw [runWithHead (first.run w d n) (runPair (run mid w hw d n) (lit.run hw d n)),
    runWithHead (moved.run hw d n) (runPair (again.run w d n) (run last w hw d n)),
    ← Nat.max_assoc, Nat.max_comm (max 4 cost)]

theorem ReaderSwap.directRuns (swap : DirectReader ps s us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) s us vs :=
  swap.runs 4 (fun step _ hw d n => step.run hw d n)

end EsmSplit.Approaches.Operations.MachineRegExp

end
